package api

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"mime"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

// ---------------------------------------------------------------------------
// Réponses JSON
// ---------------------------------------------------------------------------

func repondre(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	if v != nil {
		json.NewEncoder(w).Encode(v)
	}
}

// erreur répond toujours {"erreur": "message"}.
func erreur(w http.ResponseWriter, code int, message string) {
	repondre(w, code, map[string]string{"erreur": message})
}

// lireJSON lit un corps JSON : Content-Type application/json, taille limitée
// (http.MaxBytesReader), champs inconnus refusés, un seul objet.
func lireJSON(w http.ResponseWriter, r *http.Request, dest any) error {
	if t, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || t != "application/json" {
		return errors.New("Content-Type application/json attendu")
	}
	r.Body = http.MaxBytesReader(w, r.Body, TailleMaxCorps)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dest); err != nil {
		var trop *http.MaxBytesError
		if errors.As(err, &trop) {
			return fmt.Errorf("corps trop grand (maximum %d octets)", TailleMaxCorps)
		}
		return errors.New("JSON invalide")
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("un seul objet JSON attendu")
	}
	return nil
}

// ---------------------------------------------------------------------------
// Validation des entrées
// ---------------------------------------------------------------------------

// validerMotDePasse : au moins 10 caractères et au plus 72 octets en UTF-8 (limite de bcrypt).
func validerMotDePasse(mdp string) error {
	if !utf8.ValidString(mdp) {
		return errors.New("mot de passe : UTF-8 invalide")
	}
	if utf8.RuneCountInString(mdp) < 10 {
		return errors.New("mot de passe : au moins 10 caractères")
	}
	if len(mdp) > 72 {
		return errors.New("mot de passe : au plus 72 octets")
	}
	return nil
}

// formatNom : deux mots et un nombre de 4 chiffres (cavalier-rapide-4821).
var formatNom = regexp.MustCompile(`^[a-z]{2,20}-[a-z]{2,20}-[0-9]{4}$`)

func nomValide(nom string) bool {
	return len(nom) <= 64 && formatNom.MatchString(nom)
}

// ---------------------------------------------------------------------------
// Noms d'utilisateur générés (aucune donnée personnelle)
// ---------------------------------------------------------------------------

var (
	nomsNoms = []string{
		"cavalier", "fou", "tour", "dame", "roi", "pion", "roque", "gambit",
		"echiquier", "colonne", "rangee", "diagonale", "fianchetto", "zugzwang",
		"tempo", "sacrifice", "clouage", "fourchette", "mat", "pat",
		"ouverture", "finale", "tactique", "strategie", "promotion", "partie",
		"tournoi", "coup", "case", "camp",
	}
	nomsAdjectifs = []string{
		"rapide", "agile", "audacieux", "brillant", "calme", "discret", "feroce",
		"fougueux", "habile", "intrepide", "loyal", "malin", "noble", "patient",
		"prudent", "redoutable", "ruse", "sage", "serein", "solide", "tenace",
		"vif", "vaillant", "subtil", "royal", "sombre", "clair", "fidele",
		"tranquille", "hardi",
	}
)

// genererNom tire deux mots et un nombre de 4 chiffres avec crypto/rand.
func genererNom() (string, error) {
	n, err := tirer(len(nomsNoms))
	if err != nil {
		return "", err
	}
	a, err := tirer(len(nomsAdjectifs))
	if err != nil {
		return "", err
	}
	c, err := tirer(10000)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s-%s-%04d", nomsNoms[n], nomsAdjectifs[a], c), nil
}

func tirer(max int) (int, error) {
	v, err := rand.Int(rand.Reader, big.NewInt(int64(max)))
	if err != nil {
		return 0, err
	}
	return int(v.Int64()), nil
}

// hachageFactice : hachage bcrypt d'un mot de passe aléatoire, comparé quand le nom n'existe
// pas, pour que /login prenne le même temps que le nom existe ou non.
func hachageFactice() []byte {
	b := make([]byte, 32)
	rand.Read(b)
	h, _ := bcrypt.GenerateFromPassword([]byte(fmt.Sprintf("%x", b)), coutBcrypt)
	return h
}

// ---------------------------------------------------------------------------
// Adresse du client et délai croissant
// ---------------------------------------------------------------------------

// adresseClient retourne l'adresse IP du client. Derrière la Gateway, Envoy ajoute l'adresse
// qu'il voit à la fin de X-Forwarded-For : on prend la dernière entrée, la seule qu'un client
// ne peut pas falsifier. Hors du cluster, on ignore cet en-tête.
func (a *API) adresseClient(r *http.Request) string {
	if a.ConfianceProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parties := strings.Split(xff, ",")
			if ip := net.ParseIP(strings.TrimSpace(parties[len(parties)-1])); ip != nil {
				return ip.String()
			}
		}
	}
	hote, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return hote
}

// delaiCroissant : aucun blocage avant seuil échecs, puis 1 s, 2 s, 4 s... jusqu'à BlocageMax.
func delaiCroissant(seuil int) func(int) time.Duration {
	return func(echecs int) time.Duration {
		if echecs < seuil {
			return 0
		}
		n := echecs - seuil
		if n > 20 {
			return BlocageMax
		}
		d := time.Second << n
		if d > BlocageMax {
			return BlocageMax
		}
		return d
	}
}
