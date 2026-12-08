package protocole

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Message est un message décodé et déjà validé (hachage, déchiffrement, sens, champs obligatoires).
// La vérification de la séquence revient à la session, qui connaît le dernier numéro reçu.
type Message struct {
	Type   byte
	Champs map[byte][][]byte // un champ peut être répété
}

// Nouveau crée un message vide du type donné.
func Nouveau(t byte) *Message {
	return &Message{Type: t, Champs: map[byte][][]byte{}}
}

// ---------------------------------------------------------------------------
// Ajout de champs (retourne le message pour enchaîner les appels)
// ---------------------------------------------------------------------------

// Ajouter ajoute une valeur brute ; appelé plusieurs fois, il répète le champ.
func (m *Message) Ajouter(etiquette byte, valeur []byte) *Message {
	if m.Champs == nil {
		m.Champs = map[byte][][]byte{}
	}
	m.Champs[etiquette] = append(m.Champs[etiquette], valeur)
	return m
}

// AjouterByte ajoute un champ Byte.
func (m *Message) AjouterByte(etiquette, v byte) *Message {
	return m.Ajouter(etiquette, []byte{v})
}

// AjouterInt ajoute un champ Int (4 octets non signé gros-boutiste).
func (m *Message) AjouterInt(etiquette byte, v uint32) *Message {
	return m.Ajouter(etiquette, binary.BigEndian.AppendUint32(nil, v))
}

// AjouterString ajoute un champ String (UTF-8).
func (m *Message) AjouterString(etiquette byte, v string) *Message {
	return m.Ajouter(etiquette, []byte(v))
}

// AjouterUUID ajoute un UUID (16 octets bruts).
func (m *Message) AjouterUUID(etiquette byte, v uuid.UUID) *Message {
	return m.Ajouter(etiquette, v[:])
}

// FixerSequence remplace le numéro de séquence (utile lors d'un renvoi).
func (m *Message) FixerSequence(seq uint32) *Message {
	if m.Champs == nil {
		m.Champs = map[byte][][]byte{}
	}
	m.Champs[ChampSequence] = [][]byte{binary.BigEndian.AppendUint32(nil, seq)}
	return m
}

// ---------------------------------------------------------------------------
// Lecture de champs
// ---------------------------------------------------------------------------

// ErrChampAbsent est retournée quand un champ demandé n'est pas dans le message.
var ErrChampAbsent = errors.New("champ absent")

// A indique si le champ est présent.
func (m *Message) A(etiquette byte) bool {
	return len(m.Champs[etiquette]) > 0
}

// Brut retourne la première valeur du champ.
func (m *Message) Brut(etiquette byte) ([]byte, error) {
	v := m.Champs[etiquette]
	if len(v) == 0 {
		return nil, fmt.Errorf("%w : %d", ErrChampAbsent, etiquette)
	}
	return v[0], nil
}

// Tous retourne toutes les valeurs d'un champ répété.
func (m *Message) Tous(etiquette byte) [][]byte {
	return m.Champs[etiquette]
}

// Byte lit un champ Byte.
func (m *Message) Byte(etiquette byte) (byte, error) {
	v, err := m.Brut(etiquette)
	if err != nil {
		return 0, err
	}
	return v[0], nil // la taille est validée au décodage
}

// Int lit un champ Int.
func (m *Message) Int(etiquette byte) (uint32, error) {
	v, err := m.Brut(etiquette)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(v), nil
}

// String lit un champ String.
func (m *Message) String(etiquette byte) (string, error) {
	v, err := m.Brut(etiquette)
	if err != nil {
		return "", err
	}
	return string(v), nil
}

// Strings lit toutes les valeurs d'un champ String répété.
func (m *Message) Strings(etiquette byte) []string {
	var r []string
	for _, v := range m.Champs[etiquette] {
		r = append(r, string(v))
	}
	return r
}

// UUID lit un champ UUID.
func (m *Message) UUID(etiquette byte) (uuid.UUID, error) {
	v, err := m.Brut(etiquette)
	if err != nil {
		return uuid.Nil, err
	}
	return uuid.UUID(v), nil
}

// Sequence lit le numéro de séquence.
func (m *Message) Sequence() (uint32, error) {
	return m.Int(ChampSequence)
}

// ---------------------------------------------------------------------------
// Suite de champs TLV : [étiquette 1][longueur 2][valeur]
// ---------------------------------------------------------------------------

// EncoderChamps sérialise les champs en TLV. L'ordre est libre selon le protocole ;
// on trie les étiquettes pour obtenir un encodage déterministe.
func EncoderChamps(champs map[byte][][]byte) ([]byte, error) {
	etiquettes := make([]int, 0, len(champs))
	for e := range champs {
		etiquettes = append(etiquettes, int(e))
	}
	sort.Ints(etiquettes)

	var b []byte
	for _, e := range etiquettes {
		for _, v := range champs[byte(e)] {
			if len(v) > 0xFFFF {
				return nil, fmt.Errorf("champ %d trop long (%d octets)", e, len(v))
			}
			b = append(b, byte(e))
			b = binary.BigEndian.AppendUint16(b, uint16(len(v)))
			b = append(b, v...)
		}
	}
	return b, nil
}

// DecoderChamps lit une suite de TLV. Un champ connu dont la valeur n'a pas la bonne
// taille (ou un String qui n'est pas de l'UTF-8) fait rejeter le message ; un champ
// inconnu est conservé mais ignoré par la suite.
func DecoderChamps(b []byte) (map[byte][][]byte, error) {
	champs := map[byte][][]byte{}
	for len(b) > 0 {
		if len(b) < 3 {
			return nil, errors.New("champ TLV tronqué (en-tête)")
		}
		e := b[0]
		n := int(binary.BigEndian.Uint16(b[1:3]))
		if len(b) < 3+n {
			return nil, fmt.Errorf("champ %d tronqué : %d octets annoncés, %d disponibles", e, n, len(b)-3)
		}
		v := b[3 : 3+n]
		if err := validerValeur(e, v); err != nil {
			return nil, err
		}
		champs[e] = append(champs[e], append([]byte{}, v...))
		b = b[3+n:]
	}
	return champs, nil
}

// Taille fixe de chaque champ connu (0 = taille variable).
var tailleFixe = map[byte]int{
	ChampPartie:        TailleUUID,
	ChampStatut:        1,
	ChampNiveau:        1,
	ChampCode:          1,
	ChampSequence:      4,
	ChampClePublique:   TailleClePublique,
	ChampMode:          1,
	ChampAction:        1,
	ChampCouleur:       1,
	ChampEtat:          1,
	ChampAdversaire:    TailleUUID,
	ChampReponse:       1,
	ChampDemiCoups:     4,
	ChampTypeEvenement: 1,
}

// Champs de type String : doivent être de l'UTF-8 valide et non vides.
var champString = map[byte]bool{
	ChampUtilisateur: true,
	ChampCoup:        true,
	ChampPosition:    true,
	ChampJeton:       true,
	ChampCase:        true,
}

func validerValeur(e byte, v []byte) error {
	if n, ok := tailleFixe[e]; ok && len(v) != n {
		return fmt.Errorf("champ %d : %d octets au lieu de %d", e, len(v), n)
	}
	if champString[e] && (len(v) == 0 || !utf8.Valid(v)) {
		return fmt.Errorf("champ %d : chaîne vide ou UTF-8 invalide", e)
	}
	if e == ChampSignature && len(v) == 0 {
		return errors.New("signature vide")
	}
	return nil
}
