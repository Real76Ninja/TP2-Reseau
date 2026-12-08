// Commande charge : génère de la charge sur le serveur pour faire réagir le HPA.
// Elle ouvre plusieurs sessions (API HTTPS puis poignée de main UDP) et joue sans arrêt des
// parties en solitaire contre Stockfish au niveau expert : chaque réponse de Stockfish coûte
// environ 500 ms de CPU au pod qui détient la session.
//
// Usage : charge -config dev/client-a-cluster.json -sessions 20 -duree 3m
//
// Les comptes créés sont gardés dans un fichier (par défaut charge-comptes.json, à côté de la
// configuration) : l'API limite les inscriptions à 20 par heure et par adresse.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"math/big"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"tp2echecs/internal/client/api"
	"tp2echecs/internal/client/config"
	"tp2echecs/internal/client/session"
	"tp2echecs/internal/protocole"
)

type compte struct {
	Utilisateur string `json:"utilisateur"`
	MotDePasse  string `json:"mot_de_passe"`
}

type compteurs struct {
	actives, coups, parties, erreurs atomic.Int64
}

func main() {
	cheminConfig := flag.String("config", "dev/client-a-cluster.json", "configuration du client (serveur, ports, clé publique, certificat)")
	nbSessions := flag.Int("sessions", 20, "nombre de sessions simultanées")
	duree := flag.Duration("duree", 3*time.Minute, "durée de la charge")
	fichierComptes := flag.String("comptes", "", "fichier des comptes de charge (défaut : charge-comptes.json à côté de la configuration)")
	flag.Parse()

	cfg, err := config.Charger(*cheminConfig)
	if err != nil {
		fmt.Fprintln(os.Stderr, "configuration :", err)
		os.Exit(1)
	}
	if *fichierComptes == "" {
		*fichierComptes = filepath.Join(filepath.Dir(*cheminConfig), "charge-comptes.json")
	}
	pool, err := cfg.PoolCertificats()
	if err != nil {
		fmt.Fprintln(os.Stderr, "certificat :", err)
		os.Exit(1)
	}
	client := api.Nouveau(cfg.URLAPI(), pool)

	ctx, arreter := signal.NotifyContext(context.Background(), os.Interrupt)
	defer arreter()

	comptes, err := preparerComptes(ctx, client, *fichierComptes, *nbSessions)
	if err != nil {
		fmt.Fprintln(os.Stderr, "comptes :", err)
		os.Exit(1)
	}

	ctx, annuler := context.WithTimeout(ctx, *duree)
	defer annuler()
	var c compteurs
	var wg sync.WaitGroup
	for i, cpt := range comptes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			time.Sleep(time.Duration(i) * 150 * time.Millisecond) // démarrage étalé
			jouerEnBoucle(ctx, cfg, client, cpt, &c)
		}()
	}

	debut := time.Now()
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	fini := make(chan struct{})
	go func() { wg.Wait(); close(fini) }()
	for {
		select {
		case <-ticker.C:
			fmt.Printf("%4.0fs  sessions=%d  coups=%d  parties=%d  erreurs=%d\n",
				time.Since(debut).Seconds(), c.actives.Load(), c.coups.Load(), c.parties.Load(), c.erreurs.Load())
		case <-fini:
			fmt.Printf("terminé : %d coups joués, %d parties, %d erreurs en %s\n",
				c.coups.Load(), c.parties.Load(), c.erreurs.Load(), time.Since(debut).Round(time.Second))
			return
		}
	}
}

// preparerComptes relit les comptes enregistrés et en crée au besoin.
func preparerComptes(ctx context.Context, client *api.Client, fichier string, n int) ([]compte, error) {
	var comptes []compte
	if d, err := os.ReadFile(fichier); err == nil {
		if err := json.Unmarshal(d, &comptes); err != nil {
			return nil, fmt.Errorf("%s : %w", fichier, err)
		}
	}
	for len(comptes) < n {
		mdp := aleatoire(16)
		_, nom, err := client.Inscription(ctx, mdp)
		if err != nil {
			if len(comptes) > 0 {
				slog.Warn("inscription refusée : on continue avec les comptes existants", "comptes", len(comptes), "erreur", err)
				break
			}
			return nil, err
		}
		comptes = append(comptes, compte{Utilisateur: nom, MotDePasse: mdp})
		d, _ := json.MarshalIndent(comptes, "", "  ")
		if err := os.WriteFile(fichier, d, 0o600); err != nil {
			return nil, err
		}
	}
	return comptes[:min(n, len(comptes))], nil
}

// partieEnCours survit à une session perdue : comme le vrai client, on reprend la même partie
// (action 7) après s'être reconnecté, au lieu d'en demander une nouvelle (refusée, code 8).
type partieEnCours struct {
	id      uuid.UUID
	couleur byte
}

// jouerEnBoucle ouvre une session et enchaîne les parties jusqu'à la fin de la charge ;
// une session perdue (serveur saturé : pas de réponse après trois renvois) est rouverte sur un
// nouveau socket, que le Service peut envoyer sur un autre pod.
func jouerEnBoucle(ctx context.Context, cfg *config.Config, client *api.Client, cpt compte, c *compteurs) {
	var p partieEnCours
	for ctx.Err() == nil {
		attente, err := uneSession(ctx, cfg, client, cpt, &p, c)
		if err != nil && ctx.Err() == nil {
			c.erreurs.Add(1)
			slog.Warn("session", "utilisateur", cpt.Utilisateur, "erreur", err)
			attendre(ctx, attente)
		}
	}
}

func uneSession(ctx context.Context, cfg *config.Config, client *api.Client, cpt compte, p *partieEnCours, c *compteurs) (time.Duration, error) {
	cnx, err := client.Login(ctx, cpt.Utilisateur, cpt.MotDePasse)
	if err != nil {
		return 5 * time.Second, fmt.Errorf("login : %w", err)
	}
	cle, err := cfg.ClePublique()
	if err != nil {
		return time.Minute, err
	}
	s, err := session.Ouvrir(ctx, cfg.AdresseUDP(), cle)
	if err != nil {
		return 2 * time.Second, fmt.Errorf("poignée de main : %w", err)
	}
	defer s.Fermer()
	r, err := s.Requete(ctx, protocole.Nouveau(protocole.TypeLoginRequest).
		AjouterString(protocole.ChampJeton, cnx.AccessToken).
		AjouterByte(protocole.ChampStatut, protocole.StatutActif))
	if err != nil {
		return 2 * time.Second, err
	}
	if code, _ := r.Byte(protocole.ChampCode); code != protocole.CodeSucces {
		return 5 * time.Second, fmt.Errorf("LoginRequest : code %d", code)
	}
	go func() { // vider les événements (aucun attendu en solitaire)
		for range s.Evenements() {
		}
	}()
	c.actives.Add(1)
	defer c.actives.Add(-1)

	for ctx.Err() == nil {
		if err := unePartie(ctx, s, p, c); err != nil {
			if errors.Is(err, errPartieAilleurs) {
				return 30 * time.Second, err // partie d'une exécution précédente : elle expirera
			}
			return time.Second, err
		}
	}
	return 0, nil
}

var errPartieAilleurs = errors.New("une partie inconnue de ce générateur est en cours (elle sera suspendue à son expiration)")

func unePartie(ctx context.Context, s *session.Session, p *partieEnCours, c *compteurs) error {
	var position string
	if p.id != uuid.Nil {
		// Reprise après une session perdue.
		r, err := s.Requete(ctx, action(p.id, protocole.ActionEtat))
		if err != nil {
			return err
		}
		etat, _ := r.Byte(protocole.ChampEtat)
		if code, _ := r.Byte(protocole.ChampCode); code != protocole.CodeSucces || (etat != protocole.EtatEnCours && etat != protocole.EtatEchec) {
			p.id = uuid.Nil // terminée ou suspendue entre-temps : on en commence une autre
			return nil
		}
		position, _ = r.String(protocole.ChampPosition)
	} else {
		r, err := s.Requete(ctx, protocole.Nouveau(protocole.TypeGameRequest).
			AjouterByte(protocole.ChampMode, protocole.ModeSolitaire).
			AjouterByte(protocole.ChampNiveau, protocole.NiveauExpert))
		if err != nil {
			return err
		}
		switch code, _ := r.Byte(protocole.ChampCode); code {
		case protocole.CodeSucces:
		case protocole.CodePartieDejaEnCours:
			return errPartieAilleurs
		default:
			return fmt.Errorf("GameRequest : code %d", code)
		}
		p.id, _ = r.UUID(protocole.ChampPartie)
		p.couleur, _ = r.Byte(protocole.ChampCouleur)
		position, _ = r.String(protocole.ChampPosition)
		c.parties.Add(1)
	}

	for coups := 0; coups < 40 && ctx.Err() == nil; coups++ {
		coup, err := choisirCoup(ctx, s, p.id, p.couleur, position)
		if err != nil {
			return err
		}
		if coup == "" {
			break // plus aucun coup : la partie est finie
		}
		r, err := s.Requete(ctx, action(p.id, protocole.ActionJouer).AjouterString(protocole.ChampCoup, coup))
		if err != nil {
			return err
		}
		if code, _ := r.Byte(protocole.ChampCode); code != protocole.CodeSucces {
			return fmt.Errorf("coup %s : code %d", coup, code)
		}
		c.coups.Add(1)
		position, _ = r.String(protocole.ChampPosition)
		if etat, _ := r.Byte(protocole.ChampEtat); etat != protocole.EtatEnCours && etat != protocole.EtatEchec {
			p.id = uuid.Nil
			return nil
		}
	}
	// Au bout de 40 coups (ou à la fin de la charge), on abandonne pour recommencer une partie.
	_, err := s.Requete(context.WithoutCancel(ctx), action(p.id, protocole.ActionAbandonner))
	if err == nil {
		p.id = uuid.Nil
	}
	return err
}

// choisirCoup demande au serveur les coups possibles de nos pièces, dans un ordre aléatoire,
// et en tire un au hasard. Le générateur ne connaît pas les règles : il lit seulement dans la
// FEN où sont ses pièces.
func choisirCoup(ctx context.Context, s *session.Session, partie uuid.UUID, couleur byte, fen string) (string, error) {
	if fen == "" { // position absente de la réponse : on la redemande (action 7)
		r, err := s.Requete(ctx, action(partie, protocole.ActionEtat))
		if err != nil {
			return "", err
		}
		fen, _ = r.String(protocole.ChampPosition)
	}
	cases := casesDe(fen, couleur == protocole.CouleurBlancs)
	melanger(cases)
	for _, cs := range cases {
		r, err := s.Requete(ctx, action(partie, protocole.ActionCoupsPossibles).AjouterString(protocole.ChampCase, cs))
		if err != nil {
			return "", err
		}
		if coups := r.Strings(protocole.ChampCoup); len(coups) > 0 {
			return coups[hasard(len(coups))], nil
		}
	}
	return "", nil
}

func casesDe(fen string, blancs bool) []string {
	var cases []string
	champs := strings.Fields(fen)
	if len(champs) == 0 {
		return nil
	}
	rangees := strings.Split(champs[0], "/")
	for r, ligne := range rangees {
		f := 0
		for _, ch := range ligne {
			switch {
			case ch >= '1' && ch <= '8':
				f += int(ch - '0')
			default:
				if (ch >= 'A' && ch <= 'Z') == blancs {
					cases = append(cases, fmt.Sprintf("%c%d", 'a'+f, 8-r))
				}
				f++
			}
		}
	}
	return cases
}

func action(partie uuid.UUID, a byte) *protocole.Message {
	return protocole.Nouveau(protocole.TypeActionRequest).
		AjouterUUID(protocole.ChampPartie, partie).
		AjouterByte(protocole.ChampAction, a)
}

func hasard(n int) int {
	v, _ := rand.Int(rand.Reader, big.NewInt(int64(n)))
	return int(v.Int64())
}

func melanger(t []string) {
	for i := len(t) - 1; i > 0; i-- {
		j := hasard(i + 1)
		t[i], t[j] = t[j], t[i]
	}
}

func aleatoire(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func attendre(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
