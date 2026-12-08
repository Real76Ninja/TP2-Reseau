package protocole

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"tp2echecs/internal/chiffrement"
)

func clesAleatoires(t *testing.T) *chiffrement.Cles {
	t.Helper()
	var c chiffrement.Cles
	rand.Read(c.Enc[:])
	rand.Read(c.Mac[:])
	return &c
}

func cle0a1f() []byte {
	k := make([]byte, 32)
	for i := range k {
		k[i] = byte(i)
	}
	return k
}

// Jeu d'essai de l'énoncé : HelloRequest avec la clé publique 00 01 02 ... 1f.
func TestJeuDEssaiHelloRequest(t *testing.T) {
	attendu, _ := hex.DecodeString(strings.ReplaceAll(
		"000023"+
			"0e0020"+"000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"+
			"e073f87380055d364136ea4d0991d184901303b2bc0e819256734551269014dc", " ", ""))

	m := Nouveau(TypeHelloRequest).Ajouter(ChampClePublique, cle0a1f())
	d, err := Encoder(m, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(d) != 70 {
		t.Fatalf("message de %d octets, 70 attendus", len(d))
	}
	if !bytes.Equal(d, attendu) {
		t.Fatalf("octets produits :\n%x\nattendus :\n%x", d, attendu)
	}

	recu, err := Decoder(attendu, RecuParServeur, nil)
	if err != nil {
		t.Fatal(err)
	}
	cle, _ := recu.Brut(ChampClePublique)
	if recu.Type != TypeHelloRequest || !bytes.Equal(cle, cle0a1f()) {
		t.Fatal("le décodeur ne retrouve pas la clé publique")
	}
}

func TestHelloCorrompuRejete(t *testing.T) {
	d, _ := Encoder(Nouveau(TypeHelloRequest).Ajouter(ChampClePublique, cle0a1f()), nil)
	d[10] ^= 1
	if _, err := Decoder(d, RecuParServeur, nil); !errors.Is(err, ErrHachage) {
		t.Fatalf("erreur %v, ErrHachage attendue", err)
	}
}

func TestAllerRetourChiffre(t *testing.T) {
	cles := clesAleatoires(t)
	partie := uuid.New()
	m := Nouveau(TypeActionRequest).
		FixerSequence(42).
		AjouterUUID(ChampPartie, partie).
		AjouterByte(ChampAction, ActionJouer).
		AjouterString(ChampCoup, "e7e8q")

	d, err := Encoder(m, cles)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(d, []byte("e7e8q")) {
		t.Fatal("le coup circule en clair")
	}

	r, err := Decoder(d, RecuParServeur, cles)
	if err != nil {
		t.Fatal(err)
	}
	seq, _ := r.Sequence()
	p, _ := r.UUID(ChampPartie)
	coup, _ := r.String(ChampCoup)
	if seq != 42 || p != partie || coup != "e7e8q" {
		t.Fatalf("aller-retour raté : seq=%d partie=%v coup=%q", seq, p, coup)
	}
}

// Un renvoi (même requête, même numéro) est chiffré avec un nouveau nonce.
func TestRenvoiNouveauNonce(t *testing.T) {
	cles := clesAleatoires(t)
	m := Nouveau(TypePing).FixerSequence(3)
	a, _ := Encoder(m, cles)
	b, _ := Encoder(m, cles)
	if bytes.Equal(a, b) {
		t.Fatal("deux envois identiques : le nonce n'est pas renouvelé")
	}
}

func TestChampRepete(t *testing.T) {
	cles := clesAleatoires(t)
	m := Nouveau(TypeActionResponse).FixerSequence(1).AjouterByte(ChampCode, CodeSucces)
	coups := []string{"e2e3", "e2e4"}
	for _, c := range coups {
		m.AjouterString(ChampCoup, c)
	}
	d, _ := Encoder(m, cles)
	r, err := Decoder(d, RecuParClient, cles)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Strings(ChampCoup); len(got) != 2 || got[0] != "e2e3" || got[1] != "e2e4" {
		t.Fatalf("champ répété : %v", got)
	}
}

func TestChampInconnuIgnore(t *testing.T) {
	cles := clesAleatoires(t)
	m := Nouveau(TypePing).FixerSequence(1).Ajouter(99, []byte("futur"))
	d, _ := Encoder(m, cles)
	if _, err := Decoder(d, RecuParServeur, cles); err != nil {
		t.Fatalf("un champ inconnu doit être ignoré : %v", err)
	}
}

func TestHMACVerifieAvantDechiffrement(t *testing.T) {
	cles := clesAleatoires(t)
	d, _ := Encoder(Nouveau(TypePing).FixerSequence(1), cles)

	// Contenu chiffré altéré : rejeté par le HMAC, pas par GCM.
	altere := append([]byte{}, d...)
	altere[5] ^= 1
	if _, err := Decoder(altere, RecuParServeur, cles); !errors.Is(err, ErrHMAC) {
		t.Errorf("contenu altéré : %v, ErrHMAC attendue", err)
	}

	// En-tête altéré (type changé en un autre type client → serveur) : le HMAC le couvre.
	altere = append([]byte{}, d...)
	altere[0] = TypeStatutRequest
	if _, err := Decoder(altere, RecuParServeur, cles); !errors.Is(err, ErrHMAC) {
		t.Errorf("type altéré : %v, ErrHMAC attendue", err)
	}

	// Mauvaises clés.
	if _, err := Decoder(d, RecuParServeur, clesAleatoires(t)); !errors.Is(err, ErrHMAC) {
		t.Errorf("mauvaise clé : %v, ErrHMAC attendue", err)
	}

	// HMAC valide, mais contenu GCM invalide (clé enc différente) : rejeté au déchiffrement.
	autre := *cles
	rand.Read(autre.Enc[:])
	if _, err := Decoder(d, RecuParServeur, &autre); !errors.Is(err, ErrDechiffrement) {
		t.Errorf("clé enc différente : %v, ErrDechiffrement attendue", err)
	}
}

// Un message que le client a lui-même chiffré, renvoyé au client, est rejeté (sens).
func TestSensDeReception(t *testing.T) {
	cles := clesAleatoires(t)
	login := Nouveau(TypeLoginRequest).FixerSequence(1).
		AjouterString(ChampJeton, "jwt").AjouterByte(ChampStatut, StatutActif)
	d, _ := Encoder(login, cles)
	if _, err := Decoder(d, RecuParClient, cles); !errors.Is(err, ErrSens) {
		t.Errorf("LoginRequest reçu par le client : %v, ErrSens attendue", err)
	}
	pong, _ := Encoder(Nouveau(TypePong).FixerSequence(1), cles)
	if _, err := Decoder(pong, RecuParServeur, cles); !errors.Is(err, ErrSens) {
		t.Errorf("Pong reçu par le serveur : %v, ErrSens attendue", err)
	}
	hello, _ := Encoder(Nouveau(TypeHelloRequest).Ajouter(ChampClePublique, cle0a1f()), nil)
	if _, err := Decoder(hello, RecuParClient, nil); !errors.Is(err, ErrSens) {
		t.Errorf("HelloRequest reçu par le client : %v, ErrSens attendue", err)
	}
}

func TestTailles(t *testing.T) {
	cles := clesAleatoires(t)
	d, _ := Encoder(Nouveau(TypePing).FixerSequence(1), cles)

	cas := map[string][]byte{
		"tronqué":       d[:len(d)-1],
		"octet en trop": append(append([]byte{}, d...), 0),
		"trop court":    d[:10],
		"plus de 1400":  make([]byte, 1401),
	}
	for nom, dg := range cas {
		if _, err := Decoder(dg, RecuParServeur, cles); !errors.Is(err, ErrTaille) {
			t.Errorf("%s : %v, ErrTaille attendue", nom, err)
		}
	}

	// L'encodeur refuse un message de plus de 1400 octets.
	gros := Nouveau(TypeActionResponse).FixerSequence(1).AjouterByte(ChampCode, 0).
		AjouterString(ChampPosition, strings.Repeat("x", 1400))
	if _, err := Encoder(gros, cles); !errors.Is(err, ErrTaille) {
		t.Errorf("encodage trop gros : %v, ErrTaille attendue", err)
	}
}

func TestTypeInconnuEtSansCles(t *testing.T) {
	cles := clesAleatoires(t)
	m := Nouveau(TypePing).FixerSequence(1)
	m.Type = 77
	d, _ := Encoder(m, cles)
	if _, err := Decoder(d, RecuParServeur, cles); !errors.Is(err, ErrTypeInconnu) {
		t.Errorf("type 77 : %v, ErrTypeInconnu attendue", err)
	}

	ping, _ := Encoder(Nouveau(TypePing).FixerSequence(1), cles)
	if _, err := Decoder(ping, RecuParServeur, nil); !errors.Is(err, ErrSansCles) {
		t.Errorf("chiffré sans session : %v, ErrSansCles attendue", err)
	}
}

func TestChampsObligatoires(t *testing.T) {
	cles := clesAleatoires(t)
	p := uuid.New()

	invalides := map[string]*Message{
		"sans séquence":            Nouveau(TypePing),
		"LoginRequest sans jeton":  Nouveau(TypeLoginRequest).FixerSequence(1).AjouterByte(ChampStatut, 1),
		"Action 0 sans coup":       Nouveau(TypeActionRequest).FixerSequence(1).AjouterUUID(ChampPartie, p).AjouterByte(ChampAction, ActionJouer),
		"Action 1 sans case":       Nouveau(TypeActionRequest).FixerSequence(1).AjouterUUID(ChampPartie, p).AjouterByte(ChampAction, ActionCoupsPossibles),
		"GameRequest vide":         Nouveau(TypeGameRequest).FixerSequence(1),
		"en ligne sans adversaire": Nouveau(TypeGameRequest).FixerSequence(1).AjouterByte(ChampMode, ModeEnLigne),
		"statut hors limites":      Nouveau(TypeStatutRequest).FixerSequence(1).AjouterByte(ChampStatut, 2),
		"UUID de 15 octets":        Nouveau(TypeActionRequest).FixerSequence(1).Ajouter(ChampPartie, make([]byte, 15)).AjouterByte(ChampAction, ActionEtat),
	}
	for nom, m := range invalides {
		d, err := Encoder(m, cles)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Decoder(d, RecuParServeur, cles); err == nil {
			t.Errorf("%s : accepté", nom)
		}
	}

	invalidesClient := map[string]*Message{
		"LoginResponse succès sans nom": Nouveau(TypeLoginResponse).FixerSequence(1).AjouterByte(ChampCode, 0),
		"invitation sans adversaire":    Nouveau(TypeEvenement).FixerSequence(1).AjouterByte(ChampTypeEvenement, EvtInvitation).AjouterUUID(ChampPartie, p).AjouterString(ChampUtilisateur, "x"),
		"Pong avec 2 sans 24":           Nouveau(TypePong).FixerSequence(1).AjouterUUID(ChampPartie, p),
	}
	for nom, m := range invalidesClient {
		d, _ := Encoder(m, cles)
		if _, err := Decoder(d, RecuParClient, cles); err == nil {
			t.Errorf("%s : accepté", nom)
		}
	}

	valides := []*Message{
		Nouveau(TypeGameRequest).FixerSequence(1).AjouterByte(ChampMode, ModeSolitaire),
		Nouveau(TypeGameRequest).FixerSequence(1).AjouterUUID(ChampPartie, p).AjouterByte(ChampReponse, 1),
		Nouveau(TypeGameRequest).FixerSequence(1).AjouterUUID(ChampPartie, p),
		Nouveau(TypeActionRequest).FixerSequence(1).AjouterUUID(ChampPartie, p).AjouterByte(ChampAction, ActionAbandonner),
	}
	for i, m := range valides {
		d, _ := Encoder(m, cles)
		if _, err := Decoder(d, RecuParServeur, cles); err != nil {
			t.Errorf("message valide %d refusé : %v", i, err)
		}
	}
}

func TestDecoderChampsTronque(t *testing.T) {
	if _, err := DecoderChamps([]byte{ChampCoup, 0x00, 0x05, 'e', '2'}); err == nil {
		t.Error("champ tronqué accepté")
	}
	if _, err := DecoderChamps([]byte{ChampCoup, 0x00}); err == nil {
		t.Error("en-tête de champ tronqué accepté")
	}
}
