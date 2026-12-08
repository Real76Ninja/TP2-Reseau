package jeu

// Tests d'intégration : vraie base MariaDB (conteneur de développement, scripts/dev-bd.ps1) et
// vrai Stockfish. Ignorés si l'un des deux est indisponible.

import (
	"bufio"
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"tp2echecs/internal/protocole"
	"tp2echecs/internal/serveur/bd"
	"tp2echecs/internal/serveur/regles"
	"tp2echecs/internal/serveur/stockfish"
	"tp2echecs/internal/serveur/udp"
)

// livreurTest garde les événements livrés à chaque joueur.
type livreurTest struct {
	mu   sync.Mutex
	recu map[uuid.UUID][]*protocole.Message
}

func (l *livreurTest) Livrer(j uuid.UUID, m *protocole.Message) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.recu[j] = append(l.recu[j], m)
}

// prendre retire et retourne les événements reçus par j.
func (l *livreurTest) prendre(j uuid.UUID) []*protocole.Message {
	l.mu.Lock()
	defer l.mu.Unlock()
	r := l.recu[j]
	l.recu[j] = nil
	return r
}

type banc struct {
	t       *testing.T
	base    *bd.BD
	g       *Gestionnaire
	livreur *livreurTest
	moteur  *stockfish.Moteur
}

func dsnDev() string {
	f, err := os.Open("../../../dev/secrets.env")
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if mdp, ok := strings.CutPrefix(sc.Text(), "DB_PASSWORD="); ok {
			return "echecs:" + mdp + "@tcp(127.0.0.1:3306)/echecs?parseTime=true&loc=UTC&timeout=3s&clientFoundRows=true"
		}
	}
	return ""
}

func nouveauBanc(t *testing.T) *banc {
	t.Helper()
	dsn := os.Getenv("TEST_DSN")
	if dsn == "" {
		dsn = dsnDev()
	}
	if dsn == "" {
		t.Skip("aucune base de test (dev/secrets.env ou TEST_DSN)")
	}
	ctx := context.Background()
	base, err := bd.Ouvrir(ctx, dsn, 3*time.Second)
	if err != nil {
		t.Skipf("base de test injoignable : %v", err)
	}
	t.Cleanup(func() { base.Fermer() })
	if err := base.CreerSchema(ctx); err != nil {
		t.Fatal(err)
	}
	m, err := stockfish.Demarrer(stockfish.CheminStockfish())
	if err != nil {
		t.Skipf("Stockfish indisponible : %v", err)
	}
	t.Cleanup(m.Fermer)

	l := &livreurTest{recu: map[uuid.UUID][]*protocole.Message{}}
	g := Nouveau(Options{
		Depot: base, Moteur: m, Livreur: l,
		ExpirationPartie: 10 * time.Minute, ExpirationInvit: 2 * time.Minute, DureeSession: 30 * time.Second,
	})
	return &banc{t: t, base: base, g: g, livreur: l, moteur: m}
}

// joueur crée un compte connecté et actif.
func (b *banc) joueur() udp.Infos {
	b.t.Helper()
	ctx := context.Background()
	id := uuid.New()
	nom := "test-" + id.String()[:8] + "-0000"
	if err := b.base.CreerJoueur(ctx, bd.Joueur{UUID: id, Utilisateur: nom, Hash: strings.Repeat("x", 60)}); err != nil {
		b.t.Fatal(err)
	}
	if err := b.base.MarquerConnecte(ctx, id, "pod-test", protocole.StatutActif); err != nil {
		b.t.Fatal(err)
	}
	return udp.Infos{Joueur: id, Utilisateur: nom, Statut: protocole.StatutActif}
}

func (b *banc) envoyer(j udp.Infos, m *protocole.Message) *protocole.Message {
	b.t.Helper()
	r := b.g.Traiter(context.Background(), j, m)
	if r == nil {
		b.t.Fatal("réponse nil")
	}
	return r
}

func code(m *protocole.Message) byte { c, _ := m.Byte(protocole.ChampCode); return c }
func etat(m *protocole.Message) byte { e, _ := m.Byte(protocole.ChampEtat); return e }

func action(partie uuid.UUID, a byte) *protocole.Message {
	return protocole.Nouveau(protocole.TypeActionRequest).
		AjouterUUID(protocole.ChampPartie, partie).AjouterByte(protocole.ChampAction, a)
}

func coup(partie uuid.UUID, c string) *protocole.Message {
	return action(partie, protocole.ActionJouer).AjouterString(protocole.ChampCoup, c)
}

func solitaire(niveau byte) *protocole.Message {
	return protocole.Nouveau(protocole.TypeGameRequest).
		AjouterByte(protocole.ChampMode, protocole.ModeSolitaire).AjouterByte(protocole.ChampNiveau, niveau)
}

func inviter(adv uuid.UUID) *protocole.Message {
	return protocole.Nouveau(protocole.TypeGameRequest).
		AjouterByte(protocole.ChampMode, protocole.ModeEnLigne).AjouterUUID(protocole.ChampAdversaire, adv)
}

func repondre(partie uuid.UUID, oui bool) *protocole.Message {
	r := byte(0)
	if oui {
		r = 1
	}
	return protocole.Nouveau(protocole.TypeGameRequest).
		AjouterUUID(protocole.ChampPartie, partie).AjouterByte(protocole.ChampReponse, r)
}

func (b *banc) unEvenement(j uuid.UUID, typ byte) *protocole.Message {
	b.t.Helper()
	evts := b.livreur.prendre(j)
	if len(evts) != 1 {
		b.t.Fatalf("%d événements reçus, 1 attendu (type %d)", len(evts), typ)
	}
	if t, _ := evts[0].Byte(protocole.ChampTypeEvenement); t != typ {
		b.t.Fatalf("événement %d reçu, %d attendu", t, typ)
	}
	return evts[0]
}

// partieEnLigne : A invite B, B accepte ; retourne la partie, le joueur blanc et le noir.
func (b *banc) partieEnLigne(a, bb udp.Infos) (uuid.UUID, udp.Infos, udp.Infos) {
	b.t.Helper()
	r := b.envoyer(a, inviter(bb.Joueur))
	if code(r) != 0 {
		b.t.Fatalf("invitation : code %d", code(r))
	}
	partie, _ := r.UUID(protocole.ChampPartie)
	b.unEvenement(bb.Joueur, protocole.EvtInvitation)
	r = b.envoyer(bb, repondre(partie, true))
	if code(r) != 0 {
		b.t.Fatalf("acceptation : code %d", code(r))
	}
	b.unEvenement(a.Joueur, protocole.EvtPartieCommencee)
	if c, _ := r.Byte(protocole.ChampCouleur); c == protocole.CouleurBlancs {
		return partie, bb, a
	}
	return partie, a, bb
}

// ---------------------------------------------------------------------------

func TestPartieSolitaire(t *testing.T) {
	b := nouveauBanc(t)
	j := b.joueur()
	ctx := context.Background()

	r := b.envoyer(j, solitaire(protocole.NiveauDebutant))
	if code(r) != 0 {
		t.Fatalf("GameResponse : code %d", code(r))
	}
	partie, _ := r.UUID(protocole.ChampPartie)
	couleur, _ := r.Byte(protocole.ChampCouleur)
	fen, _ := r.String(protocole.ChampPosition)
	if couleur == protocole.CouleurNoirs != r.A(protocole.ChampCoup) {
		t.Fatal("le premier coup de Stockfish (17) doit être présent si et seulement si le joueur a les noirs")
	}
	if regles.Trait(fen) != couleur {
		t.Fatal("ce n'est pas au joueur de jouer après le GameResponse")
	}

	// Une seule partie à la fois.
	if c := code(b.envoyer(j, solitaire(0))); c != protocole.CodePartieDejaEnCours {
		t.Errorf("deuxième partie : code %d, 8 attendu", c)
	}
	// Coup illégal, coup mal formé.
	if c := code(b.envoyer(j, coup(partie, "a1a8"))); c != protocole.CodeCoupInvalide {
		t.Errorf("coup illégal : code %d", c)
	}
	// Coups possibles d'un cavalier.
	caseCavalier := "g1"
	if couleur == protocole.CouleurNoirs {
		caseCavalier = "g8"
	}
	r = b.envoyer(j, action(partie, protocole.ActionCoupsPossibles).AjouterString(protocole.ChampCase, caseCavalier))
	if code(r) != 0 || len(r.Strings(protocole.ChampCoup)) == 0 {
		t.Fatalf("coups possibles : code %d, %v", code(r), r.Strings(protocole.ChampCoup))
	}

	// Trois coups : chaque réponse contient l'état, la position, les demi-coups et le coup de Stockfish.
	for i := 0; i < 3; i++ {
		legaux, _ := b.moteur.CoupsLegaux(ctx, fen)
		r = b.envoyer(j, coup(partie, legaux[0]))
		if code(r) != 0 {
			t.Fatalf("coup %s : code %d", legaux[0], code(r))
		}
		fen, _ = r.String(protocole.ChampPosition)
		n, _ := r.Int(protocole.ChampDemiCoups)
		if !r.A(protocole.ChampCoup) || !r.A(protocole.ChampEtat) || n == 0 || regles.Trait(fen) != couleur {
			t.Fatalf("ActionResponse incomplet : %+v", r.Champs)
		}
	}
	if p, n, ok := b.g.PartieEnCours(ctx, j.Joueur); !ok || p != partie || n == 0 {
		t.Errorf("PartieEnCours : %v %d %v", p, n, ok)
	}

	// État (action 7).
	r = b.envoyer(j, action(partie, protocole.ActionEtat))
	if f, _ := r.String(protocole.ChampPosition); code(r) != 0 || f != fen || !r.A(protocole.ChampCoup) || !r.A(protocole.ChampCouleur) {
		t.Fatalf("état : %+v", r.Champs)
	}

	// Nulle proposée à Stockfish : refusée (événement 5).
	b.envoyer(j, action(partie, protocole.ActionProposerNulle))
	b.unEvenement(j.Joueur, protocole.EvtNulleRefusee)

	// Sauvegarder, puis reprendre : même position, même couleur.
	if c := code(b.envoyer(j, action(partie, protocole.ActionSauvegarder))); c != 0 {
		t.Fatalf("sauvegarde : code %d", c)
	}
	if c := code(b.envoyer(j, coup(partie, "e2e4"))); c != protocole.CodePartieIndisponible {
		t.Errorf("coup dans une partie suspendue : code %d", c)
	}
	sauvees, _ := b.base.PartiesSauvegardees(ctx, j.Joueur, 30*time.Second)
	if len(sauvees) != 1 || sauvees[0].Adversaire != "stockfish" || !sauvees[0].AdversaireConnecte || sauvees[0].Position != fen {
		t.Fatalf("GET /parties : %+v", sauvees)
	}
	r = b.envoyer(j, protocole.Nouveau(protocole.TypeGameRequest).AjouterUUID(protocole.ChampPartie, partie))
	if f, _ := r.String(protocole.ChampPosition); code(r) != 0 || f != fen {
		t.Fatalf("reprise : code %d, %q", code(r), f)
	}
	if c, _ := r.Byte(protocole.ChampCouleur); c != couleur {
		t.Error("la couleur a changé à la reprise")
	}

	// Abandon.
	r = b.envoyer(j, action(partie, protocole.ActionAbandonner))
	if code(r) != 0 || etat(r) != protocole.EtatAbandon {
		t.Fatalf("abandon : code %d, état %d", code(r), etat(r))
	}
	if r = b.envoyer(j, action(partie, protocole.ActionEtat)); etat(r) != protocole.EtatAbandon {
		t.Errorf("état après abandon : %d", etat(r))
	}
}

func TestMatDuSotEnLigne(t *testing.T) {
	b := nouveauBanc(t)
	a, bb := b.joueur(), b.joueur()

	// L'invitation en attente compte comme une partie : A ne peut rien lancer d'autre.
	r := b.envoyer(a, inviter(bb.Joueur))
	partie, _ := r.UUID(protocole.ChampPartie)
	evt := b.unEvenement(bb.Joueur, protocole.EvtInvitation)
	if inv, _ := evt.UUID(protocole.ChampAdversaire); inv != a.Joueur {
		t.Fatal("l'invitation ne désigne pas l'inviteur")
	}
	if nom, _ := evt.String(protocole.ChampUtilisateur); nom != a.Utilisateur {
		t.Errorf("nom de l'inviteur : %q", nom)
	}
	if c := code(b.envoyer(a, solitaire(0))); c != protocole.CodePartieDejaEnCours {
		t.Errorf("solitaire pendant une invitation : code %d", c)
	}
	c := b.joueur()
	if c := code(b.envoyer(c, inviter(a.Joueur))); c != protocole.CodeAdversaireIndispo {
		t.Errorf("inviter un joueur qui a une invitation en attente : code %d", c)
	}
	if code(b.envoyer(c, inviter(c.Joueur))) != protocole.CodeAdversaireIndispo {
		t.Error("s'inviter soi-même accepté")
	}
	if code(b.envoyer(c, inviter(uuid.New()))) != protocole.CodeJoueurInconnu {
		t.Error("joueur inconnu : code 3 attendu")
	}

	r = b.envoyer(bb, repondre(partie, true))
	b.unEvenement(a.Joueur, protocole.EvtPartieCommencee)
	blancs, noirs := a, bb
	if col, _ := r.Byte(protocole.ChampCouleur); col == protocole.CouleurBlancs {
		blancs, noirs = bb, a
	}

	if c := code(b.envoyer(noirs, coup(partie, "e7e5"))); c != protocole.CodePasVotreTour {
		t.Errorf("noirs en premier : code %d", c)
	}
	sequence := []struct {
		j    udp.Infos
		coup string
	}{{blancs, "f2f3"}, {noirs, "e7e5"}, {blancs, "g2g4"}, {noirs, "d8h4"}}
	for i, s := range sequence {
		r := b.envoyer(s.j, coup(partie, s.coup))
		if code(r) != 0 {
			t.Fatalf("%s : code %d", s.coup, code(r))
		}
		adv := blancs
		if s.j == blancs {
			adv = noirs
		}
		e := b.unEvenement(adv.Joueur, protocole.EvtCoupAdversaire)
		if cp, _ := e.String(protocole.ChampCoup); cp != s.coup {
			t.Errorf("événement 3 : coup %q", cp)
		}
		if n, _ := e.Int(protocole.ChampDemiCoups); n != uint32(i+1) {
			t.Errorf("événement 3 : %d demi-coups", n)
		}
		if i == 3 && (etat(r) != protocole.EtatMat || etat(e) != protocole.EtatMat) {
			t.Fatalf("mat attendu : réponse %d, événement %d", etat(r), etat(e))
		}
	}
	if code(b.envoyer(blancs, coup(partie, "a2a3"))) != protocole.CodePartieIndisponible {
		t.Error("coup après le mat accepté")
	}
}

func TestNulleEnLigne(t *testing.T) {
	b := nouveauBanc(t)
	partie, blancs, noirs := b.partieEnLigne(b.joueur(), b.joueur())

	if code(b.envoyer(noirs, action(partie, protocole.ActionAccepterNulle))) != protocole.CodePartieIndisponible {
		t.Error("accepter une nulle non proposée")
	}
	b.envoyer(blancs, action(partie, protocole.ActionProposerNulle))
	b.unEvenement(noirs.Joueur, protocole.EvtNulleProposee)
	b.envoyer(noirs, action(partie, protocole.ActionRefuserNulle))
	b.unEvenement(blancs.Joueur, protocole.EvtNulleRefusee)

	b.envoyer(blancs, action(partie, protocole.ActionProposerNulle))
	b.unEvenement(noirs.Joueur, protocole.EvtNulleProposee)
	r := b.envoyer(noirs, action(partie, protocole.ActionAccepterNulle))
	if code(r) != 0 || etat(r) != protocole.EtatNulle {
		t.Fatalf("nulle acceptée : code %d, état %d", code(r), etat(r))
	}
	if e := b.unEvenement(blancs.Joueur, protocole.EvtFinDePartie); etat(e) != protocole.EtatNulle {
		t.Errorf("événement 6 : état %d", etat(e))
	}
}

func TestRepetitionTroisFois(t *testing.T) {
	b := nouveauBanc(t)
	partie, blancs, noirs := b.partieEnLigne(b.joueur(), b.joueur())
	coups := []string{"g1f3", "g8f6", "f3g1", "f6g8", "g1f3", "g8f6", "f3g1", "f6g8"}
	var r *protocole.Message
	for i, c := range coups {
		j := blancs
		if i%2 == 1 {
			j = noirs
		}
		r = b.envoyer(j, coup(partie, c))
		b.livreur.prendre(blancs.Joueur)
		b.livreur.prendre(noirs.Joueur)
		if i < len(coups)-1 && etat(r) != protocole.EtatEnCours {
			t.Fatalf("coup %d : état %d", i+1, etat(r))
		}
	}
	if etat(r) != protocole.EtatNulle {
		t.Fatalf("position de départ pour la 3ᵉ fois : état %d, nulle attendue", etat(r))
	}
}

func TestSuspensionEtRepriseEnLigne(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	a, bb := b.joueur(), b.joueur()
	partie, blancs, noirs := b.partieEnLigne(a, bb)
	b.envoyer(blancs, coup(partie, "e2e4"))
	b.livreur.prendre(noirs.Joueur)

	// La session des noirs est fermée : partie suspendue, les blancs reçoivent l'événement 7.
	b.g.SessionFermee(ctx, noirs.Joueur)
	b.unEvenement(blancs.Joueur, protocole.EvtPartieSuspendue)
	for _, j := range []udp.Infos{blancs, noirs} {
		l, _ := b.base.PartiesSauvegardees(ctx, j.Joueur, 30*time.Second)
		if len(l) != 1 || l[0].Mode != "en_ligne" {
			t.Fatalf("GET /parties de %s : %+v", j.Utilisateur, l)
		}
	}

	// Reprise par les blancs : nouvelle invitation aux noirs, couleurs conservées.
	r := b.envoyer(blancs, protocole.Nouveau(protocole.TypeGameRequest).AjouterUUID(protocole.ChampPartie, partie))
	if code(r) != 0 {
		t.Fatalf("reprise : code %d", code(r))
	}
	b.unEvenement(noirs.Joueur, protocole.EvtInvitation)
	r = b.envoyer(noirs, repondre(partie, true))
	if c, _ := r.Byte(protocole.ChampCouleur); code(r) != 0 || c != protocole.CouleurNoirs {
		t.Fatalf("acceptation de la reprise : code %d, couleur %d", code(r), c)
	}
	b.unEvenement(blancs.Joueur, protocole.EvtPartieCommencee)
	if code(b.envoyer(noirs, coup(partie, "e7e5"))) != 0 {
		t.Error("la partie reprise ne continue pas où elle était")
	}
	b.livreur.prendre(blancs.Joueur)

	// Les noirs passent à inactif : la partie est suspendue, son UUID est retourné.
	if p, ok := b.g.StatutChange(ctx, noirs.Joueur, false); !ok || p != partie {
		t.Fatalf("StatutChange : %v %v", p, ok)
	}
	b.unEvenement(blancs.Joueur, protocole.EvtPartieSuspendue)
}

func TestInvitationRefuseeEtExpirations(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	a, bb := b.joueur(), b.joueur()

	r := b.envoyer(a, inviter(bb.Joueur))
	partie, _ := r.UUID(protocole.ChampPartie)
	b.livreur.prendre(bb.Joueur)
	b.envoyer(bb, repondre(partie, false))
	b.unEvenement(a.Joueur, protocole.EvtInvitationRefusee)
	if _, err := b.base.ChargerPartie(ctx, partie); err == nil {
		t.Error("invitation refusée encore en base")
	}

	// Invitation expirée : A et B reçoivent l'événement 2.
	b.g.ExpirationInvit = time.Millisecond
	r = b.envoyer(a, inviter(bb.Joueur))
	b.livreur.prendre(bb.Joueur)
	time.Sleep(20 * time.Millisecond)
	b.g.VerifierExpirations(ctx)
	b.unEvenement(a.Joueur, protocole.EvtInvitationRefusee)
	b.unEvenement(bb.Joueur, protocole.EvtInvitationRefusee)

	// Partie expirée 10 minutes (ici 1 ms) après son dernier coup : événement 7 aux deux joueurs.
	b.g.ExpirationInvit = 2 * time.Minute
	partie, blancs, noirs := b.partieEnLigne(a, bb)
	b.g.ExpirationPartie = time.Millisecond
	b.envoyer(blancs, coup(partie, "d2d4"))
	b.livreur.prendre(noirs.Joueur)
	time.Sleep(20 * time.Millisecond)
	b.g.VerifierExpirations(ctx)
	b.unEvenement(a.Joueur, protocole.EvtPartieSuspendue)
	b.unEvenement(bb.Joueur, protocole.EvtPartieSuspendue)
	// Une deuxième vérification (un autre pod) ne relaie rien.
	b.g.VerifierExpirations(ctx)
	if len(b.livreur.prendre(a.Joueur)) != 0 {
		t.Error("événement 7 relayé deux fois")
	}
}
