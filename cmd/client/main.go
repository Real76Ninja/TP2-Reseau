// Commande client : fait le pont entre l'interface Avalonia (WebSocket locale, JSON) et le
// serveur (API HTTPS et UDP). Le chemin du fichier de configuration est passé en argument.
//
//	client <config.json>
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"tp2echecs/internal/client/config"
	"tp2echecs/internal/client/pont"
	"tp2echecs/internal/client/ws"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage : client <fichier de configuration>")
		os.Exit(2)
	}
	if err := executer(os.Args[1]); err != nil {
		slog.Error("arrêt du client", "erreur", err)
		os.Exit(1)
	}
}

func executer(chemin string) error {
	cfg, err := config.Charger(chemin)
	if err != nil {
		return err
	}
	ctx, arreter := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer arreter()

	jeton, err := ws.GenererJeton(cfg.CheminJeton())
	if err != nil {
		return err
	}
	defer os.Remove(cfg.CheminJeton())

	p, err := pont.Nouveau(cfg)
	if err != nil {
		return err
	}
	defer p.Fermer()

	slog.Info("client prêt", "utilisateur", cfg.NomUtilisateur(), "serveur", cfg.Serveur,
		"udp", cfg.PortUDP, "https", cfg.PortHTTPS, "jeton", cfg.CheminJeton())
	return ws.Nouveau(cfg.PortWebSocket, jeton, cfg.OriginesAutorisees, p).Ecouter(ctx)
}
