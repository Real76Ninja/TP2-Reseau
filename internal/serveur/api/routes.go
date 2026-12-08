package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"tp2echecs/internal/serveur/bd"
)

// POST /inscription {"mot_de_passe"} → 201 {"uuid", "utilisateur"}
func (a *API) inscription(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MotDePasse string `json:"mot_de_passe"`
	}
	if err := lireJSON(w, r, &req); err != nil {
		erreur(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validerMotDePasse(req.MotDePasse); err != nil {
		erreur(w, http.StatusBadRequest, err.Error())
		return
	}
	if a.depasse(w, r, "inscription:ip:"+a.adresseClient(r), time.Hour, LimiteInscriptionsParHeure) {
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.MotDePasse), coutBcrypt)
	if err != nil {
		a.interne(w, "bcrypt", err)
		return
	}

	j := bd.Joueur{UUID: uuid.New(), Hash: string(hash)}
	for essai := 0; essai < 20; essai++ {
		if j.Utilisateur, err = genererNom(); err != nil {
			a.interne(w, "génération du nom", err)
			return
		}
		err = a.Depot.CreerJoueur(r.Context(), j)
		if !errors.Is(err, bd.ErrDoublon) {
			break // succès, ou autre erreur ; sinon le nom existe déjà : on en tire un autre
		}
	}
	if err != nil {
		a.interne(w, "création du joueur", err)
		return
	}
	slog.Info("inscription", "joueur", j.UUID, "utilisateur", j.Utilisateur)
	repondre(w, http.StatusCreated, map[string]string{"uuid": j.UUID.String(), "utilisateur": j.Utilisateur})
}

// POST /login {"utilisateur", "mot_de_passe"} → 200 {"uuid", "access_token", "refresh_token", "expire_dans"}
// Tout échec répond 401 « identifiants invalides », que le nom existe ou non ; trop d'essais : 429.
func (a *API) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Utilisateur string `json:"utilisateur"`
		MotDePasse  string `json:"mot_de_passe"`
	}
	if err := lireJSON(w, r, &req); err != nil {
		erreur(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx := r.Context()
	cleNom := "nom:" + req.Utilisateur
	cleIP := "ip:" + a.adresseClient(r)
	if !nomValide(req.Utilisateur) {
		cleNom = "" // nom mal formé : il ne peut pas exister, on ne limite que par adresse
	}

	// Trop d'essais récents (par nom ou par adresse) : refusé sans vérifier le mot de passe.
	for _, cle := range []string{cleNom, cleIP} {
		if cle == "" {
			continue
		}
		jusqua, err := a.Depot.BloqueJusqua(ctx, cle)
		if err != nil {
			a.interne(w, "limitation des essais", err)
			return
		}
		if !jusqua.IsZero() {
			attente := int(time.Until(jusqua).Seconds()) + 1
			w.Header().Set("Retry-After", strconv.Itoa(attente))
			erreur(w, http.StatusTooManyRequests, "trop d'essais, réessayez plus tard")
			return
		}
	}

	joueur, err := a.verifierIdentifiants(ctx, req.Utilisateur, req.MotDePasse)
	if err != nil {
		if !errors.Is(err, errIdentifiants) {
			a.interne(w, "login", err)
			return
		}
		if cleNom != "" {
			a.Depot.EnregistrerEchec(ctx, cleNom, delaiCroissant(SeuilEchecsNom))
		}
		a.Depot.EnregistrerEchec(ctx, cleIP, delaiCroissant(SeuilEchecsAdresse))
		slog.Info("login refusé", "adresse", a.adresseClient(r))
		erreur(w, http.StatusUnauthorized, "identifiants invalides")
		return
	}
	a.Depot.EffacerEssais(ctx, cleNom)

	paire, err := a.Jetons.EmettrePaire(joueur.UUID)
	if err != nil {
		a.interne(w, "émission des jetons", err)
		return
	}
	slog.Info("login", "joueur", joueur.UUID)
	repondre(w, http.StatusOK, map[string]any{
		"uuid":          joueur.UUID.String(),
		"access_token":  paire.Acces,
		"refresh_token": paire.Refresh,
		"expire_dans":   int(a.Jetons.DureeAcces().Seconds()),
	})
}

var errIdentifiants = errors.New("identifiants invalides")

// verifierIdentifiants compare toujours un hachage bcrypt, même si le nom n'existe pas,
// pour ne pas révéler par le temps de réponse quels noms existent.
func (a *API) verifierIdentifiants(ctx context.Context, nom, mdp string) (bd.Joueur, error) {
	if !nomValide(nom) || validerMotDePasse(mdp) != nil {
		bcrypt.CompareHashAndPassword(a.hachageFactice, []byte("x"))
		return bd.Joueur{}, errIdentifiants
	}
	j, err := a.Depot.JoueurParNom(ctx, nom)
	if errors.Is(err, bd.ErrIntrouvable) {
		bcrypt.CompareHashAndPassword(a.hachageFactice, []byte(mdp))
		return bd.Joueur{}, errIdentifiants
	}
	if err != nil {
		return bd.Joueur{}, err
	}
	if bcrypt.CompareHashAndPassword([]byte(j.Hash), []byte(mdp)) != nil {
		return bd.Joueur{}, errIdentifiants
	}
	return j, nil
}

// POST /refresh {"refresh_token"} → 200 {"access_token", "expire_dans"}
func (a *API) refresh(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RefreshToken string `json:"refresh_token"`
	}
	if err := lireJSON(w, r, &req); err != nil {
		erreur(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.RefreshToken == "" || len(req.RefreshToken) > 2048 {
		erreur(w, http.StatusBadRequest, "refresh_token manquant ou invalide")
		return
	}
	claims, err := a.Jetons.ValiderRefresh(r.Context(), req.RefreshToken)
	if err != nil {
		slog.Info("refresh refusé", "raison", err)
		erreur(w, http.StatusUnauthorized, "identification refusée")
		return
	}
	joueur, _ := claims.Joueur()
	acces, err := a.Jetons.EmettreAcces(joueur, claims.SID)
	if err != nil {
		a.interne(w, "émission du jeton", err)
		return
	}
	repondre(w, http.StatusOK, map[string]any{
		"access_token": acces,
		"expire_dans":  int(a.Jetons.DureeAcces().Seconds()),
	})
}

// POST /logout → 204. Révoque l'access token (jti) et la connexion (sid), donc aussi le
// refresh token issu du même /login.
func (a *API) logout(w http.ResponseWriter, r *http.Request) {
	claims, _ := ClaimsDe(r.Context())
	if err := a.Depot.Revoquer(r.Context(), claims.ID, claims.ExpiresAt.Time); err != nil {
		a.interne(w, "révocation", err)
		return
	}
	if err := a.Depot.Revoquer(r.Context(), claims.SID, time.Now().Add(a.Jetons.DureeRefresh())); err != nil {
		a.interne(w, "révocation", err)
		return
	}
	slog.Info("logout", "joueur", claims.Subject)
	w.WriteHeader(http.StatusNoContent)
}

// GET /joueurs → 200 [{"uuid", "utilisateur"}]. Débit limité par joueur et par adresse.
func (a *API) joueurs(w http.ResponseWriter, r *http.Request) {
	claims, _ := ClaimsDe(r.Context())
	if a.depasse(w, r, "joueurs:sub:"+claims.Subject, time.Minute, LimiteJoueursParMinute) ||
		a.depasse(w, r, "joueurs:ip:"+a.adresseClient(r), time.Minute, LimiteJoueursParMinute) {
		return
	}
	moi, _ := claims.Joueur()
	liste, err := a.Depot.JoueursDisponibles(r.Context(), moi, a.DureeSession)
	if err != nil {
		a.interne(w, "joueurs", err)
		return
	}
	repondre(w, http.StatusOK, liste)
}

// GET /parties → 200 [{"uuid", "mode", "adversaire", "adversaire_connecte", "couleur", "position", "mise_a_jour"}]
func (a *API) parties(w http.ResponseWriter, r *http.Request) {
	claims, _ := ClaimsDe(r.Context())
	moi, _ := claims.Joueur()
	liste, err := a.Depot.PartiesSauvegardees(r.Context(), moi, a.DureeSession)
	if err != nil {
		a.interne(w, "parties", err)
		return
	}
	repondre(w, http.StatusOK, liste)
}

// GET /healthz : le processus répond.
func (a *API) healthz(w http.ResponseWriter, r *http.Request) {
	repondre(w, http.StatusOK, map[string]string{"etat": "ok"})
}

// GET /readyz : 200 seulement si la base répond et que le serveur écoute en UDP.
func (a *API) readyz(w http.ResponseWriter, r *http.Request) {
	ctx, annuler := context.WithTimeout(r.Context(), 2*time.Second)
	defer annuler()
	if err := a.Depot.Ping(ctx); err != nil {
		erreur(w, http.StatusServiceUnavailable, "base de données injoignable")
		return
	}
	if !a.UDPPret() {
		erreur(w, http.StatusServiceUnavailable, "UDP pas encore à l'écoute")
		return
	}
	repondre(w, http.StatusOK, map[string]string{"etat": "pret"})
}

// depasse compte l'appel et répond 429 si la limite de la fenêtre est dépassée.
func (a *API) depasse(w http.ResponseWriter, r *http.Request, cle string, fenetre time.Duration, limite int) bool {
	n, err := a.Depot.Compter(r.Context(), cle, fenetre)
	if err != nil {
		a.interne(w, "limitation du débit", err)
		return true
	}
	if n > limite {
		w.Header().Set("Retry-After", strconv.Itoa(int(fenetre.Seconds())))
		erreur(w, http.StatusTooManyRequests, "trop de requêtes, réessayez plus tard")
		return true
	}
	return false
}

func (a *API) interne(w http.ResponseWriter, contexte string, err error) {
	slog.Error("erreur interne", "contexte", contexte, "erreur", err)
	erreur(w, http.StatusInternalServerError, "erreur interne")
}
