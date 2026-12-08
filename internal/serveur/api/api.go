// Package api sert l'API HTTP du serveur : inscription, connexion (JWT), renouvellement,
// déconnexion, joueurs connectés, parties sauvegardées et sondes Kubernetes.
// Dans le cluster, elle parle HTTP derrière la Gateway (qui termine le TLS) ;
// en développement, elle sert directement en HTTPS (TLS 1.3 minimal).
package api

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"tp2echecs/internal/serveur/bd"
	"tp2echecs/internal/serveur/jetons"
)

// Depot regroupe ce dont l'API a besoin dans la base (implémenté par *bd.BD).
type Depot interface {
	CreerJoueur(ctx context.Context, j bd.Joueur) error
	JoueurParNom(ctx context.Context, nom string) (bd.Joueur, error)
	Revoquer(ctx context.Context, id string, expiration time.Time) error
	BloqueJusqua(ctx context.Context, cle string) (time.Time, error)
	EnregistrerEchec(ctx context.Context, cle string, delai func(int) time.Duration) error
	EffacerEssais(ctx context.Context, cle string) error
	Compter(ctx context.Context, cle string, fenetre time.Duration) (int, error)
	JoueursDisponibles(ctx context.Context, sauf uuid.UUID, session time.Duration) ([]bd.JoueurPublic, error)
	PartiesSauvegardees(ctx context.Context, joueur uuid.UUID, session time.Duration) ([]bd.PartieSauvegardee, error)
	Ping(ctx context.Context) error
}

// Limites de débit et de taille.
const (
	TailleMaxCorps = 4 << 10 // 4 Kio : les corps sont de petits objets JSON

	LimiteJoueursParMinute     = 30 // GET /joueurs, par joueur et par adresse
	LimiteInscriptionsParHeure = 20 // POST /inscription, par adresse

	SeuilEchecsNom     = 3  // échecs de /login avant le premier blocage, par nom
	SeuilEchecsAdresse = 10 // et par adresse (plusieurs joueurs derrière une même adresse)
	BlocageMax         = 15 * time.Minute
)

// coutBcrypt : environ 250 ms par hachage sur un poste récent.
var coutBcrypt = 12

// Options de l'API.
type Options struct {
	Depot          Depot
	Jetons         *jetons.Emetteur
	ConfianceProxy bool          // adresse du client dans X-Forwarded-For (derrière la Gateway)
	DureeSession   time.Duration // session UDP sans message (joueurs « connectés »)
	UDPPret        func() bool   // le serveur écoute en UDP (sonde /readyz)
}

// API regroupe les gestionnaires HTTP.
type API struct {
	Options
	hachageFactice []byte // pour un nom inconnu : même temps de réponse qu'un mauvais mot de passe
}

// Nouvelle crée l'API.
func Nouvelle(o Options) *API {
	if o.UDPPret == nil {
		o.UDPPret = func() bool { return false }
	}
	return &API{Options: o, hachageFactice: hachageFactice()}
}

// Routes retourne le routeur, enveloppé par la journalisation.
func (a *API) Routes() http.Handler {
	mux := http.NewServeMux()

	routes := map[string]http.HandlerFunc{
		"POST /inscription": a.inscription,
		"POST /login":       a.login,
		"POST /refresh":     a.refresh,
		"POST /logout":      a.protege(a.logout),
		"GET /joueurs":      a.protege(a.joueurs),
		"GET /parties":      a.protege(a.parties),
		"GET /healthz":      a.healthz,
		"GET /readyz":       a.readyz,
	}
	for motif, h := range routes {
		mux.HandleFunc(motif, h)
		// Même chemin, autre méthode : 405 en JSON plutôt que le texte par défaut.
		var methode, chemin string
		fmt.Sscanf(motif, "%s %s", &methode, &chemin)
		mux.HandleFunc(chemin, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Allow", methode)
			erreur(w, http.StatusMethodNotAllowed, "méthode non permise")
		})
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		erreur(w, http.StatusNotFound, "route inconnue")
	})
	return journaliser(mux)
}

// NouveauServeurHTTP crée le http.Server avec les délais imposés. tlsActif : HTTPS, TLS 1.3 minimal.
func NouveauServeurHTTP(adresse string, h http.Handler, tlsActif bool) *http.Server {
	s := &http.Server{
		Addr:              adresse,
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          slog.NewLogLogger(slog.Default().Handler(), slog.LevelWarn),
	}
	if tlsActif {
		s.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS13}
	}
	return s
}

// journaliser trace chaque requête (méthode, chemin, code, durée), jamais le corps.
func journaliser(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		debut := time.Now()
		ec := &ecrivainCode{ResponseWriter: w, code: http.StatusOK}
		h.ServeHTTP(ec, r)
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" {
			return // les sondes passent toutes les quelques secondes
		}
		slog.Info("http", "methode", r.Method, "chemin", r.URL.Path, "code", ec.code,
			"duree", time.Since(debut).Round(time.Millisecond))
	})
}

type ecrivainCode struct {
	http.ResponseWriter
	code int
}

func (e *ecrivainCode) WriteHeader(code int) {
	e.code = code
	e.ResponseWriter.WriteHeader(code)
}
