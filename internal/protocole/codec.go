package protocole

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"

	"tp2echecs/internal/chiffrement"
)

// Erreurs de décodage. Le récepteur rejette le message en silence et journalise la raison.
var (
	ErrTaille        = errors.New("taille invalide")
	ErrHachage       = errors.New("hachage SHA-256 invalide")
	ErrHMAC          = errors.New("HMAC invalide")
	ErrDechiffrement = errors.New("déchiffrement refusé")
	ErrTypeInconnu   = errors.New("type de message inconnu")
	ErrSens          = errors.New("type reçu dans le mauvais sens")
	ErrSansCles      = errors.New("message chiffré sans clés de session")
)

// Encoder sérialise un message en datagramme. Les Hello sont en clair (SHA-256) ;
// les autres sont chiffrés avec cles (nouveau nonce à chaque appel, même pour un renvoi).
func Encoder(m *Message, cles *chiffrement.Cles) ([]byte, error) {
	champs, err := EncoderChamps(m.Champs)
	if err != nil {
		return nil, err
	}

	var contenu []byte
	if EstEnClair(m.Type) {
		contenu = champs
	} else {
		if cles == nil {
			return nil, ErrSansCles
		}
		contenu, err = chiffrement.Chiffrer(cles.Enc, champs)
		if err != nil {
			return nil, err
		}
	}

	total := TailleEnTete + len(contenu) + TailleHachage
	if total > TailleMax {
		return nil, fmt.Errorf("%w : message de %d octets (maximum %d)", ErrTaille, total, TailleMax)
	}

	d := make([]byte, 0, total)
	d = append(d, m.Type)
	d = binary.BigEndian.AppendUint16(d, uint16(len(contenu)))
	d = append(d, contenu...)
	if EstEnClair(m.Type) {
		h := sha256.Sum256(d)
		d = append(d, h[:]...)
	} else {
		d = append(d, chiffrement.HMAC(cles.Mac[:], d)...)
	}
	return d, nil
}

// Decoder vérifie et décode un datagramme reçu. Dans l'ordre : taille, type connu et sens,
// puis SHA-256 (clair) ou HMAC en temps constant AVANT le déchiffrement (chiffré), puis
// les champs TLV et les champs obligatoires. cles peut être nil tant que la session n'a
// pas de clés : seuls les Hello sont alors acceptés.
func Decoder(d []byte, sens Sens, cles *chiffrement.Cles) (*Message, error) {
	if len(d) > TailleMax {
		return nil, fmt.Errorf("%w : %d octets (maximum %d)", ErrTaille, len(d), TailleMax)
	}
	if len(d) < TailleEnTete+TailleHachage {
		return nil, fmt.Errorf("%w : %d octets, trop court", ErrTaille, len(d))
	}
	t := d[0]
	n := int(binary.BigEndian.Uint16(d[1:3]))
	if TailleEnTete+n+TailleHachage != len(d) {
		return nil, fmt.Errorf("%w : longueur annoncée %d, datagramme de %d octets", ErrTaille, n, len(d))
	}

	s, connu := sensDuType[t]
	if !connu {
		return nil, fmt.Errorf("%w : %d", ErrTypeInconnu, t)
	}
	if s != sens {
		return nil, fmt.Errorf("%w : %s", ErrSens, NomType(t))
	}

	entete := d[:TailleEnTete+n] // type, longueur, contenu
	contenu := d[TailleEnTete : TailleEnTete+n]
	hachage := d[TailleEnTete+n:]

	var champsBruts []byte
	if EstEnClair(t) {
		h := sha256.Sum256(entete)
		if subtle.ConstantTimeCompare(h[:], hachage) != 1 {
			return nil, ErrHachage
		}
		champsBruts = contenu
	} else {
		if cles == nil {
			return nil, ErrSansCles
		}
		if !chiffrement.VerifierHMAC(cles.Mac[:], entete, hachage) {
			return nil, ErrHMAC
		}
		clair, err := chiffrement.Dechiffrer(cles.Enc, contenu)
		if err != nil {
			return nil, ErrDechiffrement
		}
		champsBruts = clair
	}

	champs, err := DecoderChamps(champsBruts)
	if err != nil {
		return nil, err
	}
	m := &Message{Type: t, Champs: champs}
	if err := Valider(m); err != nil {
		return nil, err
	}
	return m, nil
}
