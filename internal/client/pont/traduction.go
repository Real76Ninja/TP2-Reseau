package pont

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"tp2echecs/internal/client/api"
	"tp2echecs/internal/protocole"
)

// traiter exécute une demande de l'interface.
func (p *Pont) traiter(d Demande) {
	ctx, annuler := context.WithTimeout(p.ctx, delaiRequete)
	defer annuler()

	switch d.Type {
	case "inscription":
		p.inscription(ctx, d)
	case "connexion":
		p.connexion(ctx, d)
	case "joueurs":
		p.joueurs(ctx, d)
	case "parties":
		p.parties(ctx, d)
	case "inviter":
		p.inviter(d)
	case "repondre":
		p.repondre(d)
	case "solitaire":
		p.lancerSolitaire(d)
	case "reprendre":
		p.reprendre(d)
	case "jouer":
		p.jouer(d)
	case "coups_possibles":
		p.coupsPossibles(d)
	case "nulle":
		p.nulle(d)
	case "abandonner":
		p.actionSimple(d, protocole.ActionAbandonner)
	case "sauvegarder":
		p.actionSimple(d, protocole.ActionSauvegarder)
	case "etat":
		p.etat(d)
	case "statut":
		p.changerStatut(d)
	default:
		p.envoyer(resultat(d.Type, CodeDonneeInvalide, "type de demande inconnu"))
	}
}

// ---------------------------------------------------------------------------
// API HTTPS
// ---------------------------------------------------------------------------

func (p *Pont) inscription(ctx context.Context, d Demande) {
	id, nom, err := p.api.Inscription(ctx, d.MotDePasse)
	if err != nil {
		p.envoyer(resultat(d.Type, api.CodeDe(err), err.Error()))
		return
	}
	if err := p.cfg.EnregistrerUtilisateur(nom); err != nil {
		slog.Error("enregistrement du nom dans la configuration", "erreur", err)
	}
	slog.Info("inscription", "utilisateur", nom)
	m := resultat(d.Type, CodeSucces, nom)
	m["utilisateur"], m["uuid"] = nom, id
	p.envoyer(m)
}

func (p *Pont) connexion(ctx context.Context, d Demande) {
	nom := p.cfg.NomUtilisateur()
	if nom == "" {
		p.envoyer(resultat(d.Type, CodeDonneeInvalide, "aucun nom d'utilisateur dans la configuration : inscrivez-vous"))
		return
	}
	c, err := p.api.Login(ctx, nom, d.MotDePasse)
	if err != nil {
		p.envoyer(resultat(d.Type, api.CodeDe(err), err.Error()))
		return
	}
	ctxRenouv, arret := context.WithCancel(p.ctx)
	p.mu.Lock()
	p.acces, p.refresh = c.AccessToken, c.RefreshToken
	p.expiration = time.Now().Add(time.Duration(c.ExpireDans) * time.Second)
	p.enLigne = true
	if p.arretRenouv != nil {
		p.arretRenouv() // une seule boucle de renouvellement, celle de la dernière connexion
	}
	p.arretRenouv = arret
	p.mu.Unlock()
	go p.boucleRenouvellement(ctxRenouv)

	if code, err := p.ouvrirSession(ctx); err != nil {
		p.envoyer(resultat(d.Type, code, err.Error()))
		return
	}
	m := resultat(d.Type, CodeSucces, "")
	m["utilisateur"], m["uuid"] = nom, c.UUID
	p.envoyer(m)
}

// jeton retourne l'access token, renouvelé au besoin.
func (p *Pont) jeton(ctx context.Context) (string, int) {
	if err := p.jetonValide(ctx); err != nil {
		return "", api.CodeDe(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.acces == "" {
		return "", CodeIdentification
	}
	return p.acces, CodeSucces
}

func (p *Pont) joueurs(ctx context.Context, d Demande) {
	jeton, code := p.jeton(ctx)
	if code != CodeSucces {
		p.envoyer(resultat(d.Type, code, ""))
		return
	}
	liste, err := p.api.Joueurs(ctx, jeton)
	if err != nil {
		p.envoyer(resultat(d.Type, api.CodeDe(err), err.Error()))
		return
	}
	p.envoyer(Message{"type": "joueurs", "joueurs": liste})
}

func (p *Pont) parties(ctx context.Context, d Demande) {
	jeton, code := p.jeton(ctx)
	if code != CodeSucces {
		p.envoyer(resultat(d.Type, code, ""))
		return
	}
	liste, err := p.api.Parties(ctx, jeton)
	if err != nil {
		p.envoyer(resultat(d.Type, api.CodeDe(err), err.Error()))
		return
	}
	p.envoyer(Message{"type": "parties", "parties": liste})
}

// ---------------------------------------------------------------------------
// UDP : parties
// ---------------------------------------------------------------------------

func uuidDe(s string) (uuid.UUID, bool) {
	u, err := uuid.Parse(s)
	return u, err == nil
}

// debut affiche une partie qui commence (ou reprend) et la retient comme partie en cours.
func (p *Pont) debut(partie uuid.UUID, couleur byte, position string, solitaire bool, demiCoups int) {
	p.mu.Lock()
	p.partie, p.couleur, p.solitaire, p.demiCoups = partie, couleur, solitaire, demiCoups
	delete(p.invitees, partie)
	p.mu.Unlock()
	p.envoyer(Message{"type": "debut", "partie": partie.String(), "couleur": nomCouleur(couleur), "position": position})
}

func (p *Pont) inviter(d Demande) {
	adv, ok := uuidDe(d.Adversaire)
	if !ok {
		p.envoyer(resultat(d.Type, CodeDonneeInvalide, "adversaire : UUID invalide"))
		return
	}
	r, code := p.requete(protocole.Nouveau(protocole.TypeGameRequest).
		AjouterByte(protocole.ChampMode, protocole.ModeEnLigne).
		AjouterUUID(protocole.ChampAdversaire, adv))
	m := resultat(d.Type, code, "")
	if code == CodeSucces {
		partie, _ := r.UUID(protocole.ChampPartie)
		p.mu.Lock()
		p.invitees[partie] = true
		p.mu.Unlock()
		m["partie"] = partie.String()
	}
	p.envoyer(m)
}

func (p *Pont) repondre(d Demande) {
	partie, ok := uuidDe(d.Partie)
	if !ok || d.Accepte == nil {
		p.envoyer(resultat(d.Type, CodeDonneeInvalide, "partie et accepte sont obligatoires"))
		return
	}
	rep := byte(0)
	if *d.Accepte {
		rep = 1
	}
	r, code := p.requete(protocole.Nouveau(protocole.TypeGameRequest).
		AjouterUUID(protocole.ChampPartie, partie).
		AjouterByte(protocole.ChampReponse, rep))
	if code == CodeSucces && rep == 1 && r.A(protocole.ChampCouleur) {
		couleur, _ := r.Byte(protocole.ChampCouleur)
		position, _ := r.String(protocole.ChampPosition)
		p.debut(partie, couleur, position, false, -1) // une reprise peut avoir des coups : resynchroniser
		p.Recevoir(Demande{Type: "etat", Partie: partie.String()})
		return
	}
	p.envoyer(resultat(d.Type, code, ""))
}

func (p *Pont) lancerSolitaire(d Demande) {
	m := protocole.Nouveau(protocole.TypeGameRequest).AjouterByte(protocole.ChampMode, protocole.ModeSolitaire)
	if d.Niveau != "" {
		n, ok := niveaux[d.Niveau]
		if !ok {
			p.envoyer(resultat(d.Type, CodeDonneeInvalide, "niveau : debutant, faible, moyen ou expert"))
			return
		}
		m.AjouterByte(protocole.ChampNiveau, n)
	}
	r, code := p.requete(m)
	if code != CodeSucces {
		p.envoyer(resultat(d.Type, code, ""))
		return
	}
	partie, _ := r.UUID(protocole.ChampPartie)
	couleur, _ := r.Byte(protocole.ChampCouleur)
	position, _ := r.String(protocole.ChampPosition)
	demi := 0
	if r.A(protocole.ChampCoup) {
		demi = 1
	}
	p.debut(partie, couleur, position, true, demi)
	if premier, err := r.String(protocole.ChampCoup); err == nil { // Stockfish a les blancs
		p.envoyer(Message{"type": "coup", "partie": partie.String(), "joueur": "stockfish",
			"coup": premier, "etat": "en_cours", "position": position})
	}
}

func (p *Pont) reprendre(d Demande) {
	partie, ok := uuidDe(d.Partie)
	if !ok {
		p.envoyer(resultat(d.Type, CodeDonneeInvalide, "partie : UUID invalide"))
		return
	}
	r, code := p.requete(protocole.Nouveau(protocole.TypeGameRequest).AjouterUUID(protocole.ChampPartie, partie))
	if code != CodeSucces {
		p.envoyer(resultat(d.Type, code, ""))
		return
	}
	if r.A(protocole.ChampCouleur) { // solitaire : la partie reprend aussitôt
		couleur, _ := r.Byte(protocole.ChampCouleur)
		position, _ := r.String(protocole.ChampPosition)
		p.debut(partie, couleur, position, true, -1)
		p.Recevoir(Demande{Type: "etat", Partie: partie.String()})
		return
	}
	// En ligne : l'adversaire reçoit une nouvelle invitation ; la partie commencera à son acceptation.
	p.mu.Lock()
	p.invitees[partie] = true
	p.mu.Unlock()
	m := resultat(d.Type, CodeSucces, "invitation envoyée à l'adversaire")
	m["partie"] = partie.String()
	p.envoyer(m)
}

func action(partie uuid.UUID, a byte) *protocole.Message {
	return protocole.Nouveau(protocole.TypeActionRequest).
		AjouterUUID(protocole.ChampPartie, partie).
		AjouterByte(protocole.ChampAction, a)
}

func (p *Pont) jouer(d Demande) {
	partie, ok := uuidDe(d.Partie)
	if !ok || d.Coup == "" {
		p.envoyer(resultat(d.Type, CodeDonneeInvalide, "partie et coup sont obligatoires"))
		return
	}
	r, code := p.requete(action(partie, protocole.ActionJouer).AjouterString(protocole.ChampCoup, d.Coup))
	if code != CodeSucces {
		p.envoyer(resultat(d.Type, code, "")) // l'interface remet la pièce à sa case de départ
		return
	}
	etat, _ := r.Byte(protocole.ChampEtat)
	position, _ := r.String(protocole.ChampPosition)
	n, _ := r.Int(protocole.ChampDemiCoups)
	p.mu.Lock()
	p.demiCoups = int(n)
	p.mu.Unlock()

	reponse, avecStockfish := "", false
	if s, err := r.String(protocole.ChampCoup); err == nil {
		reponse, avecStockfish = s, true
	}
	etatMoi := etat
	if avecStockfish && !estFin(etat) {
		etatMoi = protocole.EtatEnCours
	}
	p.envoyer(Message{"type": "coup", "partie": partie.String(), "joueur": "moi",
		"coup": d.Coup, "etat": nomEtat(etatMoi), "position": position})
	if avecStockfish {
		p.envoyer(Message{"type": "coup", "partie": partie.String(), "joueur": "stockfish",
			"coup": reponse, "etat": nomEtat(etat), "position": position})
	}
	if estFin(etat) {
		p.fin(partie, etat)
	}
}

func (p *Pont) fin(partie uuid.UUID, etat byte) {
	p.mu.Lock()
	if p.partie == partie {
		p.demiCoups = -1
		p.partie = uuid.Nil
	}
	p.mu.Unlock()
	p.envoyer(Message{"type": "fin", "partie": partie.String(), "etat": nomEtat(etat)})
}

func (p *Pont) suspendue(partie uuid.UUID) {
	p.mu.Lock()
	if p.partie == partie {
		p.demiCoups = -1
		p.partie = uuid.Nil
	}
	p.mu.Unlock()
	p.envoyer(Message{"type": "suspendue", "partie": partie.String()})
}

func (p *Pont) coupsPossibles(d Demande) {
	partie, ok := uuidDe(d.Partie)
	if !ok || d.Case == "" {
		p.envoyer(resultat(d.Type, CodeDonneeInvalide, "partie et case sont obligatoires"))
		return
	}
	r, code := p.requete(action(partie, protocole.ActionCoupsPossibles).AjouterString(protocole.ChampCase, d.Case))
	if code != CodeSucces {
		p.envoyer(resultat(d.Type, code, ""))
		return
	}
	coups := r.Strings(protocole.ChampCoup)
	if coups == nil {
		coups = []string{}
	}
	p.envoyer(Message{"type": "coups_possibles", "partie": partie.String(), "coups": coups})
}

func (p *Pont) nulle(d Demande) {
	partie, ok := uuidDe(d.Partie)
	actions := map[string]byte{"proposer": protocole.ActionProposerNulle,
		"accepter": protocole.ActionAccepterNulle, "refuser": protocole.ActionRefuserNulle}
	a, okChoix := actions[d.Choix]
	if !ok || !okChoix {
		p.envoyer(resultat(d.Type, CodeDonneeInvalide, "partie et choix (proposer, accepter, refuser) sont obligatoires"))
		return
	}
	r, code := p.requete(action(partie, a))
	if code == CodeSucces && a == protocole.ActionAccepterNulle {
		etat, _ := r.Byte(protocole.ChampEtat)
		p.fin(partie, etat)
		return
	}
	p.envoyer(resultat(d.Type, code, ""))
}

func (p *Pont) actionSimple(d Demande, a byte) {
	partie, ok := uuidDe(d.Partie)
	if !ok {
		p.envoyer(resultat(d.Type, CodeDonneeInvalide, "partie : UUID invalide"))
		return
	}
	r, code := p.requete(action(partie, a))
	if code != CodeSucces {
		p.envoyer(resultat(d.Type, code, ""))
		return
	}
	if a == protocole.ActionAbandonner {
		etat, _ := r.Byte(protocole.ChampEtat)
		p.fin(partie, etat)
		return
	}
	p.suspendue(partie) // sauvegarder
}

// etat (action 7) : réaffiche la partie (debut), puis fin ou suspendue s'il y a lieu.
func (p *Pont) etat(d Demande) {
	partie, ok := uuidDe(d.Partie)
	if !ok {
		p.envoyer(resultat(d.Type, CodeDonneeInvalide, "partie : UUID invalide"))
		return
	}
	r, code := p.requete(action(partie, protocole.ActionEtat))
	if code != CodeSucces {
		p.envoyer(resultat(d.Type, code, ""))
		return
	}
	etat, _ := r.Byte(protocole.ChampEtat)
	position, _ := r.String(protocole.ChampPosition)
	couleur, _ := r.Byte(protocole.ChampCouleur)
	n, _ := r.Int(protocole.ChampDemiCoups)
	dernier, _ := r.String(protocole.ChampCoup)

	p.mu.Lock()
	solitaire := p.solitaire && p.partie == partie
	p.mu.Unlock()
	m := Message{"type": "debut", "partie": partie.String(), "couleur": nomCouleur(couleur),
		"position": position, "etat": nomEtat(etat), "demi_coups": n, "dernier_coup": dernier}

	switch {
	case etat == protocole.EtatSuspendue:
		p.envoyer(m)
		p.suspendue(partie)
	case estFin(etat):
		p.envoyer(m)
		p.fin(partie, etat)
	default:
		p.mu.Lock()
		p.partie, p.couleur, p.demiCoups, p.solitaire = partie, couleur, int(n), solitaire
		p.mu.Unlock()
		p.envoyer(m)
	}
}

func (p *Pont) changerStatut(d Demande) {
	if d.Actif == nil {
		p.envoyer(resultat(d.Type, CodeDonneeInvalide, "actif est obligatoire"))
		return
	}
	statut := protocole.StatutInactif
	if *d.Actif {
		statut = protocole.StatutActif
	}
	p.mu.Lock()
	p.statut = statut // aussi utilisé au prochain LoginRequest
	p.mu.Unlock()
	r, code := p.requete(protocole.Nouveau(protocole.TypeStatutRequest).AjouterByte(protocole.ChampStatut, statut))
	if code == CodeSucces && r.A(protocole.ChampPartie) {
		partie, _ := r.UUID(protocole.ChampPartie)
		p.suspendue(partie) // passer à inactif sauvegarde la partie en cours
	}
	p.envoyer(resultat(d.Type, code, ""))
}

// ---------------------------------------------------------------------------
// Événements du serveur
// ---------------------------------------------------------------------------

func (p *Pont) evenement(m *protocole.Message) {
	typ, _ := m.Byte(protocole.ChampTypeEvenement)
	partie, _ := m.UUID(protocole.ChampPartie)
	id := partie.String()

	switch typ {
	case protocole.EvtInvitation:
		adv, _ := m.UUID(protocole.ChampAdversaire)
		nom, _ := m.String(protocole.ChampUtilisateur)
		p.envoyer(Message{"type": "invitation", "partie": id,
			"adversaire": map[string]string{"uuid": adv.String(), "utilisateur": nom}})

	case protocole.EvtPartieCommencee:
		couleur, _ := m.Byte(protocole.ChampCouleur)
		position, _ := m.String(protocole.ChampPosition)
		p.debut(partie, couleur, position, false, -1)
		p.Recevoir(Demande{Type: "etat", Partie: id}) // une reprise peut avoir des coups

	case protocole.EvtInvitationRefusee:
		p.mu.Lock()
		delete(p.invitees, partie)
		p.mu.Unlock()
		p.envoyer(Message{"type": "invitation_refusee", "partie": id})

	case protocole.EvtCoupAdversaire:
		coup, _ := m.String(protocole.ChampCoup)
		etat, _ := m.Byte(protocole.ChampEtat)
		position, _ := m.String(protocole.ChampPosition)
		n, _ := m.Int(protocole.ChampDemiCoups)
		p.mu.Lock()
		if p.partie == partie {
			p.demiCoups = int(n)
		}
		p.mu.Unlock()
		p.envoyer(Message{"type": "coup", "partie": id, "joueur": "adversaire",
			"coup": coup, "etat": nomEtat(etat), "position": position})
		if estFin(etat) {
			p.fin(partie, etat)
		}

	case protocole.EvtNulleProposee:
		p.envoyer(Message{"type": "nulle_proposee", "partie": id})

	case protocole.EvtNulleRefusee:
		p.envoyer(Message{"type": "nulle_refusee", "partie": id})

	case protocole.EvtFinDePartie:
		etat, _ := m.Byte(protocole.ChampEtat)
		p.fin(partie, etat)

	case protocole.EvtPartieSuspendue:
		p.suspendue(partie)
	}
}
