package protocole

import (
	"errors"
	"fmt"
)

// ErrChampObligatoire signale un champ obligatoire absent : le message est rejeté.
var ErrChampObligatoire = errors.New("champ obligatoire absent")

// ErrValeur signale une valeur hors de l'ensemble permis (par exemple statut = 7).
var ErrValeur = errors.New("valeur hors limites")

// Valeur maximale des champs Byte énumérés.
var maxByte = map[byte]byte{
	ChampStatut:        StatutActif,
	ChampNiveau:        NiveauExpert,
	ChampMode:          ModeEnLigne,
	ChampAction:        ActionEtat,
	ChampCouleur:       CouleurNoirs,
	ChampEtat:          EtatSuspendue,
	ChampReponse:       1,
	ChampTypeEvenement: EvtPartieSuspendue,
}

// Champs toujours présents (« O » dans l'énoncé) pour chaque type.
var obligatoires = map[byte][]byte{
	TypeHelloRequest:   {ChampClePublique},
	TypeHelloResponse:  {ChampCode, ChampClePublique, ChampSignature},
	TypeLoginRequest:   {ChampJeton, ChampStatut},
	TypeLoginResponse:  {ChampCode},
	TypePing:           {},
	TypePong:           {},
	TypeGameRequest:    {},
	TypeGameResponse:   {ChampCode},
	TypeActionRequest:  {ChampPartie, ChampAction},
	TypeActionResponse: {ChampCode},
	TypeStatutRequest:  {ChampStatut},
	TypeStatutResponse: {ChampCode},
	TypeEvenement:      {ChampTypeEvenement, ChampPartie},
}

// Champs propres à chaque événement (en plus de 25 et 2).
var champsEvenement = map[byte][]byte{
	EvtInvitation:      {ChampAdversaire, ChampUtilisateur},
	EvtPartieCommencee: {ChampCouleur, ChampPosition},
	EvtCoupAdversaire:  {ChampCoup, ChampEtat, ChampPosition, ChampDemiCoups},
	EvtFinDePartie:     {ChampEtat},
}

// Valider contrôle les valeurs des champs Byte énumérés, les champs obligatoires de chaque
// type et les champs conditionnels qui se déduisent du message lui-même (forme du
// GameRequest, action, type d'événement, succès). Les champs qui dépendent de la requête
// d'origine (par exemple ceux de l'ActionResponse) sont vérifiés par l'appelant.
func Valider(m *Message) error {
	for e, max := range maxByte {
		for _, v := range m.Champs[e] {
			if v[0] > max {
				return fmt.Errorf("%w : champ %d = %d", ErrValeur, e, v[0])
			}
		}
	}

	exiger := func(etiquettes ...byte) error {
		for _, e := range etiquettes {
			if !m.A(e) {
				return fmt.Errorf("%w : %s sans le champ %d", ErrChampObligatoire, NomType(m.Type), e)
			}
		}
		return nil
	}

	if !EstEnClair(m.Type) {
		if err := exiger(ChampSequence); err != nil {
			return err
		}
	}
	if err := exiger(obligatoires[m.Type]...); err != nil {
		return err
	}

	succes := func() bool {
		c, err := m.Byte(ChampCode)
		return err == nil && c == CodeSucces
	}

	switch m.Type {
	case TypeLoginResponse:
		if succes() {
			return exiger(ChampUtilisateur)
		}

	case TypePong:
		// 2 et 24 vont ensemble (présents si une partie est en cours).
		if m.A(ChampPartie) != m.A(ChampDemiCoups) {
			return fmt.Errorf("%w : Pong avec un seul des champs 2 et 24", ErrChampObligatoire)
		}

	case TypeGameRequest:
		switch {
		case m.A(ChampMode): // nouvelle partie
			if mode, _ := m.Byte(ChampMode); mode == ModeEnLigne {
				return exiger(ChampAdversaire)
			}
		case m.A(ChampPartie): // réponse à une invitation (23) ou reprise (2 seul)
		default:
			return fmt.Errorf("%w : GameRequest sans mode (15) ni partie (2)", ErrChampObligatoire)
		}

	case TypeGameResponse:
		if succes() {
			if err := exiger(ChampPartie); err != nil {
				return err
			}
		}
		// 18 et 20 vont ensemble (présents si la partie commence).
		if m.A(ChampCouleur) != m.A(ChampPosition) {
			return fmt.Errorf("%w : GameResponse avec un seul des champs 18 et 20", ErrChampObligatoire)
		}

	case TypeActionRequest:
		switch a, _ := m.Byte(ChampAction); a {
		case ActionJouer:
			return exiger(ChampCoup)
		case ActionCoupsPossibles:
			return exiger(ChampCase)
		}

	case TypeEvenement:
		evt, _ := m.Byte(ChampTypeEvenement)
		return exiger(champsEvenement[evt]...)
	}
	return nil
}
