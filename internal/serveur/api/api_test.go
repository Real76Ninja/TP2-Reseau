package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"tp2echecs/internal/serveur/bd"
	"tp2echecs/internal/serveur/jetons"
)

func TestMain(m *testing.M) {
	coutBcrypt = bcrypt.MinCost // tests rapides
	m.Run()
}

// depotMemoire imite la base de données.
type depotMemoire struct {
	mu         sync.Mutex
	joueurs    map[string]bd.Joueur
	revoques   map[string]bool
	echecs     map[string]int
	bloques    map[string]time.Time
	compteurs  map[string]int
	pingErreur error
}

func nouveauDepot() *depotMemoire {
	return &depotMemoire{
		joueurs: map[string]bd.Joueur{}, revoques: map[string]bool{},
		echecs: map[string]int{}, bloques: map[string]time.Time{}, compteurs: map[string]int{},
	}
}

func (d *depotMemoire) CreerJoueur(_ context.Context, j bd.Joueur) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.joueurs[j.Utilisateur]; ok {
		return bd.ErrDoublon
	}
	d.joueurs[j.Utilisateur] = j
	return nil
}
func (d *depotMemoire) JoueurParNom(_ context.Context, nom string) (bd.Joueur, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	j, ok := d.joueurs[nom]
	if !ok {
		return j, bd.ErrIntrouvable
	}
	return j, nil
}
func (d *depotMemoire) Revoquer(_ context.Context, id string, _ time.Time) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.revoques[id] = true
	return nil
}
func (d *depotMemoire) EstRevoque(_ context.Context, ids ...string) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, id := range ids {
		if d.revoques[id] {
			return true, nil
		}
	}
	return false, nil
}
func (d *depotMemoire) BloqueJusqua(_ context.Context, cle string) (time.Time, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if t, ok := d.bloques[cle]; ok && t.After(time.Now()) {
		return t, nil
	}
	return time.Time{}, nil
}
func (d *depotMemoire) EnregistrerEchec(_ context.Context, cle string, delai func(int) time.Duration) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.echecs[cle]++
	if x := delai(d.echecs[cle]); x > 0 {
		d.bloques[cle] = time.Now().Add(x)
	}
	return nil
}
func (d *depotMemoire) EffacerEssais(_ context.Context, cle string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.echecs, cle)
	delete(d.bloques, cle)
	return nil
}
func (d *depotMemoire) Compter(_ context.Context, cle string, _ time.Duration) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.compteurs[cle]++
	return d.compteurs[cle], nil
}
func (d *depotMemoire) JoueursDisponibles(context.Context, uuid.UUID, time.Duration) ([]bd.JoueurPublic, error) {
	return []bd.JoueurPublic{}, nil
}
func (d *depotMemoire) PartiesSauvegardees(context.Context, uuid.UUID, time.Duration) ([]bd.PartieSauvegardee, error) {
	return []bd.PartieSauvegardee{}, nil
}
func (d *depotMemoire) Ping(context.Context) error { return d.pingErreur }

// ---------------------------------------------------------------------------

type banc struct {
	t     *testing.T
	depot *depotMemoire
	api   *API
	h     http.Handler
}

func nouveauBanc(t *testing.T) *banc {
	d := nouveauDepot()
	e, err := jetons.NouvelEmetteur(
		[]byte(strings.Repeat("a", 32)), []byte(strings.Repeat("b", 32)),
		15*time.Minute, 7*24*time.Hour, d)
	if err != nil {
		t.Fatal(err)
	}
	a := Nouvelle(Options{Depot: d, Jetons: e, DureeSession: 30 * time.Second})
	return &banc{t: t, depot: d, api: a, h: a.Routes()}
}

// appel envoie une requête et décode la réponse JSON.
func (b *banc) appel(methode, chemin, corps, jeton string) (int, map[string]any) {
	b.t.Helper()
	var r io.Reader
	if corps != "" {
		r = strings.NewReader(corps)
	}
	req := httptest.NewRequest(methode, chemin, r)
	if corps != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if jeton != "" {
		req.Header.Set("Authorization", "Bearer "+jeton)
	}
	req.RemoteAddr = "10.0.0.1:5555"
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, req)

	var v map[string]any
	if w.Body.Len() > 0 && strings.HasPrefix(strings.TrimSpace(w.Body.String()), "{") {
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			b.t.Fatalf("réponse non JSON : %q", w.Body.String())
		}
	}
	return w.Code, v
}

func (b *banc) inscrire(mdp string) string {
	code, v := b.appel("POST", "/inscription", `{"mot_de_passe":"`+mdp+`"}`, "")
	if code != http.StatusCreated {
		b.t.Fatalf("inscription : %d %v", code, v)
	}
	return v["utilisateur"].(string)
}

func (b *banc) connecter(nom, mdp string) map[string]any {
	code, v := b.appel("POST", "/login", `{"utilisateur":"`+nom+`","mot_de_passe":"`+mdp+`"}`, "")
	if code != http.StatusOK {
		b.t.Fatalf("login : %d %v", code, v)
	}
	return v
}

// ---------------------------------------------------------------------------
// Middleware JWT
// ---------------------------------------------------------------------------

func TestMiddlewareJWT(t *testing.T) {
	b := nouveauBanc(t)
	nom := b.inscrire("motdepasse-solide")
	v := b.connecter(nom, "motdepasse-solide")
	acces := v["access_token"].(string)
	refresh := v["refresh_token"].(string)

	// Le middleware range les claims dans le contexte.
	var vu *jetons.Claims
	h := b.api.protege(func(w http.ResponseWriter, r *http.Request) {
		vu, _ = ClaimsDe(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest("GET", "/x", nil)
	req.Header.Set("Authorization", "Bearer "+acces)
	w := httptest.NewRecorder()
	h(w, req)
	if w.Code != http.StatusOK || vu == nil || vu.Subject != v["uuid"] {
		t.Fatalf("jeton valide : code %d, claims %+v", w.Code, vu)
	}

	refus := map[string]string{
		"sans en-tête":        "",
		"jeton vide":          "Bearer ",
		"schéma Basic":        "Basic " + acces,
		"jeton altéré":        "Bearer " + acces[:len(acces)-2] + "xx",
		"refresh comme accès": "Bearer " + refresh,
		"n'importe quoi":      "Bearer abc.def.ghi",
	}
	for nomCas, entete := range refus {
		req := httptest.NewRequest("GET", "/joueurs", nil)
		if entete != "" {
			req.Header.Set("Authorization", entete)
		}
		w := httptest.NewRecorder()
		b.h.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), `"erreur"`) {
			t.Errorf("%s : %d %s", nomCas, w.Code, w.Body.String())
		}
	}
}

func TestLogoutRevoqueAccesEtRefresh(t *testing.T) {
	b := nouveauBanc(t)
	nom := b.inscrire("motdepasse-solide")
	v := b.connecter(nom, "motdepasse-solide")
	acces, refresh := v["access_token"].(string), v["refresh_token"].(string)

	if code, _ := b.appel("GET", "/joueurs", "", acces); code != http.StatusOK {
		t.Fatalf("/joueurs avant logout : %d", code)
	}
	if code, _ := b.appel("POST", "/logout", "", acces); code != http.StatusNoContent {
		t.Fatalf("/logout : %d", code)
	}
	if code, _ := b.appel("GET", "/joueurs", "", acces); code != http.StatusUnauthorized {
		t.Errorf("access token révoqué encore accepté : %d", code)
	}
	if code, _ := b.appel("POST", "/refresh", `{"refresh_token":"`+refresh+`"}`, ""); code != http.StatusUnauthorized {
		t.Errorf("refresh token après logout encore accepté : %d", code)
	}
}

func TestRefresh(t *testing.T) {
	b := nouveauBanc(t)
	nom := b.inscrire("motdepasse-solide")
	v := b.connecter(nom, "motdepasse-solide")

	code, r := b.appel("POST", "/refresh", `{"refresh_token":"`+v["refresh_token"].(string)+`"}`, "")
	if code != http.StatusOK || r["access_token"] == "" || r["expire_dans"] != float64(900) {
		t.Fatalf("/refresh : %d %v", code, r)
	}
	if code, _ := b.appel("GET", "/parties", "", r["access_token"].(string)); code != http.StatusOK {
		t.Errorf("nouvel access token refusé : %d", code)
	}
	if code, _ := b.appel("POST", "/refresh", `{"refresh_token":"`+v["access_token"].(string)+`"}`, ""); code != http.StatusUnauthorized {
		t.Errorf("access token accepté par /refresh : %d", code)
	}
}

// ---------------------------------------------------------------------------
// Inscription, login, limitation
// ---------------------------------------------------------------------------

func TestInscription(t *testing.T) {
	b := nouveauBanc(t)
	code, v := b.appel("POST", "/inscription", `{"mot_de_passe":"motdepasse-solide"}`, "")
	if code != http.StatusCreated {
		t.Fatalf("%d %v", code, v)
	}
	if !nomValide(v["utilisateur"].(string)) {
		t.Errorf("nom généré mal formé : %v", v["utilisateur"])
	}
	if _, err := uuid.Parse(v["uuid"].(string)); err != nil {
		t.Errorf("uuid invalide : %v", v["uuid"])
	}
	j := b.depot.joueurs[v["utilisateur"].(string)]
	if strings.Contains(j.Hash, "motdepasse") || bcrypt.CompareHashAndPassword([]byte(j.Hash), []byte("motdepasse-solide")) != nil {
		t.Error("le mot de passe n'est pas haché avec bcrypt")
	}

	invalides := map[string]string{
		"trop court":        `{"mot_de_passe":"court"}`,
		"9 caractères":      `{"mot_de_passe":"123456789"}`,
		"plus de 72 octets": `{"mot_de_passe":"` + strings.Repeat("é", 37) + `"}`,
		"champ inconnu":     `{"mot_de_passe":"motdepasse-solide","nom":"Jean"}`,
		"JSON invalide":     `{"mot_de_passe":`,
		"deux objets":       `{"mot_de_passe":"motdepasse-solide"}{}`,
		"type incorrect":    `{"mot_de_passe":12345678901}`,
	}
	for nom, corps := range invalides {
		if code, v := b.appel("POST", "/inscription", corps, ""); code != http.StatusBadRequest || v["erreur"] == nil {
			t.Errorf("%s : %d %v", nom, code, v)
		}
	}

	// 10 caractères accentués (20 octets) : accepté.
	if code, _ := b.appel("POST", "/inscription", `{"mot_de_passe":"éééééééééé"}`, ""); code != http.StatusCreated {
		t.Errorf("10 caractères accentués refusés : %d", code)
	}
}

func TestCorpsLimites(t *testing.T) {
	b := nouveauBanc(t)
	gros := `{"mot_de_passe":"` + strings.Repeat("a", TailleMaxCorps) + `"}`
	if code, _ := b.appel("POST", "/inscription", gros, ""); code != http.StatusBadRequest {
		t.Errorf("corps trop grand : %d", code)
	}
	req := httptest.NewRequest("POST", "/inscription", strings.NewReader(`{"mot_de_passe":"motdepasse-solide"}`))
	req.Header.Set("Content-Type", "text/plain")
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("Content-Type text/plain : %d", w.Code)
	}
}

func TestLoginMemeReponsePourTousLesEchecs(t *testing.T) {
	b := nouveauBanc(t)
	nom := b.inscrire("motdepasse-solide")

	cas := map[string]string{
		"mauvais mot de passe": `{"utilisateur":"` + nom + `","mot_de_passe":"pas-le-bon-mdp"}`,
		"nom inconnu":          `{"utilisateur":"roi-calme-0000","mot_de_passe":"motdepasse-solide"}`,
		"nom mal formé":        `{"utilisateur":"' OR 1=1 --","mot_de_passe":"motdepasse-solide"}`,
	}
	for nomCas, corps := range cas {
		code, v := b.appel("POST", "/login", corps, "")
		if code != http.StatusUnauthorized || v["erreur"] != "identifiants invalides" {
			t.Errorf("%s : %d %v", nomCas, code, v)
		}
	}
}

func TestLoginTropDEssais(t *testing.T) {
	b := nouveauBanc(t)
	nom := b.inscrire("motdepasse-solide")
	mauvais := `{"utilisateur":"` + nom + `","mot_de_passe":"pas-le-bon-mdp"}`

	for i := 1; i < SeuilEchecsNom; i++ {
		if code, _ := b.appel("POST", "/login", mauvais, ""); code != http.StatusUnauthorized {
			t.Fatalf("essai %d : %d", i, code)
		}
	}
	b.appel("POST", "/login", mauvais, "") // atteint le seuil : bloqué
	code, v := b.appel("POST", "/login", `{"utilisateur":"`+nom+`","mot_de_passe":"motdepasse-solide"}`, "")
	if code != http.StatusTooManyRequests || v["erreur"] == nil {
		t.Fatalf("après %d échecs : %d %v (429 attendu, même avec le bon mot de passe)", SeuilEchecsNom, code, v)
	}
}

func TestLimiteJoueurs(t *testing.T) {
	b := nouveauBanc(t)
	nom := b.inscrire("motdepasse-solide")
	acces := b.connecter(nom, "motdepasse-solide")["access_token"].(string)
	for i := 0; i < LimiteJoueursParMinute; i++ {
		if code, _ := b.appel("GET", "/joueurs", "", acces); code != http.StatusOK {
			t.Fatalf("appel %d : %d", i+1, code)
		}
	}
	if code, _ := b.appel("GET", "/joueurs", "", acces); code != http.StatusTooManyRequests {
		t.Errorf("appel %d : %d, 429 attendu", LimiteJoueursParMinute+1, code)
	}
}

func TestDelaiCroissant(t *testing.T) {
	d := delaiCroissant(3)
	attendus := map[int]time.Duration{1: 0, 2: 0, 3: time.Second, 4: 2 * time.Second, 5: 4 * time.Second, 30: BlocageMax, 100: BlocageMax}
	for echecs, attendu := range attendus {
		if got := d(echecs); got != attendu {
			t.Errorf("%d échecs : %v, %v attendu", echecs, got, attendu)
		}
	}
}

// ---------------------------------------------------------------------------
// Divers
// ---------------------------------------------------------------------------

func TestSondesEtRoutes(t *testing.T) {
	b := nouveauBanc(t)
	if code, _ := b.appel("GET", "/healthz", "", ""); code != http.StatusOK {
		t.Errorf("/healthz : %d", code)
	}
	if code, _ := b.appel("GET", "/readyz", "", ""); code != http.StatusServiceUnavailable {
		t.Errorf("/readyz sans UDP : %d", code)
	}
	b.api.UDPPret = func() bool { return true }
	if code, _ := b.appel("GET", "/readyz", "", ""); code != http.StatusOK {
		t.Errorf("/readyz prêt : %d", code)
	}
	b.depot.pingErreur = io.ErrUnexpectedEOF
	if code, _ := b.appel("GET", "/readyz", "", ""); code != http.StatusServiceUnavailable {
		t.Errorf("/readyz sans base : %d", code)
	}
	if code, v := b.appel("GET", "/login", "", ""); code != http.StatusMethodNotAllowed || v["erreur"] == nil {
		t.Errorf("GET /login : %d %v", code, v)
	}
	if code, v := b.appel("GET", "/admin", "", ""); code != http.StatusNotFound || v["erreur"] == nil {
		t.Errorf("route inconnue : %d %v", code, v)
	}
}

func TestAdresseClient(t *testing.T) {
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "10.1.2.3:4444"
	req.Header.Set("X-Forwarded-For", "1.1.1.1, 192.168.65.3")

	a := &API{}
	if got := a.adresseClient(req); got != "10.1.2.3" {
		t.Errorf("hors du cluster, X-Forwarded-For doit être ignoré : %s", got)
	}
	a.ConfianceProxy = true
	if got := a.adresseClient(req); got != "192.168.65.3" {
		t.Errorf("derrière la Gateway, dernière entrée attendue : %s", got)
	}
}

func TestGenererNom(t *testing.T) {
	vus := map[string]bool{}
	for i := 0; i < 200; i++ {
		n, err := genererNom()
		if err != nil || !nomValide(n) {
			t.Fatalf("nom %q, erreur %v", n, err)
		}
		vus[n] = true
	}
	if len(vus) < 190 {
		t.Errorf("trop de doublons : %d noms distincts sur 200", len(vus))
	}
}
