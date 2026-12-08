// Package jeu gère les parties : création (solitaire ou invitation), réponse aux invitations,
// reprise, actions (coups, coups possibles, nulle, abandon, sauvegarde, état), suspension et
// expiration. L'état est dans la base (partagée par les pods) ; les règles viennent de
// Stockfish et du paquet regles ; les événements sont confiés au Livreur (session locale ou
// relais vers le pod du destinataire).
package jeu

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"math/big"
	"strings"
	"time"

	"github.com/google/uuid"

	"tp2echecs/internal/protocole"
	"tp2echecs/internal/serveur/bd"
	"tp2echecs/internal/serveur/regles"
	"tp2echecs/internal/serveur/udp"
)

// Depot : les parties et les joueurs en base (implémenté par *bd.BD).
type Depot interface {
	JoueurParUUID(ctx context.Context, id uuid.UUID) (bd.Joueur, error)
	EstDisponible(ctx context.Context, joueur uuid.UUID, session time.Duration) (bool, error)
	CreerPartie(ctx context.Context, p *bd.Partie) error
	ChargerPartie(ctx context.Context, id uuid.UUID) (bd.Partie, error)
	PartieActiveDe(ctx context.Context, joueur uuid.UUID, etats ...string) (bd.Partie, error)
	EnregistrerCoups(ctx context.Context, p *bd.Partie, demiCoupsAvant uint32, expiration time.Duration) error
	ChangerEtat(ctx context.Context, id uuid.UUID, de, vers string, resultat byte) error
	Reprendre(ctx context.Context, id uuid.UUID, vers string, invite uuid.UUID, expiration time.Duration) error
	ProposerNulle(ctx context.Context, id, joueur uuid.UUID) error
	RetirerNulle(ctx context.Context, id, proposeur uuid.UUID) error
	AccepterNulle(ctx context.Context, id, proposeur uuid.UUID, nulle byte) error
	PartiesAExpirer(ctx context.Context) ([]bd.Partie, error)
	SuspendreSiExpiree(ctx context.Context, id uuid.UUID) error
	InvitationsAExpirer(ctx context.Context) ([]bd.Partie, error)
	AnnulerInvitation(ctx context.Context, id uuid.UUID, expiree bool) error
	DemarrerEnLigne(ctx context.Context, id uuid.UUID, couleur1 byte, expiration time.Duration) error
}

// Moteur : Stockfish (implémenté par *stockfish.Moteur).
type Moteur interface {
	CoupsLegaux(ctx context.Context, fen string) ([]string, error)
	Jouer(ctx context.Context, fen, coup string) (nouvelle string, echec bool, err error)
	MeilleurCoup(ctx context.Context, fen string, niveau byte) (string, error)
}

// Livreur livre un Evenement à un joueur, où que soit sa session.
type Livreur interface {
	Livrer(joueur uuid.UUID, m *protocole.Message)
}

// Options du gestionnaire.
type Options struct {
	Depot            Depot
	Moteur           Moteur
	Livreur          Livreur
	ExpirationPartie time.Duration // 10 min après le dernier coup
	ExpirationInvit  time.Duration // 2 min
	DureeSession     time.Duration // 30 s (joueurs disponibles)
	IntervalleVerif  time.Duration // vérification des expirations
}

// Gestionnaire implémente udp.Jeu.
type Gestionnaire struct {
	Options
}

var _ udp.Jeu = (*Gestionnaire)(nil)

// Nouveau crée le gestionnaire.
func Nouveau(o Options) *Gestionnaire { return &Gestionnaire{Options: o} }

// ---------------------------------------------------------------------------
// Réponses
// ---------------------------------------------------------------------------

func reponse(t, code byte) *protocole.Message {
	return protocole.Nouveau(t).AjouterByte(protocole.ChampCode, code)
}

func evenement(t byte, partie uuid.UUID) *protocole.Message {
	return protocole.Nouveau(protocole.TypeEvenement).
		AjouterByte(protocole.ChampTypeEvenement, t).
		AjouterUUID(protocole.ChampPartie, partie)
}

func (g *Gestionnaire) livrer(joueur uuid.UUID, m *protocole.Message) {
	if joueur != uuid.Nil && g.Livreur != nil {
		g.Livreur.Livrer(joueur, m)
	}
}

func tirerCouleur() byte {
	n, err := rand.Int(rand.Reader, big.NewInt(2))
	if err != nil {
		return protocole.CouleurBlancs
	}
	return byte(n.Int64())
}

// Traiter répond à un GameRequest ou à un ActionRequest.
func (g *Gestionnaire) Traiter(ctx context.Context, j udp.Infos, m *protocole.Message) *protocole.Message {
	switch m.Type {
	case protocole.TypeGameRequest:
		switch {
		case m.A(protocole.ChampMode):
			return g.nouvellePartie(ctx, j, m)
		case m.A(protocole.ChampReponse):
			return g.repondreInvitation(ctx, j, m)
		default:
			return g.reprendre(ctx, j, m)
		}
	case protocole.TypeActionRequest:
		return g.action(ctx, j, m)
	}
	return nil
}

// aDejaUnePartie : une partie en cours ou une invitation en attente compte.
func (g *Gestionnaire) aDejaUnePartie(ctx context.Context, joueur uuid.UUID, sauf uuid.UUID) (bool, error) {
	p, err := g.Depot.PartieActiveDe(ctx, joueur)
	if errors.Is(err, bd.ErrIntrouvable) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return p.UUID != sauf, nil
}

func (g *Gestionnaire) erreurInterne(t byte, contexte string, err error) *protocole.Message {
	slog.Error("jeu", "contexte", contexte, "erreur", err)
	return reponse(t, protocole.CodePartieIndisponible)
}

// ---------------------------------------------------------------------------
// GameRequest
// ---------------------------------------------------------------------------

func (g *Gestionnaire) nouvellePartie(ctx context.Context, j udp.Infos, m *protocole.Message) *protocole.Message {
	const t = protocole.TypeGameResponse
	occupe, err := g.aDejaUnePartie(ctx, j.Joueur, uuid.Nil)
	if err != nil {
		return g.erreurInterne(t, "partie active", err)
	}
	if occupe {
		return reponse(t, protocole.CodePartieDejaEnCours)
	}

	mode, _ := m.Byte(protocole.ChampMode)
	if mode == protocole.ModeEnLigne {
		return g.inviter(ctx, j, m)
	}

	// Solitaire contre Stockfish.
	niveau := protocole.NiveauMoyen
	if m.A(protocole.ChampNiveau) {
		niveau, _ = m.Byte(protocole.ChampNiveau)
	}
	couleur := tirerCouleur()
	p := &bd.Partie{
		UUID:       uuid.New(),
		Mode:       protocole.ModeSolitaire,
		Joueur1:    j.Joueur,
		Couleur1:   int(couleur),
		Niveau:     niveau,
		FEN:        regles.FENDepart,
		Positions:  []string{regles.CleRepetition(regles.FENDepart)},
		Etat:       bd.EtatEnCours,
		Expiration: time.Now().Add(g.ExpirationPartie),
	}
	premier := ""
	if couleur == protocole.CouleurNoirs { // Stockfish a les blancs : il joue le premier coup
		premier, err = g.Moteur.MeilleurCoup(ctx, p.FEN, niveau)
		if err != nil {
			return g.erreurInterne(t, "premier coup de Stockfish", err)
		}
		if _, err := g.appliquer(ctx, p, premier); err != nil {
			return g.erreurInterne(t, "premier coup de Stockfish", err)
		}
	}
	if err := g.Depot.CreerPartie(ctx, p); err != nil {
		return g.erreurInterne(t, "création de la partie", err)
	}
	slog.Info("partie en solitaire", "partie", p.UUID, "joueur", j.Joueur, "niveau", niveau, "couleur", couleur)

	r := reponse(t, protocole.CodeSucces).
		AjouterUUID(protocole.ChampPartie, p.UUID).
		AjouterByte(protocole.ChampCouleur, couleur).
		AjouterString(protocole.ChampPosition, p.FEN)
	if premier != "" {
		r.AjouterString(protocole.ChampCoup, premier)
	}
	return r
}

// inviter crée une partie « en attente » et envoie l'invitation (événement 0) à l'adversaire.
func (g *Gestionnaire) inviter(ctx context.Context, j udp.Infos, m *protocole.Message) *protocole.Message {
	const t = protocole.TypeGameResponse
	adv, _ := m.UUID(protocole.ChampAdversaire)
	if adv == j.Joueur {
		return reponse(t, protocole.CodeAdversaireIndispo)
	}
	if _, err := g.Depot.JoueurParUUID(ctx, adv); errors.Is(err, bd.ErrIntrouvable) {
		return reponse(t, protocole.CodeJoueurInconnu)
	} else if err != nil {
		return g.erreurInterne(t, "adversaire", err)
	}
	dispo, err := g.Depot.EstDisponible(ctx, adv, g.DureeSession)
	if err != nil {
		return g.erreurInterne(t, "disponibilité", err)
	}
	if !dispo {
		return reponse(t, protocole.CodeAdversaireIndispo)
	}

	p := &bd.Partie{
		UUID:       uuid.New(),
		Mode:       protocole.ModeEnLigne,
		Joueur1:    j.Joueur,
		Joueur2:    adv,
		Couleur1:   -1,
		Niveau:     protocole.NiveauMoyen,
		FEN:        regles.FENDepart,
		Positions:  []string{regles.CleRepetition(regles.FENDepart)},
		Etat:       bd.EtatEnAttente,
		Invite:     adv,
		Expiration: time.Now().Add(g.ExpirationInvit),
	}
	if err := g.Depot.CreerPartie(ctx, p); err != nil {
		return g.erreurInterne(t, "création de l'invitation", err)
	}
	slog.Info("invitation", "partie", p.UUID, "de", j.Joueur, "a", adv)
	g.livrer(adv, evenement(protocole.EvtInvitation, p.UUID).
		AjouterUUID(protocole.ChampAdversaire, j.Joueur).
		AjouterString(protocole.ChampUtilisateur, j.Utilisateur))
	return reponse(t, protocole.CodeSucces).AjouterUUID(protocole.ChampPartie, p.UUID)
}

// repondreInvitation : l'invité accepte (couleurs tirées au hasard, ou gardées pour une
// reprise) ou refuse (l'inviteur reçoit l'événement 2).
func (g *Gestionnaire) repondreInvitation(ctx context.Context, j udp.Infos, m *protocole.Message) *protocole.Message {
	const t = protocole.TypeGameResponse
	id, _ := m.UUID(protocole.ChampPartie)
	accepte, _ := m.Byte(protocole.ChampReponse)

	p, err := g.Depot.ChargerPartie(ctx, id)
	if errors.Is(err, bd.ErrIntrouvable) || (err == nil && (p.Etat != bd.EtatEnAttente || p.Invite != j.Joueur)) {
		return reponse(t, protocole.CodePartieIndisponible)
	}
	if err != nil {
		return g.erreurInterne(t, "invitation", err)
	}
	inviteur := p.Adversaire(j.Joueur)

	if accepte == 0 {
		if err := g.Depot.AnnulerInvitation(ctx, id, false); err != nil {
			return reponse(t, protocole.CodePartieIndisponible)
		}
		g.livrer(inviteur, evenement(protocole.EvtInvitationRefusee, id))
		return reponse(t, protocole.CodeSucces).AjouterUUID(protocole.ChampPartie, id)
	}

	if occupe, err := g.aDejaUnePartie(ctx, j.Joueur, id); err != nil {
		return g.erreurInterne(t, "partie active", err)
	} else if occupe {
		return reponse(t, protocole.CodePartieDejaEnCours)
	}
	couleur1 := byte(p.Couleur1)
	if p.Couleur1 < 0 {
		couleur1 = tirerCouleur()
	}
	if err := g.Depot.DemarrerEnLigne(ctx, id, couleur1, g.ExpirationPartie); err != nil {
		return reponse(t, protocole.CodePartieIndisponible) // annulée ou expirée entre-temps
	}
	p.Couleur1 = int(couleur1)
	slog.Info("partie en ligne commencée", "partie", id)

	g.livrer(inviteur, evenement(protocole.EvtPartieCommencee, id).
		AjouterByte(protocole.ChampCouleur, p.CouleurDe(inviteur)).
		AjouterString(protocole.ChampPosition, p.FEN))
	return reponse(t, protocole.CodeSucces).
		AjouterUUID(protocole.ChampPartie, id).
		AjouterByte(protocole.ChampCouleur, p.CouleurDe(j.Joueur)).
		AjouterString(protocole.ChampPosition, p.FEN)
}

// reprendre une partie suspendue : en solitaire, aussitôt ; en ligne, aux mêmes conditions
// qu'une nouvelle partie (adversaire connecté et actif), par une nouvelle invitation.
func (g *Gestionnaire) reprendre(ctx context.Context, j udp.Infos, m *protocole.Message) *protocole.Message {
	const t = protocole.TypeGameResponse
	id, _ := m.UUID(protocole.ChampPartie)
	p, err := g.Depot.ChargerPartie(ctx, id)
	if errors.Is(err, bd.ErrIntrouvable) || (err == nil && (!p.Participe(j.Joueur) || p.Etat != bd.EtatSuspendue)) {
		return reponse(t, protocole.CodePartieIndisponible)
	}
	if err != nil {
		return g.erreurInterne(t, "reprise", err)
	}
	if occupe, err := g.aDejaUnePartie(ctx, j.Joueur, uuid.Nil); err != nil {
		return g.erreurInterne(t, "partie active", err)
	} else if occupe {
		return reponse(t, protocole.CodePartieDejaEnCours)
	}

	if p.Mode == protocole.ModeSolitaire {
		if err := g.Depot.Reprendre(ctx, id, bd.EtatEnCours, uuid.Nil, g.ExpirationPartie); err != nil {
			return reponse(t, protocole.CodePartieIndisponible)
		}
		slog.Info("partie en solitaire reprise", "partie", id)
		return reponse(t, protocole.CodeSucces).
			AjouterUUID(protocole.ChampPartie, id).
			AjouterByte(protocole.ChampCouleur, p.CouleurDe(j.Joueur)).
			AjouterString(protocole.ChampPosition, p.FEN)
	}

	adv := p.Adversaire(j.Joueur)
	dispo, err := g.Depot.EstDisponible(ctx, adv, g.DureeSession)
	if err != nil {
		return g.erreurInterne(t, "disponibilité", err)
	}
	if !dispo {
		return reponse(t, protocole.CodeAdversaireIndispo)
	}
	if err := g.Depot.Reprendre(ctx, id, bd.EtatEnAttente, adv, g.ExpirationInvit); err != nil {
		return reponse(t, protocole.CodePartieIndisponible)
	}
	slog.Info("reprise en ligne : invitation", "partie", id, "a", adv)
	g.livrer(adv, evenement(protocole.EvtInvitation, id).
		AjouterUUID(protocole.ChampAdversaire, j.Joueur).
		AjouterString(protocole.ChampUtilisateur, j.Utilisateur))
	return reponse(t, protocole.CodeSucces).AjouterUUID(protocole.ChampPartie, id)
}

// ---------------------------------------------------------------------------
// ActionRequest
// ---------------------------------------------------------------------------

func (g *Gestionnaire) action(ctx context.Context, j udp.Infos, m *protocole.Message) *protocole.Message {
	const t = protocole.TypeActionResponse
	id, _ := m.UUID(protocole.ChampPartie)
	a, _ := m.Byte(protocole.ChampAction)

	p, err := g.Depot.ChargerPartie(ctx, id)
	if errors.Is(err, bd.ErrIntrouvable) || (err == nil && !p.Participe(j.Joueur)) {
		return reponse(t, protocole.CodePartieIndisponible)
	}
	if err != nil {
		return g.erreurInterne(t, "chargement de la partie", err)
	}
	if a == protocole.ActionEtat {
		return g.etat(ctx, &p, j.Joueur)
	}
	if p.Etat != bd.EtatEnCours {
		return reponse(t, protocole.CodePartieIndisponible)
	}
	adv := p.Adversaire(j.Joueur)
	enLigne := p.Mode == protocole.ModeEnLigne

	switch a {
	case protocole.ActionJouer:
		coup, _ := m.String(protocole.ChampCoup)
		return g.jouer(ctx, &p, j.Joueur, coup)

	case protocole.ActionCoupsPossibles:
		c, _ := m.String(protocole.ChampCase)
		if !regles.CaseValide(c) {
			return reponse(t, protocole.CodeCoupInvalide)
		}
		if regles.Trait(p.FEN) != p.CouleurDe(j.Joueur) {
			return reponse(t, protocole.CodePasVotreTour)
		}
		legaux, err := g.Moteur.CoupsLegaux(ctx, p.FEN)
		if err != nil {
			return g.erreurInterne(t, "coups légaux", err)
		}
		r := reponse(t, protocole.CodeSucces)
		for _, coup := range legaux {
			if strings.HasPrefix(coup, c) { // les deux premiers caractères : la case de départ
				r.AjouterString(protocole.ChampCoup, coup)
			}
		}
		return r

	case protocole.ActionProposerNulle:
		if !enLigne { // Stockfish refuse toujours la nulle
			g.livrer(j.Joueur, evenement(protocole.EvtNulleRefusee, id))
			return reponse(t, protocole.CodeSucces)
		}
		if err := g.Depot.ProposerNulle(ctx, id, j.Joueur); err != nil {
			return reponse(t, protocole.CodePartieIndisponible)
		}
		g.livrer(adv, evenement(protocole.EvtNulleProposee, id))
		return reponse(t, protocole.CodeSucces)

	case protocole.ActionAccepterNulle:
		if !enLigne || p.NullePar != adv {
			return reponse(t, protocole.CodePartieIndisponible) // aucune nulle proposée par l'adversaire
		}
		if err := g.Depot.AccepterNulle(ctx, id, adv, protocole.EtatNulle); err != nil {
			return reponse(t, protocole.CodePartieIndisponible)
		}
		g.livrer(adv, evenement(protocole.EvtFinDePartie, id).AjouterByte(protocole.ChampEtat, protocole.EtatNulle))
		return reponse(t, protocole.CodeSucces).AjouterByte(protocole.ChampEtat, protocole.EtatNulle)

	case protocole.ActionRefuserNulle:
		if !enLigne || p.NullePar != adv {
			return reponse(t, protocole.CodePartieIndisponible)
		}
		if err := g.Depot.RetirerNulle(ctx, id, adv); err != nil {
			return reponse(t, protocole.CodePartieIndisponible)
		}
		g.livrer(adv, evenement(protocole.EvtNulleRefusee, id))
		return reponse(t, protocole.CodeSucces)

	case protocole.ActionAbandonner:
		if err := g.Depot.ChangerEtat(ctx, id, bd.EtatEnCours, bd.EtatTerminee, protocole.EtatAbandon); err != nil {
			return reponse(t, protocole.CodePartieIndisponible)
		}
		slog.Info("abandon", "partie", id, "joueur", j.Joueur)
		if enLigne {
			g.livrer(adv, evenement(protocole.EvtFinDePartie, id).AjouterByte(protocole.ChampEtat, protocole.EtatAbandon))
		}
		return reponse(t, protocole.CodeSucces).AjouterByte(protocole.ChampEtat, protocole.EtatAbandon)

	case protocole.ActionSauvegarder:
		if err := g.Depot.ChangerEtat(ctx, id, bd.EtatEnCours, bd.EtatSuspendue, 0); err != nil {
			return reponse(t, protocole.CodePartieIndisponible)
		}
		slog.Info("partie sauvegardée", "partie", id, "joueur", j.Joueur)
		if enLigne {
			g.livrer(adv, evenement(protocole.EvtPartieSuspendue, id))
		}
		return reponse(t, protocole.CodeSucces)
	}
	return reponse(t, protocole.CodePartieIndisponible)
}

// jouer valide et applique le coup du joueur ; en solitaire, Stockfish répond aussitôt.
func (g *Gestionnaire) jouer(ctx context.Context, p *bd.Partie, joueur uuid.UUID, coup string) *protocole.Message {
	const t = protocole.TypeActionResponse
	if regles.Trait(p.FEN) != p.CouleurDe(joueur) {
		return reponse(t, protocole.CodePasVotreTour)
	}
	if !regles.CoupValide(coup) {
		return reponse(t, protocole.CodeCoupInvalide)
	}
	legaux, err := g.Moteur.CoupsLegaux(ctx, p.FEN)
	if err != nil {
		return g.erreurInterne(t, "coups légaux", err)
	}
	if !contient(legaux, coup) { // valide seulement s'il fait partie des coups légaux
		return reponse(t, protocole.CodeCoupInvalide)
	}

	avant := p.DemiCoups
	etat, err := g.appliquer(ctx, p, coup)
	if err != nil {
		return g.erreurInterne(t, "application du coup", err)
	}

	reponseStockfish := ""
	if p.Mode == protocole.ModeSolitaire && !regles.EstTerminee(etat) {
		reponseStockfish, err = g.Moteur.MeilleurCoup(ctx, p.FEN, p.Niveau)
		if err != nil {
			return g.erreurInterne(t, "coup de Stockfish", err)
		}
		if etat, err = g.appliquer(ctx, p, reponseStockfish); err != nil {
			return g.erreurInterne(t, "coup de Stockfish", err)
		}
	}

	if err := g.Depot.EnregistrerCoups(ctx, p, avant, g.ExpirationPartie); err != nil {
		if errors.Is(err, bd.ErrConflit) {
			return reponse(t, protocole.CodePartieIndisponible) // suspendue ou jouée entre-temps
		}
		return g.erreurInterne(t, "enregistrement du coup", err)
	}
	if regles.EstTerminee(etat) {
		slog.Info("fin de partie", "partie", p.UUID, "etat", etat)
	}

	if p.Mode == protocole.ModeEnLigne {
		g.livrer(p.Adversaire(joueur), evenement(protocole.EvtCoupAdversaire, p.UUID).
			AjouterString(protocole.ChampCoup, coup).
			AjouterByte(protocole.ChampEtat, etat).
			AjouterString(protocole.ChampPosition, p.FEN).
			AjouterInt(protocole.ChampDemiCoups, p.DemiCoups))
	}
	r := reponse(t, protocole.CodeSucces).
		AjouterByte(protocole.ChampEtat, etat).
		AjouterString(protocole.ChampPosition, p.FEN).
		AjouterInt(protocole.ChampDemiCoups, p.DemiCoups)
	if reponseStockfish != "" {
		r.AjouterString(protocole.ChampCoup, reponseStockfish)
	}
	return r
}

// appliquer joue un coup légal sur la partie (en mémoire) et retourne le nouvel état.
func (g *Gestionnaire) appliquer(ctx context.Context, p *bd.Partie, coup string) (byte, error) {
	nouvelle, echec, err := g.Moteur.Jouer(ctx, p.FEN, coup)
	if err != nil {
		return 0, err
	}
	legaux, err := g.Moteur.CoupsLegaux(ctx, nouvelle)
	if err != nil {
		return 0, err
	}
	p.FEN = nouvelle
	p.Coups = append(p.Coups, coup)
	p.Positions = append(p.Positions, regles.CleRepetition(nouvelle))
	p.DemiCoups++
	etat := regles.Evaluer(nouvelle, len(legaux), echec, p.Positions)
	if regles.EstTerminee(etat) {
		p.Etat = bd.EtatTerminee
		p.Resultat = etat
	}
	return etat, nil
}

// etat (action 7) : permet au client de se resynchroniser, quelle que soit l'étape de la partie.
func (g *Gestionnaire) etat(ctx context.Context, p *bd.Partie, joueur uuid.UUID) *protocole.Message {
	const t = protocole.TypeActionResponse
	var etat byte
	switch p.Etat {
	case bd.EtatEnAttente:
		return reponse(t, protocole.CodePartieIndisponible)
	case bd.EtatSuspendue:
		etat = protocole.EtatSuspendue
	case bd.EtatTerminee:
		etat = p.Resultat
	default:
		_, echec, err := g.Moteur.Jouer(ctx, p.FEN, "")
		if err != nil {
			return g.erreurInterne(t, "analyse de la position", err)
		}
		etat = protocole.EtatEnCours
		if echec {
			etat = protocole.EtatEchec
		}
	}
	r := reponse(t, protocole.CodeSucces).
		AjouterByte(protocole.ChampEtat, etat).
		AjouterString(protocole.ChampPosition, p.FEN).
		AjouterInt(protocole.ChampDemiCoups, p.DemiCoups).
		AjouterByte(protocole.ChampCouleur, p.CouleurDe(joueur))
	if d := p.DernierCoup(); d != "" {
		r.AjouterString(protocole.ChampCoup, d)
	}
	return r
}

func contient(liste []string, v string) bool {
	for _, x := range liste {
		if x == v {
			return true
		}
	}
	return false
}
