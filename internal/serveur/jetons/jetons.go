// Package jetons émet et valide les JWT (HS256). L'access token (15 min) et le refresh token
// (7 jours) sont signés avec deux clés différentes. La même validation sert à l'API et au
// LoginRequest UDP : algorithme imposé, expiration obligatoire, jeton non révoqué.
package jetons

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// Claims : sub (UUID du joueur), iat, exp, jti sont obligatoires. sid identifie la connexion
// (/login) : il est commun à l'access token et au refresh token, et /logout le révoque.
type Claims struct {
	SID string `json:"sid"`
	jwt.RegisteredClaims
}

// Joueur retourne l'UUID du joueur (sub).
func (c *Claims) Joueur() (uuid.UUID, error) {
	return uuid.Parse(c.Subject)
}

// Revocations dit si un jti ou un sid a été révoqué (table partagée par les pods).
type Revocations interface {
	EstRevoque(ctx context.Context, ids ...string) (bool, error)
}

// Erreurs de validation.
var (
	ErrJetonInvalide = errors.New("jeton invalide")
	ErrJetonRevoque  = errors.New("jeton révoqué")
)

// Emetteur émet et valide les jetons.
type Emetteur struct {
	cleAcces     []byte
	cleRefresh   []byte
	dureeAcces   time.Duration
	dureeRefresh time.Duration
	revocations  Revocations
	maintenant   func() time.Time // remplaçable dans les tests
}

// NouvelEmetteur crée un émetteur. Les clés doivent faire au moins 32 octets et différer.
func NouvelEmetteur(cleAcces, cleRefresh []byte, dureeAcces, dureeRefresh time.Duration, r Revocations) (*Emetteur, error) {
	if len(cleAcces) < 32 || len(cleRefresh) < 32 {
		return nil, errors.New("clés JWT trop courtes (minimum 32 octets)")
	}
	if string(cleAcces) == string(cleRefresh) {
		return nil, errors.New("l'access token et le refresh token doivent avoir des clés différentes")
	}
	return &Emetteur{cleAcces, cleRefresh, dureeAcces, dureeRefresh, r, time.Now}, nil
}

// DureeAcces retourne la durée de vie de l'access token (expire_dans).
func (e *Emetteur) DureeAcces() time.Duration { return e.dureeAcces }

// DureeRefresh retourne la durée de vie du refresh token.
func (e *Emetteur) DureeRefresh() time.Duration { return e.dureeRefresh }

// Paire est le résultat d'un /login.
type Paire struct {
	Acces   string
	Refresh string
	SID     string
}

// EmettrePaire crée une nouvelle connexion (nouveau sid) : access token et refresh token.
func (e *Emetteur) EmettrePaire(joueur uuid.UUID) (Paire, error) {
	sid := uuid.NewString()
	acces, err := e.signer(joueur, sid, e.dureeAcces, e.cleAcces)
	if err != nil {
		return Paire{}, err
	}
	refresh, err := e.signer(joueur, sid, e.dureeRefresh, e.cleRefresh)
	if err != nil {
		return Paire{}, err
	}
	return Paire{acces, refresh, sid}, nil
}

// EmettreAcces crée un nouvel access token pour une connexion existante (/refresh).
func (e *Emetteur) EmettreAcces(joueur uuid.UUID, sid string) (string, error) {
	return e.signer(joueur, sid, e.dureeAcces, e.cleAcces)
}

func (e *Emetteur) signer(joueur uuid.UUID, sid string, duree time.Duration, cle []byte) (string, error) {
	now := e.maintenant()
	c := Claims{
		SID: sid,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   joueur.String(),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(duree)),
			ID:        uuid.NewString(),
		},
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(cle)
}

// ValiderAcces valide un access token (API et LoginRequest UDP).
func (e *Emetteur) ValiderAcces(ctx context.Context, jeton string) (*Claims, error) {
	return e.valider(ctx, jeton, e.cleAcces)
}

// ValiderRefresh valide un refresh token (/refresh).
func (e *Emetteur) ValiderRefresh(ctx context.Context, jeton string) (*Claims, error) {
	return e.valider(ctx, jeton, e.cleRefresh)
}

func (e *Emetteur) valider(ctx context.Context, jeton string, cle []byte) (*Claims, error) {
	c := &Claims{}
	_, err := jwt.ParseWithClaims(jeton, c,
		func(*jwt.Token) (any, error) { return cle, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), // algorithme imposé
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithTimeFunc(e.maintenant),
	)
	if err != nil {
		return nil, fmt.Errorf("%w : %v", ErrJetonInvalide, err)
	}
	if c.ID == "" || c.IssuedAt == nil || c.SID == "" {
		return nil, fmt.Errorf("%w : claims jti, iat ou sid manquantes", ErrJetonInvalide)
	}
	if _, err := uuid.Parse(c.Subject); err != nil {
		return nil, fmt.Errorf("%w : sub n'est pas un UUID", ErrJetonInvalide)
	}
	revoque, err := e.revocations.EstRevoque(ctx, c.ID, c.SID)
	if err != nil {
		return nil, fmt.Errorf("vérification de la révocation : %w", err)
	}
	if revoque {
		return nil, ErrJetonRevoque
	}
	return c, nil
}
