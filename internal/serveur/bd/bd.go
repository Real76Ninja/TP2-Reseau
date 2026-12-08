// Package bd regroupe l'accès à MariaDB : schéma (créé au démarrage, idempotent) et requêtes,
// toujours paramétrées. C'est l'état partagé entre les pods : comptes, révocations, limitation
// des essais, joueurs connectés et parties.
package bd

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/go-sql-driver/mysql"
)

// Erreurs métier.
var (
	ErrIntrouvable = errors.New("introuvable")
	ErrDoublon     = errors.New("existe déjà")
)

// BD enveloppe la connexion partagée.
type BD struct {
	db *sql.DB
}

// Ouvrir se connecte à MariaDB en réessayant pendant attente (la base peut démarrer après le pod).
func Ouvrir(ctx context.Context, dsn string, attente time.Duration) (*BD, error) {
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(5 * time.Minute)

	fin := time.Now().Add(attente)
	for {
		ctxPing, annuler := context.WithTimeout(ctx, 3*time.Second)
		err = db.PingContext(ctxPing)
		annuler()
		if err == nil {
			return &BD{db: db}, nil
		}
		if time.Now().After(fin) {
			db.Close()
			return nil, fmt.Errorf("base de données injoignable : %w", err)
		}
		slog.Info("base de données pas encore prête, nouvel essai", "erreur", err)
		select {
		case <-ctx.Done():
			db.Close()
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// Fermer ferme la connexion.
func (b *BD) Fermer() error { return b.db.Close() }

// Ping vérifie que la base répond (sonde /readyz).
func (b *BD) Ping(ctx context.Context) error { return b.db.PingContext(ctx) }

// schema : CREATE TABLE IF NOT EXISTS, que deux pods peuvent exécuter en même temps.
var schema = []string{
	`CREATE TABLE IF NOT EXISTS joueurs (
		uuid         BINARY(16)  NOT NULL PRIMARY KEY,
		utilisateur  VARCHAR(64) NOT NULL UNIQUE,
		mot_de_passe CHAR(60)    NOT NULL,
		cree_le      DATETIME    NOT NULL
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,

	// Jetons révoqués par /logout : jti de l'access token et sid de la connexion
	// (le sid révoque aussi le refresh token issu du même /login).
	`CREATE TABLE IF NOT EXISTS revocations (
		id         VARCHAR(64) NOT NULL PRIMARY KEY,
		expiration DATETIME    NOT NULL,
		INDEX (expiration)
	) ENGINE=InnoDB`,

	// Échecs de /login, par nom (« nom:... ») et par adresse (« ip:... »).
	`CREATE TABLE IF NOT EXISTS essais_login (
		cle         VARCHAR(128) NOT NULL PRIMARY KEY,
		echecs      INT          NOT NULL,
		bloque_jusqu DATETIME(3) NULL,
		maj         DATETIME     NOT NULL
	) ENGINE=InnoDB`,

	// Compteurs à fenêtre fixe pour limiter le débit (GET /joueurs, inscription).
	`CREATE TABLE IF NOT EXISTS compteurs (
		cle     VARCHAR(128) NOT NULL PRIMARY KEY,
		debut   DATETIME     NOT NULL,
		nombre  INT          NOT NULL
	) ENGINE=InnoDB`,

	// Joueurs dont la session UDP est active, et le pod qui la détient.
	`CREATE TABLE IF NOT EXISTS connectes (
		joueur        BINARY(16)   NOT NULL PRIMARY KEY,
		pod           VARCHAR(255) NOT NULL,
		statut        TINYINT      NOT NULL,
		dernier_signe DATETIME(3)  NOT NULL,
		INDEX (dernier_signe)
	) ENGINE=InnoDB`,

	// Parties. joueur2 = NULL en solitaire (Stockfish). couleur1 = couleur de joueur1,
	// NULL tant qu'une invitation n'est pas acceptée. invite = joueur qui doit répondre à
	// l'invitation en attente (nouvelle partie ou reprise). etat : en_attente, en_cours,
	// suspendue, terminee. coups : UCI séparés par des espaces. positions : clés de
	// répétition (4 premiers champs FEN) séparées par « | ».
	`CREATE TABLE IF NOT EXISTS parties (
		uuid        BINARY(16)   NOT NULL PRIMARY KEY,
		mode        TINYINT      NOT NULL,
		joueur1     BINARY(16)   NOT NULL,
		joueur2     BINARY(16)   NULL,
		couleur1    TINYINT      NULL,
		niveau      TINYINT      NOT NULL DEFAULT 2,
		fen         VARCHAR(100) NOT NULL,
		coups       TEXT         NOT NULL,
		positions   MEDIUMTEXT   NOT NULL,
		demi_coups  INT          NOT NULL DEFAULT 0,
		etat        VARCHAR(16)  NOT NULL,
		resultat    TINYINT      NULL,
		nulle_par   BINARY(16)   NULL,
		invite      BINARY(16)   NULL,
		expiration  DATETIME(3)  NOT NULL,
		mise_a_jour DATETIME(3)  NOT NULL,
		INDEX (etat, expiration),
		INDEX (joueur1),
		INDEX (joueur2)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
}

// CreerSchema crée les tables qui n'existent pas encore.
func (b *BD) CreerSchema(ctx context.Context) error {
	for _, q := range schema {
		if _, err := b.db.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("création du schéma : %w", err)
		}
	}
	return nil
}

// estDoublon reconnaît la violation d'une contrainte UNIQUE (erreur MySQL 1062).
func estDoublon(err error) bool {
	var e *mysql.MySQLError
	return errors.As(err, &e) && e.Number == 1062
}
