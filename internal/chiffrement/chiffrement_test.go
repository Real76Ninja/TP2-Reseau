package chiffrement

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"os"
	"testing"
)

func nouvelleCleServeur(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	cle, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return cle
}

// Le client et le serveur, chacun avec sa paire éphémère, obtiennent les mêmes clés.
func TestEchangeX25519DonneLesMemesCles(t *testing.T) {
	client, _ := GenererCleEphemere()
	serveur, _ := GenererCleEphemere()

	clesClient, err := DeriverCles(client, serveur.PublicKey().Bytes())
	if err != nil {
		t.Fatal(err)
	}
	clesServeur, err := DeriverCles(serveur, client.PublicKey().Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if clesClient != clesServeur {
		t.Fatal("les deux côtés n'ont pas dérivé les mêmes clés")
	}
	if clesClient.Enc == clesClient.Mac {
		t.Fatal("les clés enc et mac doivent être distinctes")
	}
}

func TestDerivationImposee(t *testing.T) {
	secret := bytes.Repeat([]byte{0xAB}, 32)
	c := ClesDepuisSecret(secret)
	if c.Enc != sha256.Sum256(append(append([]byte{}, secret...), "enc"...)) {
		t.Error("clé enc ≠ SHA-256(secret || \"enc\")")
	}
	if c.Mac != sha256.Sum256(append(append([]byte{}, secret...), "mac"...)) {
		t.Error("clé mac ≠ SHA-256(secret || \"mac\")")
	}
}

func TestDeriverClesRefuseCleInvalide(t *testing.T) {
	client, _ := GenererCleEphemere()
	if _, err := DeriverCles(client, []byte{1, 2, 3}); err == nil {
		t.Fatal("une clé publique de 3 octets devrait être refusée")
	}
}

func TestSignaturePoigneeDeMain(t *testing.T) {
	cle := nouvelleCleServeur(t)
	pubC := bytes.Repeat([]byte{1}, 32)
	pubS := bytes.Repeat([]byte{2}, 32)

	sig, err := SignerPoigneeDeMain(cle, pubC, pubS)
	if err != nil {
		t.Fatal(err)
	}
	if !VerifierPoigneeDeMain(&cle.PublicKey, pubC, pubS, sig) {
		t.Fatal("signature valide refusée")
	}

	// Clé du serveur échangée par un attaquant (homme du milieu) : refusée.
	autre := bytes.Repeat([]byte{3}, 32)
	if VerifierPoigneeDeMain(&cle.PublicKey, pubC, autre, sig) {
		t.Error("signature acceptée pour une autre clé publique du serveur")
	}
	// Ordre client || serveur imposé.
	if VerifierPoigneeDeMain(&cle.PublicKey, pubS, pubC, sig) {
		t.Error("signature acceptée avec les clés inversées")
	}
	// Signée par une autre clé permanente : refusée.
	intrus := nouvelleCleServeur(t)
	sigIntrus, _ := SignerPoigneeDeMain(intrus, pubC, pubS)
	if VerifierPoigneeDeMain(&cle.PublicKey, pubC, pubS, sigIntrus) {
		t.Error("signature d'une autre clé acceptée")
	}
	// Signature corrompue : refusée.
	sig[len(sig)-1] ^= 0xFF
	if VerifierPoigneeDeMain(&cle.PublicKey, pubC, pubS, sig) {
		t.Error("signature corrompue acceptée")
	}
}

func TestChargementPEM(t *testing.T) {
	cle := nouvelleCleServeur(t)
	pkcs8, _ := x509.MarshalPKCS8PrivateKey(cle)
	pkix, _ := x509.MarshalPKIXPublicKey(&cle.PublicKey)
	privPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})
	pubPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pkix})

	priv, err := ChargerClePrivee(privPEM)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := ChargerClePublique(pubPEM)
	if err != nil {
		t.Fatal(err)
	}
	sig, _ := SignerPoigneeDeMain(priv, []byte("a"), []byte("b"))
	if !VerifierPoigneeDeMain(pub, []byte("a"), []byte("b"), sig) {
		t.Fatal("les clés chargées ne correspondent pas")
	}

	if _, err := ChargerClePrivee([]byte("pas du PEM")); err == nil {
		t.Error("PEM invalide accepté (privée)")
	}
	if _, err := ChargerClePublique(privPEM); err == nil {
		t.Error("une clé privée a été acceptée comme clé publique")
	}
}

func TestChiffrementGCM(t *testing.T) {
	var cle [TailleCle]byte
	rand.Read(cle[:])
	clair := []byte("champs TLV")

	a, err := Chiffrer(cle, clair)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Chiffrer(cle, clair)
	if bytes.Equal(a[:TailleNonce], b[:TailleNonce]) {
		t.Error("le nonce doit être tiré au hasard à chaque message")
	}
	if len(a) != TailleNonce+len(clair)+16 {
		t.Errorf("taille inattendue : %d", len(a))
	}

	retour, err := Dechiffrer(cle, a)
	if err != nil || !bytes.Equal(retour, clair) {
		t.Fatalf("aller-retour raté : %v", err)
	}

	a[len(a)-1] ^= 1
	if _, err := Dechiffrer(cle, a); err == nil {
		t.Error("texte chiffré altéré accepté")
	}
	var autre [TailleCle]byte
	if _, err := Dechiffrer(autre, b); err == nil {
		t.Error("déchiffré avec la mauvaise clé")
	}
	if _, err := Dechiffrer(cle, []byte{1, 2}); err == nil {
		t.Error("contenu trop court accepté")
	}
}

func TestHMAC(t *testing.T) {
	cle := []byte("cle-mac")
	donnees := []byte("en-tête et contenu")
	h := HMAC(cle, donnees)
	if len(h) != TailleHachage {
		t.Fatalf("HMAC de %d octets", len(h))
	}
	if !VerifierHMAC(cle, donnees, h) {
		t.Error("HMAC valide refusé")
	}
	if VerifierHMAC([]byte("autre"), donnees, h) {
		t.Error("HMAC accepté avec une autre clé")
	}
	if VerifierHMAC(cle, []byte("modifié"), h) {
		t.Error("HMAC accepté pour d'autres données")
	}
}

// Les clés produites par openssl (scripts/generer-cles.ps1) se chargent et forment une paire.
// Ignoré si dev/ n'existe pas (les clés ne sont pas commitées).
func TestClesOpenSSL(t *testing.T) {
	privPEM, err1 := os.ReadFile("../../dev/serveur.key")
	pubPEM, err2 := os.ReadFile("../../dev/serveur.pub")
	if err1 != nil || err2 != nil {
		t.Skip("clés de développement absentes (lancer scripts/generer-cles.ps1)")
	}
	priv, err := ChargerClePrivee(privPEM)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := ChargerClePublique(pubPEM)
	if err != nil {
		t.Fatal(err)
	}
	sig, _ := SignerPoigneeDeMain(priv, []byte("c"), []byte("s"))
	if !VerifierPoigneeDeMain(pub, []byte("c"), []byte("s"), sig) {
		t.Fatal("serveur.key et serveur.pub ne forment pas une paire")
	}
}
