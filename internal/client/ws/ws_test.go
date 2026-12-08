package ws

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"tp2echecs/internal/client/pont"
)

// pontTest : renvoie chaque demande reçue en écho.
type pontTest struct {
	mu     sync.Mutex
	sortie func(pont.Message)
	recues []pont.Demande
}

func (p *pontTest) Recevoir(d pont.Demande) {
	p.mu.Lock()
	p.recues = append(p.recues, d)
	s := p.sortie
	p.mu.Unlock()
	if s != nil {
		s(pont.Message{"type": "echo", "demande": d.Type})
	}
}

func (p *pontTest) BrancherInterface(s func(pont.Message)) {
	p.mu.Lock()
	p.sortie = s
	p.mu.Unlock()
	if s != nil {
		s(pont.Message{"type": "serveur", "connecte": false})
	}
}

func portLibre(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func demarrer(t *testing.T, origines ...string) (*Serveur, *pontTest, string) {
	t.Helper()
	p := &pontTest{}
	s := Nouveau(portLibre(t), "jeton-secret", origines, p)
	ctx, annuler := context.WithCancel(context.Background())
	t.Cleanup(annuler)
	go s.Ecouter(ctx)
	for i := 0; i < 100; i++ {
		if c, err := net.Dial("tcp", s.Adresse()[len("ws://"):len(s.Adresse())-len("/ws")]); err == nil {
			c.Close()
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	return s, p, s.Adresse()
}

func TestJetonValide(t *testing.T) {
	_, p, url := demarrer(t)
	c, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.WriteJSON(map[string]string{"type": "jeton", "valeur": "jeton-secret"})

	var m map[string]any
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := c.ReadJSON(&m); err != nil || m["type"] != "serveur" {
		t.Fatalf("premier message : %v %v", m, err)
	}
	c.WriteJSON(map[string]string{"type": "joueurs"})
	if err := c.ReadJSON(&m); err != nil || m["demande"] != "joueurs" {
		t.Fatalf("écho : %v %v", m, err)
	}
	if len(p.recues) != 1 {
		t.Errorf("%d demandes transmises au pont", len(p.recues))
	}
}

func TestJetonInvalideFerme1008(t *testing.T) {
	_, p, url := demarrer(t)
	for _, premier := range []any{
		map[string]string{"type": "jeton", "valeur": "mauvais"},
		map[string]string{"type": "joueurs"}, // autre chose que le jeton en premier
	} {
		c, _, err := websocket.DefaultDialer.Dial(url, nil)
		if err != nil {
			t.Fatal(err)
		}
		c.WriteJSON(premier)
		c.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _, err = c.ReadMessage()
		var fermeture *websocket.CloseError
		if !errors.As(err, &fermeture) || fermeture.Code != websocket.ClosePolicyViolation {
			t.Errorf("%v : fermeture %v, 1008 attendu", premier, err)
		}
		c.Close()
	}
	if len(p.recues) != 0 {
		t.Error("une demande non authentifiée a été transmise au pont")
	}
}

func TestOrigine(t *testing.T) {
	_, _, url := demarrer(t, "http://localhost:5173")

	// Origine non autorisée : refusée avant même l'ouverture.
	_, rep, err := websocket.DefaultDialer.Dial(url, http.Header{"Origin": {"https://site-malveillant.example"}})
	if err == nil || rep == nil || rep.StatusCode != http.StatusForbidden {
		t.Errorf("origine malveillante : %v", err)
	}
	// Origine autorisée : acceptée.
	c, _, err := websocket.DefaultDialer.Dial(url, http.Header{"Origin": {"http://localhost:5173"}})
	if err != nil {
		t.Errorf("origine autorisée refusée : %v", err)
	} else {
		c.Close()
	}
	// Sans Origin (application native) : acceptée.
	c, _, err = websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Errorf("sans Origin : %v", err)
	} else {
		c.Close()
	}
}

func TestEcouteLocaleSeulement(t *testing.T) {
	s, _, _ := demarrer(t)
	// Une adresse non locale de la machine ne doit pas joindre la WebSocket.
	adresses, _ := net.InterfaceAddrs()
	for _, a := range adresses {
		ip, _, _ := net.ParseCIDR(a.String())
		if ip == nil || ip.IsLoopback() || ip.To4() == nil {
			continue
		}
		c, err := net.DialTimeout("tcp", net.JoinHostPort(ip.String(), itoa(s.port)), 300*time.Millisecond)
		if err == nil {
			c.Close()
			t.Fatalf("WebSocket joignable par %s", ip)
		}
	}
}

func itoa(n int) string { return (&net.TCPAddr{Port: n}).String()[1:] }

func TestPingDuServeur(t *testing.T) {
	_, _, url := demarrer(t)
	c, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.WriteJSON(map[string]string{"type": "jeton", "valeur": "jeton-secret"})
	recu := make(chan struct{}, 1)
	c.SetPingHandler(func(string) error {
		select {
		case recu <- struct{}{}:
		default:
		}
		return nil
	})
	go func() {
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	}()
	select {
	case <-recu:
	case <-time.After(IntervallePing + 5*time.Second):
		t.Fatal("aucun ping reçu")
	}
}

func TestFichierJeton(t *testing.T) {
	chemin := filepath.Join(t.TempDir(), "jeton.txt")
	j, err := GenererJeton(chemin)
	if err != nil {
		t.Fatal(err)
	}
	contenu, _ := os.ReadFile(chemin)
	if string(contenu) != j || len(j) != 64 {
		t.Fatalf("jeton : %q (%d caractères)", j, len(j))
	}
	j2, _ := GenererJeton(chemin)
	if j2 == j {
		t.Error("deux jetons identiques")
	}
}
