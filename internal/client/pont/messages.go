package pont

import "tp2echecs/internal/protocole"

// Demande est un message de l'interface vers le client. Tous les champs sont facultatifs ;
// chaque type n'utilise que les siens.
type Demande struct {
	Type       string `json:"type"`
	Valeur     string `json:"valeur"`       // jeton
	MotDePasse string `json:"mot_de_passe"` // inscription, connexion
	Adversaire string `json:"adversaire"`   // inviter (UUID)
	Partie     string `json:"partie"`
	Accepte    *bool  `json:"accepte"` // repondre
	Niveau     string `json:"niveau"`  // solitaire
	Coup       string `json:"coup"`    // jouer
	Case       string `json:"case"`    // coups_possibles
	Choix      string `json:"choix"`   // nulle : proposer, accepter, refuser
	Actif      *bool  `json:"actif"`   // statut
}

// Message est un message du client vers l'interface.
type Message map[string]any

// Codes de l'interface (table des refus) : 0 et 3 à 9 recopient l'étiquette 8 de l'UDP.
const (
	CodeSucces         = 0
	CodeDonneeInvalide = 12
	CodeInjoignable    = 13
	CodeIdentification = 9
	CodePartieIndispo  = 6
)

var messagesCodes = map[int]string{
	0:  "succès",
	3:  "joueur inconnu",
	4:  "adversaire indisponible",
	5:  "coup invalide",
	6:  "partie inexistante, terminée ou suspendue",
	7:  "ce n'est pas votre tour",
	8:  "vous avez déjà une partie en cours",
	9:  "identification refusée",
	10: "identifiants invalides",
	11: "trop d'essais",
	12: "donnée invalide",
	13: "serveur injoignable ou session perdue",
}

// MessageCode retourne le texte d'un code (l'interface se fie au code, jamais au texte).
func MessageCode(code int) string {
	if m, ok := messagesCodes[code]; ok {
		return m
	}
	return "erreur"
}

func resultat(demande string, code int, message string) Message {
	if message == "" {
		message = MessageCode(code)
	}
	return Message{"type": "resultat", "demande": demande, "succes": code == 0, "code": code, "message": message}
}

func nomCouleur(c byte) string {
	if c == protocole.CouleurNoirs {
		return "noirs"
	}
	return "blancs"
}

var nomsEtats = []string{"en_cours", "echec", "pat", "mat", "nulle", "abandon", "suspendue"}

func nomEtat(e byte) string {
	if int(e) < len(nomsEtats) {
		return nomsEtats[e]
	}
	return "en_cours"
}

func estFin(e byte) bool {
	switch e {
	case protocole.EtatPat, protocole.EtatMat, protocole.EtatNulle, protocole.EtatAbandon:
		return true
	}
	return false
}

var niveaux = map[string]byte{"debutant": 0, "faible": 1, "moyen": 2, "expert": 3}
