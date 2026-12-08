// Package config lit et réécrit la configuration du client (fichier JSON dont le chemin est
// passé en argument au démarrage).
package config

import (
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"tp2echecs/internal/chiffrement"
)

// Config est le contenu du fichier.
type Config struct {
	Serveur            string   `json:"serveur"`              // 127.0.0.1
	PortUDP            int      `json:"port_udp"`             // 8081 (cluster)
	PortHTTPS          int      `json:"port_https"`           // 443 (Gateway)
	ClePubliqueServeur string   `json:"cle_publique_serveur"` // PEM « PUBLIC KEY » (ECDSA P-256)
	CertificatGateway  string   `json:"certificat_gateway"`   // PEM du certificat auto-signé
	PortWebSocket      int      `json:"port_websocket"`       // WebSocket locale de l'interface
	FichierJeton       string   `json:"fichier_jeton"`        // jeton local lu par l'interface
	OriginesAutorisees []string `json:"origines_autorisees"`  // en-tête Origin permis
	Utilisateur        string   `json:"utilisateur"`          // nom reçu à l'inscription

	chemin string
	mu     sync.Mutex
}

// Charger lit le fichier et vérifie les champs.
func Charger(chemin string) (*Config, error) {
	donnees, err := os.ReadFile(chemin)
	if err != nil {
		return nil, err
	}
	c := &Config{}
	if err := json.Unmarshal(donnees, c); err != nil {
		return nil, fmt.Errorf("%s : JSON invalide : %w", chemin, err)
	}
	c.chemin = chemin
	if c.Serveur == "" || c.PortUDP <= 0 || c.PortHTTPS <= 0 || c.PortWebSocket <= 0 {
		return nil, errors.New("configuration : serveur, port_udp, port_https et port_websocket sont obligatoires")
	}
	if c.FichierJeton == "" {
		return nil, errors.New("configuration : fichier_jeton est obligatoire")
	}
	if _, err := c.ClePublique(); err != nil {
		return nil, err
	}
	if _, err := c.PoolCertificats(); err != nil {
		return nil, err
	}
	return c, nil
}

// ClePublique retourne la clé publique ECDSA permanente du serveur.
func (c *Config) ClePublique() (*ecdsa.PublicKey, error) {
	return chiffrement.ChargerClePublique([]byte(c.ClePubliqueServeur))
}

// PoolCertificats contient seulement le certificat de la Gateway : le client ne fait confiance
// qu'à ce certificat précis (RootCAs), jamais à InsecureSkipVerify.
func (c *Config) PoolCertificats() (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(c.CertificatGateway)) {
		return nil, errors.New("configuration : certificat_gateway invalide")
	}
	return pool, nil
}

// CheminJeton retourne le chemin du fichier de jeton local (relatif au fichier de configuration).
func (c *Config) CheminJeton() string {
	if filepath.IsAbs(c.FichierJeton) {
		return c.FichierJeton
	}
	return filepath.Join(filepath.Dir(c.chemin), c.FichierJeton)
}

// AdresseUDP retourne serveur:port_udp.
func (c *Config) AdresseUDP() string { return fmt.Sprintf("%s:%d", c.Serveur, c.PortUDP) }

// URLAPI retourne https://serveur:port_https.
func (c *Config) URLAPI() string { return fmt.Sprintf("https://%s:%d", c.Serveur, c.PortHTTPS) }

// NomUtilisateur retourne le nom enregistré.
func (c *Config) NomUtilisateur() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Utilisateur
}

// EnregistrerUtilisateur écrit le nom reçu à l'inscription dans le fichier : le joueur n'a
// plus qu'à retenir son mot de passe.
func (c *Config) EnregistrerUtilisateur(nom string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Utilisateur = nom
	donnees, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	temp := c.chemin + ".tmp"
	if err := os.WriteFile(temp, append(donnees, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(temp, c.chemin)
}
