// Package chiffrement regroupe la cryptographie de la session UDP : échange X25519,
// signature ECDSA P-256 de la poignée de main, dérivation des clés « enc » et « mac »,
// AES-256-GCM et HMAC-SHA256. Il est partagé par le client et le serveur.
package chiffrement

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
)

// Tailles imposées par le protocole.
const (
	TailleCle     = 32 // clé publique X25519, clés « enc » et « mac »
	TailleNonce   = 12 // nonce AES-GCM
	TailleHachage = 32 // SHA-256 et HMAC-SHA256
)

// Cles regroupe les deux clés de session dérivées du secret X25519.
// Les mêmes clés servent dans les deux sens.
type Cles struct {
	Enc [TailleCle]byte // AES-256-GCM
	Mac [TailleCle]byte // HMAC-SHA256
}

// ---------------------------------------------------------------------------
// Échange X25519
// ---------------------------------------------------------------------------

// GenererCleEphemere crée une paire X25519 pour une seule session.
func GenererCleEphemere() (*ecdh.PrivateKey, error) {
	return ecdh.X25519().GenerateKey(rand.Reader)
}

// DeriverCles calcule le secret partagé X25519 à partir de notre clé privée et de la
// clé publique reçue (32 octets), puis en dérive les clés de session :
// enc = SHA-256(secret || "enc"), mac = SHA-256(secret || "mac").
func DeriverCles(privee *ecdh.PrivateKey, publiqueRecue []byte) (Cles, error) {
	pub, err := ecdh.X25519().NewPublicKey(publiqueRecue)
	if err != nil {
		return Cles{}, fmt.Errorf("clé publique X25519 invalide : %w", err)
	}
	secret, err := privee.ECDH(pub)
	if err != nil {
		return Cles{}, fmt.Errorf("échange X25519 : %w", err)
	}
	return ClesDepuisSecret(secret), nil
}

// ClesDepuisSecret applique la dérivation imposée au secret partagé.
func ClesDepuisSecret(secret []byte) Cles {
	var c Cles
	c.Enc = sha256.Sum256(append(append([]byte{}, secret...), "enc"...))
	c.Mac = sha256.Sum256(append(append([]byte{}, secret...), "mac"...))
	return c
}

// ---------------------------------------------------------------------------
// Signature ECDSA de la poignée de main
// ---------------------------------------------------------------------------

// EmpreintePoigneeDeMain = SHA-256(clé publique du client || clé publique du serveur).
func EmpreintePoigneeDeMain(pubClient, pubServeur []byte) [32]byte {
	donnees := make([]byte, 0, len(pubClient)+len(pubServeur))
	donnees = append(donnees, pubClient...)
	donnees = append(donnees, pubServeur...)
	return sha256.Sum256(donnees)
}

// SignerPoigneeDeMain signe l'empreinte avec la clé privée permanente du serveur (ASN.1).
func SignerPoigneeDeMain(cle *ecdsa.PrivateKey, pubClient, pubServeur []byte) ([]byte, error) {
	empreinte := EmpreintePoigneeDeMain(pubClient, pubServeur)
	return ecdsa.SignASN1(rand.Reader, cle, empreinte[:])
}

// VerifierPoigneeDeMain vérifie la signature du serveur avec sa clé publique permanente.
func VerifierPoigneeDeMain(cle *ecdsa.PublicKey, pubClient, pubServeur, signature []byte) bool {
	empreinte := EmpreintePoigneeDeMain(pubClient, pubServeur)
	return ecdsa.VerifyASN1(cle, empreinte[:], signature)
}

// ChargerClePrivee lit la clé privée permanente du serveur (PEM « PRIVATE KEY », PKCS#8).
func ChargerClePrivee(donneesPEM []byte) (*ecdsa.PrivateKey, error) {
	bloc, _ := pem.Decode(donneesPEM)
	if bloc == nil {
		return nil, errors.New("clé privée : PEM introuvable")
	}
	cle, err := x509.ParsePKCS8PrivateKey(bloc.Bytes)
	if err != nil {
		return nil, fmt.Errorf("clé privée : %w", err)
	}
	ec, ok := cle.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("clé privée : ce n'est pas une clé ECDSA")
	}
	return ec, nil
}

// ChargerClePublique lit la clé publique permanente du serveur (PEM « PUBLIC KEY », PKIX).
func ChargerClePublique(donneesPEM []byte) (*ecdsa.PublicKey, error) {
	bloc, _ := pem.Decode(donneesPEM)
	if bloc == nil {
		return nil, errors.New("clé publique : PEM introuvable")
	}
	cle, err := x509.ParsePKIXPublicKey(bloc.Bytes)
	if err != nil {
		return nil, fmt.Errorf("clé publique : %w", err)
	}
	ec, ok := cle.(*ecdsa.PublicKey)
	if !ok {
		return nil, errors.New("clé publique : ce n'est pas une clé ECDSA")
	}
	return ec, nil
}

// ---------------------------------------------------------------------------
// AES-256-GCM et HMAC-SHA256
// ---------------------------------------------------------------------------

// Chiffrer retourne nonce (12 octets, aléatoire) || AES-256-GCM(clair), sans données additionnelles.
func Chiffrer(cle [TailleCle]byte, clair []byte) ([]byte, error) {
	gcm, err := nouveauGCM(cle)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, TailleNonce, TailleNonce+len(clair)+gcm.Overhead())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, clair, nil), nil
}

// Dechiffrer prend nonce || texte chiffré et retourne le clair, ou une erreur si
// l'authentification GCM échoue.
func Dechiffrer(cle [TailleCle]byte, contenu []byte) ([]byte, error) {
	gcm, err := nouveauGCM(cle)
	if err != nil {
		return nil, err
	}
	if len(contenu) < TailleNonce+gcm.Overhead() {
		return nil, errors.New("contenu chiffré trop court")
	}
	clair, err := gcm.Open(nil, contenu[:TailleNonce], contenu[TailleNonce:], nil)
	if err != nil {
		return nil, errors.New("déchiffrement refusé")
	}
	return clair, nil
}

func nouveauGCM(cle [TailleCle]byte) (cipher.AEAD, error) {
	bloc, err := aes.NewCipher(cle[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(bloc)
}

// HMAC retourne HMAC-SHA256(cle, donnees).
func HMAC(cle []byte, donnees []byte) []byte {
	h := hmac.New(sha256.New, cle)
	h.Write(donnees)
	return h.Sum(nil)
}

// VerifierHMAC compare en temps constant le HMAC attendu et celui reçu.
func VerifierHMAC(cle []byte, donnees, recu []byte) bool {
	return hmac.Equal(HMAC(cle, donnees), recu)
}
