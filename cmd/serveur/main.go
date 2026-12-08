// Commande serveur : API HTTP (port 8080 dans le cluster, HTTPS en développement),
// sessions UDP (port 8081), relais entre pods (port 9000) et règles du jeu avec Stockfish.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"tp2echecs/internal/chiffrement"
	"tp2echecs/internal/serveur/api"
	"tp2echecs/internal/serveur/bd"
	"tp2echecs/internal/serveur/config"
	"tp2echecs/internal/serveur/jetons"
	"tp2echecs/internal/serveur/jeu"
	"tp2echecs/internal/serveur/relais"
	"tp2echecs/internal/serveur/stockfish"
	"tp2echecs/internal/serveur/udp"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, nil)))
	if err := executer(); err != nil {
		slog.Error("arrêt du serveur", "erreur", err)
		os.Exit(1)
	}
}

func executer() error {
	cfg, err := config.Charger()
	if err != nil {
		return fmt.Errorf("configuration : %w", err) // refuse de démarrer sans secrets valides
	}

	ctx, arreter := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer arreter()

	base, err := bd.Ouvrir(ctx, cfg.DSN(), 2*time.Minute)
	if err != nil {
		return err
	}
	defer base.Fermer()
	if err := base.CreerSchema(ctx); err != nil {
		return err
	}

	emetteur, err := jetons.NouvelEmetteur(cfg.JWTSecret, cfg.JWTRefreshSecret, cfg.DureeAcces, cfg.DureeRefresh, base)
	if err != nil {
		return err
	}

	pemCle, err := os.ReadFile(cfg.ClePriveeFichier)
	if err != nil {
		return fmt.Errorf("clé privée du serveur : %w", err)
	}
	clePrivee, err := chiffrement.ChargerClePrivee(pemCle)
	if err != nil {
		return err
	}

	serveurUDP := udp.Nouveau(udp.Options{
		Adresse:           fmt.Sprintf(":%d", cfg.PortUDP),
		ClePrivee:         clePrivee,
		Validateur:        emetteur,
		Depot:             base,
		Pod:               cfg.NomPod,
		ExpirationSession: cfg.ExpirationSession,
	})
	if err := serveurUDP.Ouvrir(); err != nil {
		return fmt.Errorf("UDP : %w", err)
	}

	// Relais entre pods (UDP 9000) : livre les événements aux joueurs dont la session est sur un
	// autre pod, et ferme l'ancienne session d'un joueur qui se reconnecte ailleurs.
	rel := relais.Nouveau(relais.Options{
		Port:   cfg.PortRelais,
		Hote:   cfg.HoteRelais,
		Secret: cfg.RelaisSecret,
		Local:  serveurUDP,
	})
	if err := rel.Ouvrir(); err != nil {
		return fmt.Errorf("relais : %w", err)
	}
	serveurUDP.Relais = rel

	moteur, err := stockfish.Demarrer(cfg.StockfishChemin)
	if err != nil {
		return err
	}
	defer moteur.Fermer()

	gestionnaire := jeu.Nouveau(jeu.Options{
		Depot:            base,
		Moteur:           moteur,
		Livreur:          rel,
		ExpirationPartie: cfg.ExpirationPartie,
		ExpirationInvit:  cfg.ExpirationInvit,
		DureeSession:     cfg.ExpirationSession,
		IntervalleVerif:  cfg.IntervalleVerif,
	})
	serveurUDP.Jeu = gestionnaire
	go gestionnaire.Surveiller(ctx)

	a := api.Nouvelle(api.Options{
		Depot:          base,
		Jetons:         emetteur,
		ConfianceProxy: cfg.ConfianceProxy,
		DureeSession:   cfg.ExpirationSession,
		UDPPret:        serveurUDP.Pret,
	})
	srv := api.NouveauServeurHTTP(fmt.Sprintf(":%d", cfg.PortAPI), a.Routes(), cfg.TLS)

	go nettoyerPeriodiquement(ctx, base)

	erreurs := make(chan error, 3)
	go func() {
		if err := rel.Servir(ctx); err != nil {
			erreurs <- err
		}
	}()
	go func() {
		if err := serveurUDP.Servir(ctx); err != nil {
			erreurs <- err
		}
	}()
	go func() {
		slog.Info("API à l'écoute", "port", cfg.PortAPI, "tls", cfg.TLS, "pod", cfg.NomPod)
		var err error
		if cfg.TLS {
			err = srv.ListenAndServeTLS(cfg.TLSCert, cfg.TLSCle)
		} else {
			err = srv.ListenAndServe()
		}
		if !errors.Is(err, http.ErrServerClosed) {
			erreurs <- err
		}
	}()

	select {
	case err := <-erreurs:
		return err
	case <-ctx.Done():
	}
	slog.Info("arrêt demandé")
	ctxArret, annuler := context.WithTimeout(context.Background(), 10*time.Second)
	defer annuler()
	return srv.Shutdown(ctxArret)
}

// nettoyerPeriodiquement supprime les révocations, essais et compteurs périmés.
func nettoyerPeriodiquement(ctx context.Context, base *bd.BD) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := base.Nettoyer(ctx); err != nil {
				slog.Warn("nettoyage", "erreur", err)
			}
		}
	}
}
