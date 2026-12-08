package jeu

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"tp2echecs/internal/protocole"
	"tp2echecs/internal/serveur/bd"
)

// PartieEnCours donne la partie en cours du joueur et ses demi-coups joués (Pong).
func (g *Gestionnaire) PartieEnCours(ctx context.Context, joueur uuid.UUID) (uuid.UUID, uint32, bool) {
	p, err := g.Depot.PartieActiveDe(ctx, joueur, bd.EtatEnCours)
	if err != nil {
		if !errors.Is(err, bd.ErrIntrouvable) {
			slog.Warn("partie en cours", "erreur", err)
		}
		return uuid.Nil, 0, false
	}
	return p.UUID, p.DemiCoups, true
}

// StatutChange : passer à inactif sauvegarde la partie en cours (suspendue, comme l'action 6)
// et annule une invitation en attente.
func (g *Gestionnaire) StatutChange(ctx context.Context, joueur uuid.UUID, actif bool) (uuid.UUID, bool) {
	if actif {
		return uuid.Nil, false
	}
	return g.suspendreJoueur(ctx, joueur, "joueur devenu inactif")
}

// SessionFermee : la partie en cours est aussitôt suspendue, l'invitation en attente annulée.
func (g *Gestionnaire) SessionFermee(ctx context.Context, joueur uuid.UUID) {
	g.suspendreJoueur(ctx, joueur, "session fermée")
}

// suspendreJoueur suspend la partie en cours du joueur (l'adversaire reçoit l'événement 7) ou
// annule son invitation en attente (l'autre joueur reçoit l'événement 2). La mise à jour est
// conditionnelle : si un autre pod l'a déjà faite, rien n'est relayé une deuxième fois.
func (g *Gestionnaire) suspendreJoueur(ctx context.Context, joueur uuid.UUID, raison string) (uuid.UUID, bool) {
	p, err := g.Depot.PartieActiveDe(ctx, joueur)
	if err != nil {
		if !errors.Is(err, bd.ErrIntrouvable) {
			slog.Warn("suspension", "erreur", err)
		}
		return uuid.Nil, false
	}
	autre := p.Adversaire(joueur)

	if p.Etat == bd.EtatEnAttente {
		if err := g.Depot.AnnulerInvitation(ctx, p.UUID, false); err == nil {
			slog.Info("invitation annulée", "partie", p.UUID, "raison", raison)
			g.livrer(autre, evenement(protocole.EvtInvitationRefusee, p.UUID))
		}
		return uuid.Nil, false
	}

	if err := g.Depot.ChangerEtat(ctx, p.UUID, bd.EtatEnCours, bd.EtatSuspendue, 0); err != nil {
		return uuid.Nil, false
	}
	slog.Info("partie suspendue", "partie", p.UUID, "raison", raison)
	if p.Mode == protocole.ModeEnLigne {
		g.livrer(autre, evenement(protocole.EvtPartieSuspendue, p.UUID))
	}
	return p.UUID, true
}

// Surveiller vérifie périodiquement les expirations. Plusieurs pods font la même vérification ;
// seul celui dont la mise à jour conditionnelle modifie la ligne relaie l'événement.
func (g *Gestionnaire) Surveiller(ctx context.Context) {
	periode := g.IntervalleVerif
	if periode <= 0 {
		periode = time.Minute
	}
	t := time.NewTicker(periode)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			g.VerifierExpirations(ctx)
		}
	}
}

// VerifierExpirations suspend les parties sans coup depuis 10 minutes (événement 7 à tous les
// joueurs connectés de la partie) et retire les invitations de plus de 2 minutes (événement 2
// à l'inviteur et à l'invité).
func (g *Gestionnaire) VerifierExpirations(ctx context.Context) {
	parties, err := g.Depot.PartiesAExpirer(ctx)
	if err != nil {
		slog.Warn("expiration des parties", "erreur", err)
	}
	for _, p := range parties {
		if err := g.Depot.SuspendreSiExpiree(ctx, p.UUID); err != nil {
			continue // un autre pod l'a fait (ou un coup vient d'être joué)
		}
		slog.Info("partie expirée : suspendue", "partie", p.UUID)
		evt := evenement(protocole.EvtPartieSuspendue, p.UUID)
		g.livrer(p.Joueur1, evt)
		g.livrer(p.Joueur2, evt)
	}

	invitations, err := g.Depot.InvitationsAExpirer(ctx)
	if err != nil {
		slog.Warn("expiration des invitations", "erreur", err)
	}
	for _, p := range invitations {
		if err := g.Depot.AnnulerInvitation(ctx, p.UUID, true); err != nil {
			continue
		}
		slog.Info("invitation expirée", "partie", p.UUID)
		evt := evenement(protocole.EvtInvitationRefusee, p.UUID)
		g.livrer(p.Joueur1, evt)
		g.livrer(p.Joueur2, evt)
	}
}
