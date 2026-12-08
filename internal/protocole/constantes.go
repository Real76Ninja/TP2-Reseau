// Package protocole définit le format des messages UDP, partagé par le client et le serveur :
// TLV externe [type 1][longueur 2][contenu][hachage 32], champs TLV internes,
// mode en clair (SHA-256) pour les Hello et mode chiffré (AES-256-GCM + HMAC-SHA256)
// pour tous les autres messages.
package protocole

// Types de messages (premier octet du datagramme).
const (
	TypeHelloRequest   byte = 0
	TypeHelloResponse  byte = 100
	TypeLoginRequest   byte = 60
	TypeLoginResponse  byte = 160
	TypePing           byte = 50
	TypePong           byte = 150
	TypeGameRequest    byte = 30
	TypeGameResponse   byte = 130
	TypeActionRequest  byte = 40
	TypeActionResponse byte = 140
	TypeStatutRequest  byte = 80
	TypeStatutResponse byte = 180
	TypeEvenement      byte = 70
)

// Étiquettes des champs internes (1, 4, 5 et 11 à 13 ne sont pas utilisées).
const (
	ChampPartie        byte = 2  // UUID, 16 octets
	ChampSignature     byte = 3  // ECDSA, ASN.1
	ChampStatut        byte = 6  // Byte : 0 inactif, 1 actif
	ChampNiveau        byte = 7  // Byte : niveau de Stockfish
	ChampCode          byte = 8  // Byte : code de résultat
	ChampSequence      byte = 9  // Int
	ChampUtilisateur   byte = 10 // String
	ChampClePublique   byte = 14 // X25519, 32 octets
	ChampMode          byte = 15 // Byte : 0 solitaire, 1 en ligne
	ChampAction        byte = 16 // Byte
	ChampCoup          byte = 17 // String, UCI
	ChampCouleur       byte = 18 // Byte : 0 blancs, 1 noirs
	ChampEtat          byte = 19 // Byte : état de la partie
	ChampPosition      byte = 20 // String, FEN
	ChampAdversaire    byte = 21 // UUID, 16 octets
	ChampJeton         byte = 22 // String, JWT
	ChampReponse       byte = 23 // Byte : 0 refus, 1 acceptée
	ChampDemiCoups     byte = 24 // Int
	ChampTypeEvenement byte = 25 // Byte
	ChampCase          byte = 26 // String, notation algébrique
)

// Codes de résultat (étiquette 8). Les codes 1 et 2 ne sont pas utilisés.
const (
	CodeSucces               byte = 0
	CodeJoueurInconnu        byte = 3
	CodeAdversaireIndispo    byte = 4
	CodeCoupInvalide         byte = 5
	CodePartieIndisponible   byte = 6 // inexistante, terminée ou suspendue
	CodePasVotreTour         byte = 7
	CodePartieDejaEnCours    byte = 8
	CodeIdentificationRefuse byte = 9
)

// Actions (étiquette 16).
const (
	ActionJouer          byte = 0
	ActionCoupsPossibles byte = 1
	ActionProposerNulle  byte = 2
	ActionAccepterNulle  byte = 3
	ActionRefuserNulle   byte = 4
	ActionAbandonner     byte = 5
	ActionSauvegarder    byte = 6
	ActionEtat           byte = 7
)

// Types d'événements (étiquette 25).
const (
	EvtInvitation        byte = 0
	EvtPartieCommencee   byte = 1
	EvtInvitationRefusee byte = 2 // refusée ou expirée
	EvtCoupAdversaire    byte = 3
	EvtNulleProposee     byte = 4
	EvtNulleRefusee      byte = 5
	EvtFinDePartie       byte = 6
	EvtPartieSuspendue   byte = 7
)

// États de la partie (étiquette 19).
const (
	EtatEnCours   byte = 0
	EtatEchec     byte = 1
	EtatPat       byte = 2
	EtatMat       byte = 3
	EtatNulle     byte = 4
	EtatAbandon   byte = 5
	EtatSuspendue byte = 6
)

// Autres valeurs de champs.
const (
	ModeSolitaire byte = 0
	ModeEnLigne   byte = 1

	CouleurBlancs byte = 0
	CouleurNoirs  byte = 1

	StatutInactif byte = 0
	StatutActif   byte = 1

	NiveauDebutant byte = 0
	NiveauFaible   byte = 1
	NiveauMoyen    byte = 2
	NiveauExpert   byte = 3
)

// Tailles du format.
const (
	TailleMax         = 1400 // taille maximale d'un datagramme
	TailleEnTete      = 3    // type (1) + longueur (2)
	TailleHachage     = 32   // SHA-256 ou HMAC-SHA256
	TailleUUID        = 16
	TailleClePublique = 32
)

// Sens indique de quel côté un message est reçu.
type Sens int

const (
	// RecuParServeur : messages client → serveur.
	RecuParServeur Sens = iota
	// RecuParClient : messages serveur → client.
	RecuParClient
)

// sensDuType donne le sens de chaque type connu.
var sensDuType = map[byte]Sens{
	TypeHelloRequest:   RecuParServeur,
	TypeLoginRequest:   RecuParServeur,
	TypePing:           RecuParServeur,
	TypeGameRequest:    RecuParServeur,
	TypeActionRequest:  RecuParServeur,
	TypeStatutRequest:  RecuParServeur,
	TypeHelloResponse:  RecuParClient,
	TypeLoginResponse:  RecuParClient,
	TypePong:           RecuParClient,
	TypeGameResponse:   RecuParClient,
	TypeActionResponse: RecuParClient,
	TypeStatutResponse: RecuParClient,
	TypeEvenement:      RecuParClient,
}

// EstEnClair indique si le type circule en clair (Hello seulement).
func EstEnClair(t byte) bool {
	return t == TypeHelloRequest || t == TypeHelloResponse
}

// NomType donne un nom lisible pour les journaux.
func NomType(t byte) string {
	switch t {
	case TypeHelloRequest:
		return "HelloRequest"
	case TypeHelloResponse:
		return "HelloResponse"
	case TypeLoginRequest:
		return "LoginRequest"
	case TypeLoginResponse:
		return "LoginResponse"
	case TypePing:
		return "Ping"
	case TypePong:
		return "Pong"
	case TypeGameRequest:
		return "GameRequest"
	case TypeGameResponse:
		return "GameResponse"
	case TypeActionRequest:
		return "ActionRequest"
	case TypeActionResponse:
		return "ActionResponse"
	case TypeStatutRequest:
		return "StatutRequest"
	case TypeStatutResponse:
		return "StatutResponse"
	case TypeEvenement:
		return "Evenement"
	}
	return "inconnu"
}
