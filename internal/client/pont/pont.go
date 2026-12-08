// Package pont fait le pont entre l'interface et le serveur : il traduit le JSON de la
// WebSocket locale en appels de l'API HTTPS et en messages UDP, et les réponses et événements
// du serveur en JSON. Il garde la session UDP (Ping toutes les 5 s, nouvelle poignée de main si
// elle est perdue) et renouvelle l'access token avant qu'il expire. La session et la partie en
// cours survivent à la fermeture de l'interface.
package pont

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"

	"tp2echecs/internal/client/api"
	"tp2echecs/internal/client/config"
	"tp2echecs/internal/client/session"
	"tp2echecs/internal/protocole"
)

// Réglages.
const (
	IntervallePing    = 5 * time.Second
	MargeRenouvelle   = 60 * time.Second // renouveler l'access token 1 min avant son expiration
	delaiRequete      = 15 * time.Second
	attenteMaxReprise = 10 * time.Second
)

// Pont est l'état du client.
type Pont struct {
	cfg    *config.Config
	api    *api.Client
	sortie func(Message) // vers l'interface (nil si aucune interface n'est connectée)

	mu          sync.Mutex
	acces       string
	refresh     string
	expiration  time.Time
	session     *session.Session
	connecte    bool
	statut      byte
	partie      uuid.UUID // partie affichée (en cours, ou dernière connue)
	solitaire   bool
	couleur     byte
	demiCoups   int  // demi-coups connus (-1 : inconnus, à resynchroniser)
	enLigne     bool // l'utilisateur s'est connecté (on garde la session vivante)
	invitees    map[uuid.UUID]bool
	arretRenouv context.CancelFunc

	ctx     context.Context
	annuler context.CancelFunc
	file    chan Demande
}

// Nouveau crée le pont.
func Nouveau(cfg *config.Config) (*Pont, error) {
	pool, err := cfg.PoolCertificats()
	if err != nil {
		return nil, err
	}
	ctx, annuler := context.WithCancel(context.Background())
	p := &Pont{
		cfg:       cfg,
		api:       api.Nouveau(cfg.URLAPI(), pool),
		statut:    protocole.StatutActif,
		demiCoups: -1,
		invitees:  map[uuid.UUID]bool{},
		ctx:       ctx,
		annuler:   annuler,
		file:      make(chan Demande, 64),
	}
	go p.traiterFile()
	return p, nil
}

// Fermer arrête la session.
func (p *Pont) Fermer() {
	p.annuler()
	p.mu.Lock()
	s := p.session
	p.mu.Unlock()
	if s != nil {
		s.Fermer()
	}
}

// BrancherInterface désigne la fonction qui envoie à l'interface (nil quand elle se déconnecte).
// À la connexion, l'interface reçoit l'état de la session et, s'il y a une partie, son état.
func (p *Pont) BrancherInterface(sortie func(Message)) {
	p.mu.Lock()
	p.sortie = sortie
	connecte := p.connecte
	partie := p.partie
	p.mu.Unlock()
	if sortie == nil {
		return
	}
	p.envoyer(Message{"type": "serveur", "connecte": connecte})
	if connecte && partie != uuid.Nil {
		p.file <- Demande{Type: "etat", Partie: partie.String()}
	}
}

func (p *Pont) envoyer(m Message) {
	p.mu.Lock()
	sortie := p.sortie
	p.mu.Unlock()
	if sortie != nil {
		sortie(m)
	}
}

// Recevoir met une demande de l'interface dans la file : elles sont traitées dans l'ordre.
func (p *Pont) Recevoir(d Demande) {
	select {
	case p.file <- d:
	default:
		p.envoyer(resultat(d.Type, CodeInjoignable, "client saturé"))
	}
}

func (p *Pont) traiterFile() {
	for {
		select {
		case <-p.ctx.Done():
			return
		case d := <-p.file:
			p.traiter(d)
		}
	}
}

// ---------------------------------------------------------------------------
// Session : connexion, Ping, perte et reprise
// ---------------------------------------------------------------------------

func (p *Pont) changerConnexion(c bool) {
	p.mu.Lock()
	change := p.connecte != c
	p.connecte = c
	p.mu.Unlock()
	if change {
		p.envoyer(Message{"type": "serveur", "connecte": c})
	}
}

// ouvrirSession : poignée de main UDP puis LoginRequest avec l'access token.
func (p *Pont) ouvrirSession(ctx context.Context) (int, error) {
	cle, err := p.cfg.ClePublique()
	if err != nil {
		return CodeInjoignable, err
	}
	s, err := session.Ouvrir(ctx, p.cfg.AdresseUDP(), cle)
	if err != nil {
		return CodeInjoignable, err
	}
	p.mu.Lock()
	acces, statut := p.acces, p.statut
	p.mu.Unlock()

	r, err := s.Requete(ctx, protocole.Nouveau(protocole.TypeLoginRequest).
		AjouterString(protocole.ChampJeton, acces).
		AjouterByte(protocole.ChampStatut, statut))
	if err != nil {
		s.Fermer()
		return CodeInjoignable, err
	}
	if code, _ := r.Byte(protocole.ChampCode); code != protocole.CodeSucces {
		s.Fermer()
		return int(code), errors.New(MessageCode(int(code)))
	}

	p.mu.Lock()
	ancienne := p.session
	p.session = s
	p.mu.Unlock()
	if ancienne != nil {
		ancienne.Fermer()
	}
	go p.boucleEvenements(s)
	go p.bouclePing(s)
	p.changerConnexion(true)
	return CodeSucces, nil
}

// bouclePing envoie un Ping toutes les 5 s. Le Pong donne les demi-coups de la partie en
// cours : si le client en connaît moins, il a manqué un événement et demande l'état (action 7).
func (p *Pont) bouclePing(s *session.Session) {
	t := time.NewTicker(IntervallePing)
	defer t.Stop()
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-s.Fin():
			p.sessionPerdue(s)
			return
		case <-t.C:
			ctx, annuler := context.WithTimeout(p.ctx, delaiRequete)
			pong, err := s.Requete(ctx, protocole.Nouveau(protocole.TypePing))
			annuler()
			if err != nil {
				if errors.Is(err, session.ErrSessionPerdue) {
					p.sessionPerdue(s)
					return
				}
				continue
			}
			p.verifierPong(pong)
		}
	}
}

func (p *Pont) verifierPong(pong *protocole.Message) {
	p.mu.Lock()
	partie, connus := p.partie, p.demiCoups
	p.mu.Unlock()

	if pong.A(protocole.ChampPartie) {
		id, _ := pong.UUID(protocole.ChampPartie)
		n, _ := pong.Int(protocole.ChampDemiCoups)
		if id != partie || connus < 0 || int(n) > connus {
			slog.Info("événement manqué : resynchronisation", "partie", id, "connus", connus, "serveur", n)
			p.Recevoir(Demande{Type: "etat", Partie: id.String()})
		}
	} else if partie != uuid.Nil && connus >= 0 {
		// Le client croit une partie en cours que le serveur ne voit plus : terminée ou suspendue.
		p.Recevoir(Demande{Type: "etat", Partie: partie.String()})
	}
}

func (p *Pont) boucleEvenements(s *session.Session) {
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-s.Fin():
			return
		case m := <-s.Evenements():
			p.evenement(m)
		}
	}
}

// sessionPerdue : 3 essais sans réponse. Le client refait une poignée de main (avec un jeton
// renouvelé au besoin) tant que l'utilisateur reste connecté.
func (p *Pont) sessionPerdue(s *session.Session) {
	p.mu.Lock()
	if p.session != s {
		p.mu.Unlock()
		return
	}
	p.session = nil
	enLigne := p.enLigne
	p.mu.Unlock()
	s.Fermer()
	p.changerConnexion(false)
	slog.Warn("session perdue")
	if enLigne {
		go p.reprendreSession()
	}
}

func (p *Pont) reprendreSession() {
	attente := time.Second
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-time.After(attente):
		}
		if attente < attenteMaxReprise {
			attente *= 2
		}
		if err := p.jetonValide(p.ctx); err != nil {
			if api.CodeDe(err) == api.CodeIdentificationRefus {
				slog.Warn("refresh token refusé : reconnexion impossible sans mot de passe")
				p.mu.Lock()
				p.enLigne = false
				p.mu.Unlock()
				return
			}
			continue
		}
		ctx, annuler := context.WithTimeout(p.ctx, delaiRequete)
		_, err := p.ouvrirSession(ctx)
		annuler()
		if err == nil {
			slog.Info("session rétablie")
			p.mu.Lock()
			partie := p.partie
			p.mu.Unlock()
			if partie != uuid.Nil {
				p.Recevoir(Demande{Type: "etat", Partie: partie.String()})
			}
			return
		}
		slog.Info("nouvelle poignée de main impossible", "erreur", err)
	}
}

// ---------------------------------------------------------------------------
// Jetons
// ---------------------------------------------------------------------------

// jetonValide renouvelle l'access token s'il expire bientôt (une nouvelle poignée de main
// exige un jeton valide).
func (p *Pont) jetonValide(ctx context.Context) error {
	p.mu.Lock()
	refresh, expiration := p.refresh, p.expiration
	p.mu.Unlock()
	if time.Until(expiration) > MargeRenouvelle/2 {
		return nil
	}
	if refresh == "" {
		return &api.Erreur{Code: api.CodeIdentificationRefus, Message: "aucun refresh token"}
	}
	acces, expire, err := p.api.Refresh(ctx, refresh)
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.acces = acces
	p.expiration = time.Now().Add(time.Duration(expire) * time.Second)
	p.mu.Unlock()
	slog.Info("access token renouvelé")
	return nil
}

// boucleRenouvellement renouvelle l'access token 1 minute avant son expiration.
func (p *Pont) boucleRenouvellement(ctx context.Context) {
	for {
		p.mu.Lock()
		attente := time.Until(p.expiration) - MargeRenouvelle
		p.mu.Unlock()
		if attente < time.Second {
			attente = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(attente):
		}
		p.mu.Lock()
		p.expiration = time.Time{} // force le renouvellement
		p.mu.Unlock()
		if err := p.jetonValide(ctx); err != nil {
			slog.Warn("renouvellement du jeton", "erreur", err)
			if api.CodeDe(err) == api.CodeIdentificationRefus {
				return
			}
			p.mu.Lock()
			p.expiration = time.Now().Add(MargeRenouvelle + 30*time.Second) // réessayer dans 30 s
			p.mu.Unlock()
		}
	}
}

// requete envoie un message UDP sur la session courante.
func (p *Pont) requete(m *protocole.Message) (*protocole.Message, int) {
	p.mu.Lock()
	s := p.session
	p.mu.Unlock()
	if s == nil {
		return nil, CodeInjoignable
	}
	ctx, annuler := context.WithTimeout(p.ctx, delaiRequete)
	defer annuler()
	r, err := s.Requete(ctx, m)
	if err != nil {
		if errors.Is(err, session.ErrSessionPerdue) {
			go p.sessionPerdue(s)
		}
		return nil, CodeInjoignable
	}
	code, _ := r.Byte(protocole.ChampCode)
	return r, int(code)
}
