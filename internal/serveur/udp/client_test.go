package udp

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"tp2echecs/internal/client/session"
	"tp2echecs/internal/protocole"
)

// mandataire relaie les datagrammes entre le client et le serveur et peut en perdre, dans un sens
// ou dans l'autre, pour éprouver les renvois.
type mandataire struct {
	conn    *net.UDPConn // côté client
	serveur *net.UDPConn // côté serveur

	mu           sync.Mutex
	client       *net.UDPAddr
	perdreVers   int  // prochains datagrammes client → serveur à perdre
	perdreRetour int  // prochains datagrammes serveur → client à perdre
	toutPerdre   bool // plus rien ne passe vers le serveur
	versServeur  int  // datagrammes reçus du client
}

func nouveauMandataire(t *testing.T, adresseServeur string) *mandataire {
	t.Helper()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	raddr, _ := net.ResolveUDPAddr("udp", adresseServeur)
	srv, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		t.Fatal(err)
	}
	m := &mandataire{conn: conn, serveur: srv}
	t.Cleanup(func() { conn.Close(); srv.Close() })

	go func() { // client → serveur
		tampon := make([]byte, 2048)
		for {
			n, de, err := conn.ReadFromUDP(tampon)
			if err != nil {
				return
			}
			m.mu.Lock()
			m.client = de
			m.versServeur++
			perdre := m.toutPerdre || m.perdreVers > 0
			if m.perdreVers > 0 {
				m.perdreVers--
			}
			m.mu.Unlock()
			if !perdre {
				srv.Write(tampon[:n])
			}
		}
	}()
	go func() { // serveur → client
		tampon := make([]byte, 2048)
		for {
			n, err := srv.Read(tampon)
			if err != nil {
				return
			}
			m.mu.Lock()
			client := m.client
			perdre := m.perdreRetour > 0
			if perdre {
				m.perdreRetour--
			}
			m.mu.Unlock()
			if !perdre && client != nil {
				conn.WriteToUDP(tampon[:n], client)
			}
		}
	}()
	return m
}

func (m *mandataire) regler(f func(*mandataire)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f(m)
}

func (m *mandataire) recus() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.versServeur
}

// Côté client : renvoi après 1 s avec le même numéro, réponse perdue rattrapée par le renvoi du
// serveur, session perdue après trois essais sans réponse.
func TestClientRenvoisEtSessionPerdue(t *testing.T) {
	b := nouveauBanc(t, 30*time.Second)
	m := nouveauMandataire(t, b.adresse)

	s, err := session.Ouvrir(context.Background(), m.conn.LocalAddr().String(), &b.cle.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Fermer()
	if r, err := s.Requete(context.Background(), loginRequest(b.jeton())); err != nil {
		t.Fatal(err)
	} else if code, _ := r.Byte(protocole.ChampCode); code != protocole.CodeSucces {
		t.Fatalf("login : code %d", code)
	}
	ping := func() *protocole.Message { return protocole.Nouveau(protocole.TypePing) }

	// 1. La requête se perd : le client la renvoie après 1 s et obtient sa réponse.
	m.regler(func(m *mandataire) { m.perdreVers = 1 })
	avant, debut := m.recus(), time.Now()
	if _, err := s.Requete(context.Background(), ping()); err != nil {
		t.Fatalf("renvoi de la requête : %v", err)
	}
	if d := time.Since(debut); d < session.DelaiRenvoi || d > 2*session.DelaiRenvoi {
		t.Fatalf("réponse après %v, attendu un renvoi après 1 s", d)
	}
	if n := m.recus() - avant; n != 2 {
		t.Fatalf("%d envois, attendu 2 (original et renvoi)", n)
	}

	// 2. La réponse se perd : le renvoi (même numéro) fait renvoyer au serveur sa dernière réponse.
	m.regler(func(m *mandataire) { m.perdreRetour = 1 })
	debut = time.Now()
	r, err := s.Requete(context.Background(), ping())
	if err != nil {
		t.Fatalf("réponse perdue : %v", err)
	}
	if r.Type != protocole.TypePong || time.Since(debut) < session.DelaiRenvoi {
		t.Fatalf("réponse %s après %v", protocole.NomType(r.Type), time.Since(debut))
	}

	// 3. Plus rien ne passe : trois essais, puis la session est perdue.
	m.regler(func(m *mandataire) { m.toutPerdre = true })
	avant, debut = m.recus(), time.Now()
	if _, err := s.Requete(context.Background(), ping()); !errors.Is(err, session.ErrSessionPerdue) {
		t.Fatalf("attendu ErrSessionPerdue, reçu %v", err)
	}
	if n := m.recus() - avant; n != session.Essais {
		t.Fatalf("%d essais, attendu %d", n, session.Essais)
	}
	if d := time.Since(debut); d < time.Duration(session.Essais)*session.DelaiRenvoi {
		t.Fatalf("session perdue après %v seulement", d)
	}
	select {
	case <-s.Fin():
	default:
		t.Fatal("Fin() devrait être fermé")
	}
	if _, err := s.Requete(context.Background(), ping()); !errors.Is(err, session.ErrSessionPerdue) {
		t.Fatal("une session perdue refuse les requêtes suivantes")
	}
}
