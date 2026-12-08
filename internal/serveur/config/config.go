// Package config lit la configuration du serveur dans les variables d'environnement
// (alimentées par la ConfigMap et les Secrets dans le cluster, par dev/secrets.env en développement).
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// TailleMinSecret est la taille minimale des clés JWT et du secret du relais.
const TailleMinSecret = 32

// Config regroupe tous les réglages du serveur.
type Config struct {
	// Réseau
	PortAPI    int // HTTP (cluster, derrière la Gateway) ou HTTPS (développement)
	PortUDP    int
	PortRelais int
	HoteRelais string // nom du Service headless (serveur-interne)
	NomPod     string // identifiant de ce pod (HOSTNAME)

	// TLS : en développement, l'API sert directement en HTTPS (TLS 1.3 minimal).
	TLS            bool
	TLSCert        string
	TLSCle         string
	ConfianceProxy bool // lire l'adresse du client dans X-Forwarded-For (derrière la Gateway)

	// Base de données
	BDHote        string
	BDPort        int
	BDNom         string
	BDUtilisateur string
	BDMotDePasse  string

	// Secrets
	JWTSecret        []byte
	JWTRefreshSecret []byte
	RelaisSecret     []byte
	ClePriveeFichier string // PEM PKCS#8 de la clé ECDSA permanente

	// Stockfish
	StockfishChemin string

	// Durées
	DureeAcces        time.Duration // access token
	DureeRefresh      time.Duration // refresh token
	ExpirationPartie  time.Duration // suspension après le dernier coup
	ExpirationInvit   time.Duration // invitation en attente
	ExpirationSession time.Duration // session UDP sans message
	IntervalleVerif   time.Duration // vérification périodique des expirations

	// Origines autorisées (documentées dans la ConfigMap ; utilisées par le client)
	Origines []string
}

// Charger lit la configuration et refuse de démarrer si un secret est absent ou trop court.
func Charger() (*Config, error) {
	var erreurs []error
	l := lecteur{erreurs: &erreurs}

	c := &Config{
		PortAPI:    l.entier("PORT_API", 8080),
		PortUDP:    l.entier("PORT_UDP", 8081),
		PortRelais: l.entier("PORT_RELAIS", 9000),
		HoteRelais: hoteRelais(l.texte("HOTE_RELAIS", "serveur-interne")),
		NomPod:     l.texte("HOSTNAME", "local"),

		TLS:            l.booleen("API_TLS", false),
		TLSCert:        l.texte("API_TLS_CERT", ""),
		TLSCle:         l.texte("API_TLS_CLE", ""),
		ConfianceProxy: l.booleen("CONFIANCE_PROXY", false),

		BDHote:        l.texte("DB_HOTE", "127.0.0.1"),
		BDPort:        l.entier("DB_PORT", 3306),
		BDNom:         l.texte("DB_NOM", "echecs"),
		BDUtilisateur: l.texte("DB_UTILISATEUR", "echecs"),
		BDMotDePasse:  os.Getenv("DB_PASSWORD"),

		JWTSecret:        []byte(os.Getenv("JWT_SECRET")),
		JWTRefreshSecret: []byte(os.Getenv("JWT_REFRESH_SECRET")),
		RelaisSecret:     []byte(os.Getenv("RELAIS_SECRET")),
		ClePriveeFichier: l.texte("CLE_PRIVEE_FICHIER", "dev/serveur.key"),

		StockfishChemin: l.texte("STOCKFISH_CHEMIN", "stockfish"),

		DureeAcces:        l.duree("DUREE_ACCES", 15*time.Minute),
		DureeRefresh:      l.duree("DUREE_REFRESH", 7*24*time.Hour),
		ExpirationPartie:  l.duree("EXPIRATION_PARTIE", 10*time.Minute),
		ExpirationInvit:   l.duree("EXPIRATION_INVITATION", 2*time.Minute),
		ExpirationSession: l.duree("EXPIRATION_SESSION", 30*time.Second),
		IntervalleVerif:   l.duree("INTERVALLE_VERIFICATION", time.Minute),

		Origines: l.liste("ORIGINES_AUTORISEES"),
	}

	for nom, s := range map[string][]byte{
		"JWT_SECRET":         c.JWTSecret,
		"JWT_REFRESH_SECRET": c.JWTRefreshSecret,
		"RELAIS_SECRET":      c.RelaisSecret,
	} {
		if len(s) < TailleMinSecret {
			erreurs = append(erreurs, fmt.Errorf("%s absent ou trop court (%d octets, minimum %d)", nom, len(s), TailleMinSecret))
		}
	}
	if len(c.JWTSecret) > 0 && string(c.JWTSecret) == string(c.JWTRefreshSecret) {
		erreurs = append(erreurs, errors.New("JWT_SECRET et JWT_REFRESH_SECRET doivent être différents"))
	}
	if c.BDMotDePasse == "" {
		erreurs = append(erreurs, errors.New("DB_PASSWORD absent"))
	}
	if c.TLS && (c.TLSCert == "" || c.TLSCle == "") {
		erreurs = append(erreurs, errors.New("API_TLS=true exige API_TLS_CERT et API_TLS_CLE"))
	}
	if len(erreurs) > 0 {
		return nil, errors.Join(erreurs...)
	}
	return c, nil
}

// DSN retourne la chaîne de connexion MariaDB (heures en UTC).
func (c *Config) DSN() string {
	return fmt.Sprintf("%s:%s@tcp(%s:%d)/%s?parseTime=true&loc=UTC&timeout=5s&clientFoundRows=true",
		c.BDUtilisateur, c.BDMotDePasse, c.BDHote, c.BDPort, c.BDNom)
}

type lecteur struct{ erreurs *[]error }

// hoteRelais : « aucun » désactive le relais (un seul serveur, en développement ; PowerShell ne
// sait pas définir une variable d'environnement vide).
func hoteRelais(v string) string {
	if strings.EqualFold(v, "aucun") {
		return ""
	}
	return v
}

func (l lecteur) texte(nom, defaut string) string {
	if v := strings.TrimSpace(os.Getenv(nom)); v != "" {
		return v
	}
	return defaut
}

func (l lecteur) entier(nom string, defaut int) int {
	v := os.Getenv(nom)
	if v == "" {
		return defaut
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 || n > 65535 {
		*l.erreurs = append(*l.erreurs, fmt.Errorf("%s invalide : %q", nom, v))
	}
	return n
}

func (l lecteur) booleen(nom string, defaut bool) bool {
	v := os.Getenv(nom)
	if v == "" {
		return defaut
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		*l.erreurs = append(*l.erreurs, fmt.Errorf("%s invalide : %q", nom, v))
	}
	return b
}

func (l lecteur) duree(nom string, defaut time.Duration) time.Duration {
	v := os.Getenv(nom)
	if v == "" {
		return defaut
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		*l.erreurs = append(*l.erreurs, fmt.Errorf("%s invalide : %q (ex. 30s, 10m)", nom, v))
	}
	return d
}

func (l lecteur) liste(nom string) []string {
	var r []string
	for _, s := range strings.Split(os.Getenv(nom), ",") {
		if s = strings.TrimSpace(s); s != "" {
			r = append(r, s)
		}
	}
	return r
}
