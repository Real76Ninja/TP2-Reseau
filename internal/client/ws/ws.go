// Package ws expose la WebSocket locale de l'interface : ws://127.0.0.1:<port>/ws, sans
// chiffrement, joignable seulement depuis le poste. Le premier message doit être le jeton
// local (écrit dans un fichier lisible par l'utilisateur seulement) ; une seule goroutine écrit
// sur la connexion ; ping périodiques et délai de lecture renouvelé à chaque pong.
package ws

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"tp2echecs/internal/client/pont"
)

// Réglages de la connexion.
const (
	DelaiJeton     = 10 * time.Second // le premier message doit arriver avant ce délai
	DelaiLecture   = 60 * time.Second // renouvelé à chaque pong
	IntervallePing = 20 * time.Second
	DelaiEcriture  = 10 * time.Second
	TailleMaxMsg   = 64 << 10
)

// Pont : ce que la WebSocket utilise du pont.
type Pont interface {
	Recevoir(d pont.Demande)
	BrancherInterface(sortie func(pont.Message))
}

// Serveur de la WebSocket locale.
type Serveur struct {
	port     int
	jeton    string
	origines map[string]bool
	pont     Pont

	mu       sync.Mutex
	courante *connexion
}

// GenererJeton tire 32 octets avec crypto/rand, en hexadécimal, et les écrit dans un fichier
// lisible par l'utilisateur seulement (0600).
func GenererJeton(chemin string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	jeton := hex.EncodeToString(b)
	if err := os.WriteFile(chemin, []byte(jeton), 0o600); err != nil {
		return "", fmt.Errorf("écriture du jeton local : %w", err)
	}
	return jeton, nil
}

// Nouveau crée le serveur.
func Nouveau(port int, jeton string, origines []string, p Pont) *Serveur {
	o := map[string]bool{}
	for _, x := range origines {
		o[x] = true
	}
	return &Serveur{port: port, jeton: jeton, origines: o, pont: p}
}

// verifierOrigine : jamais true sans condition. Sans en-tête Origin (application native comme
// l'interface Avalonia), la connexion est permise ; avec un en-tête Origin (navigateur), il doit
// faire partie des origines autorisées de la configuration.
func (s *Serveur) verifierOrigine(r *http.Request) bool {
	origine := r.Header.Get("Origin")
	if origine == "" {
		return true
	}
	if s.origines[origine] {
		return true
	}
	slog.Warn("WebSocket refusée : origine non autorisée", "origine", origine)
	return false
}

// Ecouter sert la WebSocket sur 127.0.0.1 seulement, jamais sur toutes les interfaces.
func (s *Serveur) Ecouter(ctx context.Context) error {
	ecouteur, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", s.port))
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ws", s.gerer)
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	slog.Info("WebSocket locale à l'écoute", "adresse", "ws://"+ecouteur.Addr().String()+"/ws")
	if err := srv.Serve(ecouteur); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Adresse retourne l'URL de la WebSocket.
func (s *Serveur) Adresse() string { return fmt.Sprintf("ws://127.0.0.1:%d/ws", s.port) }

type connexion struct {
	ws        *websocket.Conn
	sortie    chan pont.Message
	fin       chan struct{}
	finUnique sync.Once
}

func (c *connexion) fermer() {
	c.finUnique.Do(func() { close(c.fin) })
}

func (s *Serveur) gerer(w http.ResponseWriter, r *http.Request) {
	amelioreur := websocket.Upgrader{
		ReadBufferSize:  4096,
		WriteBufferSize: 4096,
		CheckOrigin:     s.verifierOrigine,
	}
	ws, err := amelioreur.Upgrade(w, r, nil)
	if err != nil {
		return // Upgrade a déjà répondu (ex. 403 pour une origine refusée)
	}
	ws.SetReadLimit(TailleMaxMsg)

	// Premier message : le jeton local, comparé en temps constant.
	ws.SetReadDeadline(time.Now().Add(DelaiJeton))
	var d pont.Demande
	if err := ws.ReadJSON(&d); err != nil || d.Type != "jeton" ||
		subtle.ConstantTimeCompare([]byte(d.Valeur), []byte(s.jeton)) != 1 {
		slog.Warn("WebSocket refusée : jeton local invalide", "adresse", r.RemoteAddr)
		ws.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "jeton invalide"),
			time.Now().Add(time.Second))
		ws.Close()
		return
	}

	c := &connexion{ws: ws, sortie: make(chan pont.Message, 128), fin: make(chan struct{})}
	s.mu.Lock()
	ancienne := s.courante
	s.courante = c
	s.mu.Unlock()
	if ancienne != nil { // une seule interface à la fois : la nouvelle remplace l'ancienne
		ancienne.fermer()
	}
	slog.Info("interface connectée")

	go s.ecrire(c)
	s.pont.BrancherInterface(func(m pont.Message) {
		select {
		case c.sortie <- m:
		case <-c.fin:
		default:
			slog.Warn("message perdu : interface trop lente")
		}
	})
	s.lire(c)

	// L'interface a disparu : on libère ses ressources ; la session avec le serveur et la
	// partie en cours continuent.
	c.fermer()
	s.mu.Lock()
	if s.courante == c {
		s.courante = nil
		s.pont.BrancherInterface(nil)
	}
	s.mu.Unlock()
	slog.Info("interface déconnectée")
}

// lire reçoit les demandes ; le délai de lecture est renouvelé à chaque message et à chaque pong.
func (s *Serveur) lire(c *connexion) {
	c.ws.SetReadDeadline(time.Now().Add(DelaiLecture))
	c.ws.SetPongHandler(func(string) error {
		return c.ws.SetReadDeadline(time.Now().Add(DelaiLecture))
	})
	for {
		_, donnees, err := c.ws.ReadMessage()
		if err != nil {
			return
		}
		c.ws.SetReadDeadline(time.Now().Add(DelaiLecture))
		var d pont.Demande
		if err := json.Unmarshal(donnees, &d); err != nil || d.Type == "" {
			select {
			case c.sortie <- pont.Message{"type": "resultat", "demande": "", "succes": false,
				"code": pont.CodeDonneeInvalide, "message": "JSON invalide"}:
			default:
			}
			continue
		}
		if d.Type == "jeton" {
			continue // déjà authentifiée
		}
		s.pont.Recevoir(d)
	}
}

// ecrire est la seule goroutine qui écrit sur la connexion : messages et ping périodiques.
func (s *Serveur) ecrire(c *connexion) {
	ping := time.NewTicker(IntervallePing)
	defer func() {
		ping.Stop()
		c.ws.Close()
	}()
	for {
		select {
		case <-c.fin:
			c.ws.SetWriteDeadline(time.Now().Add(time.Second))
			c.ws.WriteMessage(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
			return
		case m := <-c.sortie:
			c.ws.SetWriteDeadline(time.Now().Add(DelaiEcriture))
			if err := c.ws.WriteJSON(m); err != nil {
				c.fermer()
				return
			}
		case <-ping.C:
			c.ws.SetWriteDeadline(time.Now().Add(DelaiEcriture))
			if err := c.ws.WriteMessage(websocket.PingMessage, nil); err != nil {
				c.fermer()
				return
			}
		}
	}
}
