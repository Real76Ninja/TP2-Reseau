package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"tp2echecs/internal/serveur/jetons"
)

type cleContexte struct{}

// ClaimsDe retourne les claims rangées dans le contexte par le middleware.
func ClaimsDe(ctx context.Context) (*jetons.Claims, bool) {
	c, ok := ctx.Value(cleContexte{}).(*jetons.Claims)
	return c, ok
}

// protege exige « Authorization: Bearer <access_token> » valide (algorithme HS256 imposé,
// expiration obligatoire, jeton non révoqué) et range les claims dans le contexte.
func (a *API) protege(suivant http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		entete := r.Header.Get("Authorization")
		jeton, ok := strings.CutPrefix(entete, "Bearer ")
		if !ok || strings.TrimSpace(jeton) == "" {
			erreur(w, http.StatusUnauthorized, "identification refusée")
			return
		}
		claims, err := a.Jetons.ValiderAcces(r.Context(), strings.TrimSpace(jeton))
		if err != nil {
			slog.Info("jeton refusé", "chemin", r.URL.Path, "raison", err)
			erreur(w, http.StatusUnauthorized, "identification refusée")
			return
		}
		suivant(w, r.WithContext(context.WithValue(r.Context(), cleContexte{}, claims)))
	}
}
