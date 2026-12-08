// Package api appelle l'API HTTPS du serveur. Le client ne fait confiance qu'au certificat
// auto-signé de la Gateway (x509.CertPool passé à RootCAs), jamais à InsecureSkipVerify.
package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Codes de l'interface (table des refus du protocole WebSocket) pour les erreurs de l'API.
const (
	CodeSucces              = 0
	CodeIdentificationRefus = 9  // 401 sur une route protégée
	CodeIdentifiants        = 10 // 401 sur /login
	CodeTropDEssais         = 11 // 429
	CodeDonneeInvalide      = 12 // 400
	CodeInjoignable         = 13 // aucune réponse
)

// Erreur est un échec de l'API, avec son code pour l'interface.
type Erreur struct {
	Code    int
	Statut  int
	Message string
}

func (e *Erreur) Error() string { return e.Message }

// CodeDe retourne le code d'interface d'une erreur (13 si ce n'est pas une erreur de l'API).
func CodeDe(err error) int {
	var e *Erreur
	if errors.As(err, &e) {
		return e.Code
	}
	return CodeInjoignable
}

// Client de l'API.
type Client struct {
	base string
	http *http.Client
}

// Nouveau crée le client. pool ne contient que le certificat de la Gateway.
func Nouveau(base string, pool *x509.CertPool) *Client {
	return &Client{
		base: base,
		http: &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig:     &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
				TLSHandshakeTimeout: 5 * time.Second,
				MaxIdleConns:        4,
				IdleConnTimeout:     60 * time.Second,
			},
		},
	}
}

// Joueur : élément de GET /joueurs.
type Joueur struct {
	UUID        string `json:"uuid"`
	Utilisateur string `json:"utilisateur"`
}

// Partie : élément de GET /parties.
type Partie struct {
	UUID               string `json:"uuid"`
	Mode               string `json:"mode"`
	Adversaire         string `json:"adversaire"`
	AdversaireConnecte bool   `json:"adversaire_connecte"`
	Couleur            string `json:"couleur"`
	Position           string `json:"position"`
	MiseAJour          string `json:"mise_a_jour"`
}

// Connexion : réponse de /login.
type Connexion struct {
	UUID         string `json:"uuid"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpireDans   int    `json:"expire_dans"`
}

// Inscription crée un compte ; le serveur génère le nom d'utilisateur.
func (c *Client) Inscription(ctx context.Context, motDePasse string) (uuid, utilisateur string, err error) {
	var r struct {
		UUID        string `json:"uuid"`
		Utilisateur string `json:"utilisateur"`
	}
	err = c.appel(ctx, "POST", "/inscription", "", map[string]string{"mot_de_passe": motDePasse}, &r, false)
	return r.UUID, r.Utilisateur, err
}

// Login obtient l'access token et le refresh token.
func (c *Client) Login(ctx context.Context, utilisateur, motDePasse string) (Connexion, error) {
	var r Connexion
	err := c.appel(ctx, "POST", "/login", "",
		map[string]string{"utilisateur": utilisateur, "mot_de_passe": motDePasse}, &r, true)
	return r, err
}

// Refresh renouvelle l'access token.
func (c *Client) Refresh(ctx context.Context, refresh string) (acces string, expireDans int, err error) {
	var r struct {
		AccessToken string `json:"access_token"`
		ExpireDans  int    `json:"expire_dans"`
	}
	err = c.appel(ctx, "POST", "/refresh", "", map[string]string{"refresh_token": refresh}, &r, false)
	return r.AccessToken, r.ExpireDans, err
}

// Logout révoque les jetons.
func (c *Client) Logout(ctx context.Context, acces string) error {
	return c.appel(ctx, "POST", "/logout", acces, nil, nil, false)
}

// Joueurs liste les joueurs connectés, actifs et sans partie.
func (c *Client) Joueurs(ctx context.Context, acces string) ([]Joueur, error) {
	r := []Joueur{}
	err := c.appel(ctx, "GET", "/joueurs", acces, nil, &r, false)
	return r, err
}

// Parties liste les parties sauvegardées.
func (c *Client) Parties(ctx context.Context, acces string) ([]Partie, error) {
	r := []Partie{}
	err := c.appel(ctx, "GET", "/parties", acces, nil, &r, false)
	return r, err
}

func (c *Client) appel(ctx context.Context, methode, chemin, jeton string, corps, dest any, estLogin bool) error {
	var lecteur io.Reader
	if corps != nil {
		b, err := json.Marshal(corps)
		if err != nil {
			return err
		}
		lecteur = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, methode, c.base+chemin, lecteur)
	if err != nil {
		return err
	}
	if corps != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if jeton != "" {
		req.Header.Set("Authorization", "Bearer "+jeton)
	}
	rep, err := c.http.Do(req)
	if err != nil {
		return &Erreur{Code: CodeInjoignable, Message: "serveur injoignable : " + err.Error()}
	}
	defer rep.Body.Close()
	donnees, _ := io.ReadAll(io.LimitReader(rep.Body, 1<<20))

	if rep.StatusCode >= 200 && rep.StatusCode < 300 {
		if dest != nil && len(donnees) > 0 {
			if err := json.Unmarshal(donnees, dest); err != nil {
				return &Erreur{Code: CodeInjoignable, Statut: rep.StatusCode, Message: "réponse invalide du serveur"}
			}
		}
		return nil
	}

	var e struct {
		Erreur string `json:"erreur"`
	}
	json.Unmarshal(donnees, &e)
	if e.Erreur == "" {
		e.Erreur = fmt.Sprintf("erreur HTTP %d", rep.StatusCode)
	}
	code := CodeInjoignable
	switch rep.StatusCode {
	case http.StatusBadRequest:
		code = CodeDonneeInvalide
	case http.StatusUnauthorized:
		code = CodeIdentificationRefus
		if estLogin {
			code = CodeIdentifiants
		}
	case http.StatusTooManyRequests:
		code = CodeTropDEssais
	}
	return &Erreur{Code: code, Statut: rep.StatusCode, Message: e.Erreur}
}
