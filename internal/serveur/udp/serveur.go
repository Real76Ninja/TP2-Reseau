// Package udp est le serveur de jeu en UDP (port 8081) : poignée de main X25519 signée,
// sessions chiffrées, numéros de séquence et renvois, Ping/Pong, identification par JWT
// (LoginRequest), changement de statut et fermeture des sessions inactives. Les messages de
// jeu (GameRequest, ActionRequest) sont confiés au gestionnaire du jeu.
package udp

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"errors"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"tp2echecs/internal/chiffrement"
	"tp2echecs/internal/protocole"
	"tp2echecs/internal/serveur/bd"
	"tp2echecs/internal/serveur/jetons"
)

// Depot : ce dont le serveur UDP a besoin dans la base (implémenté par *bd.BD).
type Depot interface {
	JoueurParUUID(ctx context.Context, id uuid.UUID) (bd.Joueur, error)
	MarquerConnecte(ctx context.Context, joueur uuid.UUID, pod string, statut byte) error
	SigneDeVie(ctx context.Context, joueur uuid.UUID, pod string) error
	ChangerStatut(ctx context.Context, joueur uuid.UUID, pod string, statut byte) error
	RetirerConnecte(ctx context.Context, joueur uuid.UUID, pod string) error
}

// Validateur valide l'access token du LoginRequest, exactement comme l'API.
type Validateur interface {
	ValiderAcces(ctx context.Context, jeton string) (*jetons.Claims, error)
}

// Jeu est le gestionnaire des parties.
type Jeu interface {
	// Traiter répond à un GameRequest ou à un ActionRequest (réponse sans numéro de séquence).
	Traiter(ctx context.Context, joueur Infos, m *protocole.Message) *protocole.Message
	// PartieEnCours donne la partie en cours du joueur et ses demi-coups joués (pour le Pong).
	PartieEnCours(ctx context.Context, joueur uuid.UUID) (partie uuid.UUID, demiCoups uint32, ok bool)
	// StatutChange est appelé quand le joueur change de statut ; passer à inactif suspend sa
	// partie en cours, dont l'UUID est retourné.
	StatutChange(ctx context.Context, joueur uuid.UUID, actif bool) (suspendue uuid.UUID, ok bool)
	// SessionFermee est appelé quand la session du joueur est fermée (30 s sans message).
	SessionFermee(ctx context.Context, joueur uuid.UUID)
}

// Relais prévient les autres pods qu'un joueur a ouvert une nouvelle session ici,
// pour que le pod qui détient l'ancienne la ferme.
type Relais interface {
	SessionOuverte(joueur uuid.UUID)
}

// Options du serveur UDP.
type Options struct {
	Adresse           string // ex. ":8081"
	ClePrivee         *ecdsa.PrivateKey
	Validateur        Validateur
	Depot             Depot
	Jeu               Jeu
	Relais            Relais
	Pod               string
	ExpirationSession time.Duration // 30 s
}

// Limites contre l'épuisement des ressources.
const (
	maxSessions      = 20000
	maxNonIdentifies = 2000 // poignées de main sans LoginRequest
	maxEnCours       = 512  // datagrammes traités en parallèle
	intervalleSigne  = 5 * time.Second
	delaiTraitement  = 10 * time.Second
)

// Serveur est le serveur UDP.
type Serveur struct {
	Options
	conn *net.UDPConn
	pret atomic.Bool

	mu         sync.Mutex
	parAdresse map[string]*Session
	parJoueur  map[uuid.UUID]*Session
	toutes     map[*Session]struct{}

	jetonsTraitement chan struct{}
}

// Nouveau crée le serveur (il n'écoute qu'à l'appel de Ecouter).
func Nouveau(o Options) *Serveur {
	if o.ExpirationSession == 0 {
		o.ExpirationSession = 30 * time.Second
	}
	if o.Jeu == nil {
		o.Jeu = JeuIndisponible{}
	}
	return &Serveur{
		Options:          o,
		parAdresse:       map[string]*Session{},
		parJoueur:        map[uuid.UUID]*Session{},
		toutes:           map[*Session]struct{}{},
		jetonsTraitement: make(chan struct{}, maxEnCours),
	}
}

// Pret indique que le serveur écoute en UDP (sonde /readyz).
func (s *Serveur) Pret() bool { return s.pret.Load() }

// Adresse retourne l'adresse d'écoute effective (utile quand le port est 0 dans les tests).
func (s *Serveur) AdresseLocale() *net.UDPAddr {
	if s.conn == nil {
		return nil
	}
	return s.conn.LocalAddr().(*net.UDPAddr)
}

// Ouvrir ouvre le socket UDP.
func (s *Serveur) Ouvrir() error {
	adr, err := net.ResolveUDPAddr("udp", s.Adresse)
	if err != nil {
		return err
	}
	s.conn, err = net.ListenUDP("udp", adr)
	return err
}

// Servir lit les datagrammes jusqu'à l'annulation du contexte. Ouvrir doit avoir été appelé.
func (s *Serveur) Servir(ctx context.Context) error {
	if s.conn == nil {
		return errors.New("socket UDP non ouvert")
	}
	go func() {
		<-ctx.Done()
		s.pret.Store(false)
		s.conn.Close()
	}()
	go s.surveillerSessions(ctx)

	s.pret.Store(true)
	slog.Info("UDP à l'écoute", "adresse", s.conn.LocalAddr().String())

	tampon := make([]byte, 2048) // plus grand que 1400 : un message trop long est détecté, pas tronqué
	for {
		n, adresse, err := s.conn.ReadFromUDP(tampon)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			slog.Warn("lecture UDP", "erreur", err)
			continue
		}
		d := append([]byte(nil), tampon[:n]...)
		select {
		case s.jetonsTraitement <- struct{}{}:
			go func() {
				defer func() { <-s.jetonsTraitement }()
				s.traiterDatagramme(adresse, d)
			}()
		default:
			slog.Warn("datagramme ignoré : serveur saturé", "adresse", adresse)
		}
	}
}

func rejet(adresse *net.UDPAddr, raison string, args ...any) {
	slog.Info("message rejeté", append([]any{"adresse", adresse.String(), "raison", raison}, args...)...)
}

func (s *Serveur) envoyerBrut(adresse *net.UDPAddr, d []byte) {
	if _, err := s.conn.WriteToUDP(d, adresse); err != nil {
		slog.Warn("écriture UDP", "adresse", adresse, "erreur", err)
	}
}

// traiterDatagramme : poignée de main, ou message d'une session connue ; tout le reste est ignoré.
func (s *Serveur) traiterDatagramme(adresse *net.UDPAddr, d []byte) {
	if len(d) > 0 && d[0] == protocole.TypeHelloRequest {
		s.poigneeDeMain(adresse, d)
		return
	}

	s.mu.Lock()
	session := s.parAdresse[adresse.String()]
	s.mu.Unlock()
	if session == nil {
		rejet(adresse, "aucune session pour cette adresse")
		return
	}

	session.traitement.Lock()
	defer session.traitement.Unlock()

	session.mu.Lock()
	if session.fermee {
		session.mu.Unlock()
		rejet(adresse, "session fermée")
		return
	}
	cles := session.cles
	session.mu.Unlock()

	m, err := protocole.Decoder(d, protocole.RecuParServeur, &cles)
	if err != nil {
		rejet(adresse, err.Error())
		return
	}
	seq, _ := m.Sequence()

	session.mu.Lock()
	switch examinerSequence(session.seqRecu, session.reponse != nil, seq) {
	case seqRejet:
		dernier := session.seqRecu
		session.mu.Unlock()
		rejet(adresse, "numéro de séquence trop petit", "recu", seq, "dernier", dernier)
		return
	case seqRenvoi:
		// Même requête renvoyée : même contenu, nouveau numéro, nouveau nonce, sans retraiter.
		session.dernierMsg = time.Now()
		reponse, err := session.preparer(session.reponse)
		session.mu.Unlock()
		if err == nil {
			slog.Info("renvoi de la dernière réponse", "adresse", adresse.String(), "seq", seq)
			s.envoyerBrut(adresse, reponse)
		}
		return
	}
	identifie := session.identifie
	session.mu.Unlock()

	if !identifie && m.Type != protocole.TypeLoginRequest {
		rejet(adresse, "session pas encore identifiée", "type", protocole.NomType(m.Type))
		return
	}
	if identifie && m.Type == protocole.TypeLoginRequest {
		rejet(adresse, "session déjà identifiée")
		return
	}

	ctx, annuler := context.WithTimeout(context.Background(), delaiTraitement)
	defer annuler()
	reponse := s.repondre(ctx, session, m)

	session.mu.Lock()
	session.seqRecu = seq
	session.reponse = reponse
	session.dernierMsg = time.Now()
	donnees, err := session.preparer(reponse)
	majSigne := session.identifie && time.Since(session.signeBD) > intervalleSigne
	if majSigne {
		session.signeBD = time.Now()
	}
	joueur := session.joueur
	session.mu.Unlock()
	if err != nil {
		slog.Error("encodage de la réponse", "erreur", err)
		return
	}
	s.envoyerBrut(adresse, donnees)

	if majSigne {
		if err := s.Depot.SigneDeVie(ctx, joueur, s.Pod); err != nil {
			slog.Warn("signe de vie", "erreur", err)
		}
	}
}

// poigneeDeMain répond à un HelloRequest : clé éphémère du serveur et signature ECDSA.
func (s *Serveur) poigneeDeMain(adresse *net.UDPAddr, d []byte) {
	m, err := protocole.Decoder(d, protocole.RecuParServeur, nil)
	if err != nil {
		rejet(adresse, err.Error())
		return
	}
	pubClient, _ := m.Brut(protocole.ChampClePublique)
	cle := adresse.String()

	s.mu.Lock()
	// HelloRequest répété (le HelloResponse s'est perdu) : même réponse, mêmes clés.
	if ancienne := s.parAdresse[cle]; ancienne != nil {
		ancienne.mu.Lock()
		identique := !ancienne.identifie && bytes.Equal(ancienne.pubClient, pubClient)
		hello := ancienne.hello
		ancienne.mu.Unlock()
		if identique {
			s.mu.Unlock()
			s.envoyerBrut(adresse, hello)
			return
		}
	}
	if len(s.toutes) >= maxSessions || s.nonIdentifies() >= maxNonIdentifies {
		s.mu.Unlock()
		rejet(adresse, "trop de sessions")
		return
	}
	s.mu.Unlock()

	privee, err := chiffrement.GenererCleEphemere()
	if err != nil {
		slog.Error("clé éphémère", "erreur", err)
		return
	}
	cles, err := chiffrement.DeriverCles(privee, pubClient)
	if err != nil {
		rejet(adresse, err.Error())
		return
	}
	pubServeur := privee.PublicKey().Bytes()
	signature, err := chiffrement.SignerPoigneeDeMain(s.ClePrivee, pubClient, pubServeur)
	if err != nil {
		slog.Error("signature", "erreur", err)
		return
	}
	reponse := protocole.Nouveau(protocole.TypeHelloResponse).
		AjouterByte(protocole.ChampCode, protocole.CodeSucces).
		Ajouter(protocole.ChampClePublique, pubServeur).
		Ajouter(protocole.ChampSignature, signature)
	donnees, err := protocole.Encoder(reponse, nil)
	if err != nil {
		slog.Error("encodage du HelloResponse", "erreur", err)
		return
	}

	session := &Session{
		adresse:    adresse,
		cles:       cles,
		pubClient:  pubClient,
		hello:      donnees,
		dernierMsg: time.Now(),
	}
	s.mu.Lock()
	// Une ancienne session à cette adresse n'est plus joignable par l'adresse ; si elle était
	// identifiée, elle reste associée au joueur jusqu'à son LoginRequest suivant ou à son expiration.
	if ancienne := s.parAdresse[cle]; ancienne != nil {
		ancienne.mu.Lock()
		identifiee := ancienne.identifie
		ancienne.mu.Unlock()
		if !identifiee {
			delete(s.toutes, ancienne)
		}
	}
	s.parAdresse[cle] = session
	s.toutes[session] = struct{}{}
	s.mu.Unlock()

	s.envoyerBrut(adresse, donnees)
}

// nonIdentifies compte les poignées de main sans LoginRequest. Appelé avec s.mu verrouillé.
func (s *Serveur) nonIdentifies() int {
	n := 0
	for session := range s.toutes {
		session.mu.Lock()
		if !session.identifie {
			n++
		}
		session.mu.Unlock()
	}
	return n
}

// repondre traite une requête et retourne la réponse (sans numéro de séquence).
func (s *Serveur) repondre(ctx context.Context, session *Session, m *protocole.Message) *protocole.Message {
	switch m.Type {
	case protocole.TypeLoginRequest:
		return s.login(ctx, session, m)

	case protocole.TypePing:
		pong := protocole.Nouveau(protocole.TypePong)
		if partie, demiCoups, ok := s.Jeu.PartieEnCours(ctx, session.infos().Joueur); ok {
			pong.AjouterUUID(protocole.ChampPartie, partie).AjouterInt(protocole.ChampDemiCoups, demiCoups)
		}
		return pong

	case protocole.TypeStatutRequest:
		return s.statut(ctx, session, m)

	default: // GameRequest, ActionRequest
		r := s.Jeu.Traiter(ctx, session.infos(), m)
		if r == nil {
			r = protocole.Nouveau(reponseA(m.Type)).AjouterByte(protocole.ChampCode, protocole.CodePartieIndisponible)
		}
		return r
	}
}

// reponseA donne le type de réponse d'une requête.
func reponseA(t byte) byte {
	switch t {
	case protocole.TypeGameRequest:
		return protocole.TypeGameResponse
	case protocole.TypeActionRequest:
		return protocole.TypeActionResponse
	case protocole.TypeStatutRequest:
		return protocole.TypeStatutResponse
	case protocole.TypeLoginRequest:
		return protocole.TypeLoginResponse
	}
	return protocole.TypePong
}

// login valide le JWT (algorithme, expiration, révocation) et associe la session au joueur
// désigné par son sub. Une session existante du même joueur est remplacée.
func (s *Serveur) login(ctx context.Context, session *Session, m *protocole.Message) *protocole.Message {
	refus := func(code byte) *protocole.Message {
		return protocole.Nouveau(protocole.TypeLoginResponse).AjouterByte(protocole.ChampCode, code)
	}
	jeton, _ := m.String(protocole.ChampJeton)
	statut, _ := m.Byte(protocole.ChampStatut)

	claims, err := s.Validateur.ValiderAcces(ctx, jeton)
	if err != nil {
		slog.Info("LoginRequest refusé", "adresse", session.adresse.String(), "raison", err)
		return refus(protocole.CodeIdentificationRefuse)
	}
	id, _ := claims.Joueur()
	compte, err := s.Depot.JoueurParUUID(ctx, id)
	if errors.Is(err, bd.ErrIntrouvable) {
		return refus(protocole.CodeJoueurInconnu)
	}
	if err != nil {
		slog.Error("LoginRequest : lecture du joueur", "erreur", err)
		return refus(protocole.CodeIdentificationRefuse)
	}
	if err := s.Depot.MarquerConnecte(ctx, id, s.Pod, statut); err != nil {
		slog.Error("LoginRequest : joueurs connectés", "erreur", err)
		return refus(protocole.CodeIdentificationRefuse)
	}

	s.mu.Lock()
	if ancienne := s.parJoueur[id]; ancienne != nil && ancienne != session {
		s.retirer(ancienne) // la nouvelle session remplace l'ancienne, sans suspendre la partie
		slog.Info("session remplacée", "joueur", id)
	}
	s.parJoueur[id] = session
	s.mu.Unlock()

	session.mu.Lock()
	session.identifie = true
	session.joueur = id
	session.nom = compte.Utilisateur
	session.statut = statut
	session.signeBD = time.Now()
	session.mu.Unlock()

	if s.Relais != nil {
		s.Relais.SessionOuverte(id) // l'ancienne session est peut-être sur un autre pod
	}
	slog.Info("joueur identifié", "joueur", id, "utilisateur", compte.Utilisateur, "adresse", session.adresse.String())
	return protocole.Nouveau(protocole.TypeLoginResponse).
		AjouterByte(protocole.ChampCode, protocole.CodeSucces).
		AjouterString(protocole.ChampUtilisateur, compte.Utilisateur)
}

// statut change le statut ; passer à inactif suspend la partie en cours.
func (s *Serveur) statut(ctx context.Context, session *Session, m *protocole.Message) *protocole.Message {
	statut, _ := m.Byte(protocole.ChampStatut)
	session.mu.Lock()
	session.statut = statut
	joueur := session.joueur
	session.mu.Unlock()

	reponse := protocole.Nouveau(protocole.TypeStatutResponse)
	if err := s.Depot.ChangerStatut(ctx, joueur, s.Pod, statut); err != nil {
		slog.Error("changement de statut", "erreur", err)
	}
	reponse.AjouterByte(protocole.ChampCode, protocole.CodeSucces)
	if partie, ok := s.Jeu.StatutChange(ctx, joueur, statut == protocole.StatutActif); ok {
		reponse.AjouterUUID(protocole.ChampPartie, partie)
	}
	return reponse
}

// retirer enlève une session des tables. Appelé avec s.mu verrouillé.
func (s *Serveur) retirer(session *Session) {
	session.mu.Lock()
	session.fermee = true
	adresse := session.adresse.String()
	joueur, identifie := session.joueur, session.identifie
	session.mu.Unlock()

	delete(s.toutes, session)
	if s.parAdresse[adresse] == session {
		delete(s.parAdresse, adresse)
	}
	if identifie && s.parJoueur[joueur] == session {
		delete(s.parJoueur, joueur)
	}
}

// surveillerSessions ferme les sessions sans aucun message depuis ExpirationSession.
func (s *Serveur) surveillerSessions(ctx context.Context) {
	periode := s.ExpirationSession / 6
	if periode < 100*time.Millisecond {
		periode = 100 * time.Millisecond
	}
	t := time.NewTicker(periode)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.fermerExpirees()
		}
	}
}

func (s *Serveur) fermerExpirees() {
	limite := time.Now().Add(-s.ExpirationSession)
	var fermees []uuid.UUID

	s.mu.Lock()
	for session := range s.toutes {
		session.mu.Lock()
		expiree := session.dernierMsg.Before(limite)
		joueur, identifie := session.joueur, session.identifie
		courante := identifie && s.parJoueur[joueur] == session
		session.mu.Unlock()
		if !expiree {
			continue
		}
		s.retirer(session)
		if courante {
			fermees = append(fermees, joueur)
		}
	}
	s.mu.Unlock()

	for _, joueur := range fermees {
		slog.Info("session fermée : aucun message", "joueur", joueur, "delai", s.ExpirationSession)
		ctx, annuler := context.WithTimeout(context.Background(), delaiTraitement)
		if err := s.Depot.RetirerConnecte(ctx, joueur, s.Pod); err != nil {
			slog.Warn("retrait des connectés", "erreur", err)
		}
		s.Jeu.SessionFermee(ctx, joueur) // suspend aussitôt la partie en cours
		annuler()
	}
}

// Envoyer livre un Evenement (ou tout message serveur → client sans requête) au joueur, s'il a
// une session sur ce pod. Retourne false sinon.
func (s *Serveur) Envoyer(joueur uuid.UUID, m *protocole.Message) bool {
	s.mu.Lock()
	session := s.parJoueur[joueur]
	s.mu.Unlock()
	if session == nil {
		return false
	}
	session.mu.Lock()
	if session.fermee {
		session.mu.Unlock()
		return false
	}
	donnees, err := session.preparer(m)
	adresse := session.adresse
	session.mu.Unlock()
	if err != nil {
		slog.Error("encodage de l'événement", "erreur", err)
		return false
	}
	s.envoyerBrut(adresse, donnees)
	return true
}

// AUneSession indique si le joueur a une session sur ce pod.
func (s *Serveur) AUneSession(joueur uuid.UUID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.parJoueur[joueur] != nil
}

// FermerSessionDe ferme la session locale du joueur parce qu'une nouvelle session l'a remplacée
// sur un autre pod : ni suspension de la partie ni retrait des connectés.
func (s *Serveur) FermerSessionDe(joueur uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if session := s.parJoueur[joueur]; session != nil {
		s.retirer(session)
		slog.Info("session fermée : remplacée sur un autre pod", "joueur", joueur)
	}
}

// JeuIndisponible est le gestionnaire par défaut, avant le branchement du jeu.
type JeuIndisponible struct{}

func (JeuIndisponible) Traiter(_ context.Context, _ Infos, m *protocole.Message) *protocole.Message {
	return protocole.Nouveau(reponseA(m.Type)).AjouterByte(protocole.ChampCode, protocole.CodePartieIndisponible)
}
func (JeuIndisponible) PartieEnCours(context.Context, uuid.UUID) (uuid.UUID, uint32, bool) {
	return uuid.Nil, 0, false
}
func (JeuIndisponible) StatutChange(context.Context, uuid.UUID, bool) (uuid.UUID, bool) {
	return uuid.Nil, false
}
func (JeuIndisponible) SessionFermee(context.Context, uuid.UUID) {}
