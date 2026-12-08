package relais

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"tp2echecs/internal/protocole"
)

var secret = bytes.Repeat([]byte{0x42}, 32)

// localTest simule le serveur UDP d'un pod : il détient les sessions de certains joueurs.
type localTest struct {
	mu       sync.Mutex
	sessions map[uuid.UUID]bool
	recus    []string
	fermees  []uuid.UUID
}

func (l *localTest) Envoyer(j uuid.UUID, m *protocole.Message) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.sessions[j] {
		return false
	}
	coup, _ := m.String(protocole.ChampCoup)
	l.recus = append(l.recus, coup)
	return true
}

func (l *localTest) FermerSessionDe(j uuid.UUID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fermees = append(l.fermees, j)
}

func (l *localTest) etat() ([]string, []uuid.UUID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.recus...), append([]uuid.UUID(nil), l.fermees...)
}

func evenement(coup string) *protocole.Message {
	return protocole.Nouveau(protocole.TypeEvenement).
		AjouterByte(protocole.ChampTypeEvenement, 1).
		AjouterString(protocole.ChampCoup, coup)
}

func TestAllerRetour(t *testing.T) {
	r := Nouveau(Options{Hote: "x", Secret: secret, Local: &localTest{}})
	j := uuid.New()
	d, err := r.construire(genreEvenement, j, evenement("e2e4"))
	if err != nil {
		t.Fatal(err)
	}
	genre, instance, joueur, m, err := r.verifier(d)
	if err != nil || genre != genreEvenement || instance != r.instance || joueur != j {
		t.Fatalf("verifier : %v %v %v", genre, joueur, err)
	}
	if coup, _ := m.String(protocole.ChampCoup); coup != "e2e4" || m.Type != protocole.TypeEvenement {
		t.Fatalf("message : %v", m)
	}
}

func TestRejets(t *testing.T) {
	r := Nouveau(Options{Hote: "x", Secret: secret, Local: &localTest{}})
	j := uuid.New()

	cas := []struct {
		nom      string
		preparer func() []byte
		attendu  error
	}{
		{"octet modifié", func() []byte {
			d, _ := r.construire(genreEvenement, j, evenement("e2e4"))
			d[30] ^= 1
			return d
		}, ErrHMAC},
		{"mauvaise clé", func() []byte {
			autre := Nouveau(Options{Hote: "x", Secret: bytes.Repeat([]byte{1}, 32), Local: &localTest{}})
			d, _ := autre.construire(genreEvenement, j, evenement("e2e4"))
			return d
		}, ErrHMAC},
		{"trop court", func() []byte { return make([]byte, 20) }, ErrTaille},
		{"vieux de 11 s", func() []byte {
			r.maintenant = func() time.Time { return time.Now().Add(-11 * time.Second) }
			defer func() { r.maintenant = time.Now }()
			d, _ := r.construire(genreEvenement, j, evenement("e2e4"))
			return d
		}, ErrPerime},
		{"daté de 11 s dans le futur", func() []byte {
			r.maintenant = func() time.Time { return time.Now().Add(11 * time.Second) }
			defer func() { r.maintenant = time.Now }()
			d, _ := r.construire(genreEvenement, j, evenement("e2e4"))
			return d
		}, ErrPerime},
	}
	for _, c := range cas {
		if _, _, _, _, err := r.verifier(c.preparer()); !errors.Is(err, c.attendu) {
			t.Errorf("%s : %v, attendu %v", c.nom, err, c.attendu)
		}
	}

	// Rejeu : le même datagramme, valide la première fois, est refusé la seconde.
	d, _ := r.construire(genreEvenement, j, evenement("e2e4"))
	if _, _, _, _, err := r.verifier(d); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := r.verifier(d); !errors.Is(err, ErrRejeu) {
		t.Fatalf("rejeu : %v", err)
	}
}

// Deux pods sur la boucle locale : A livre à un joueur dont la session est sur B.
func TestDeuxPods(t *testing.T) {
	ctx, annuler := context.WithCancel(context.Background())
	defer annuler()

	joueurB := uuid.New()
	localA := &localTest{sessions: map[uuid.UUID]bool{}}
	localB := &localTest{sessions: map[uuid.UUID]bool{joueurB: true}}
	a := Nouveau(Options{Hote: "essai", Secret: secret, Local: localA})
	b := Nouveau(Options{Hote: "essai", Secret: secret, Local: localB})
	for _, r := range []*Relais{a, b} {
		if err := r.Ouvrir(); err != nil {
			t.Fatal(err)
		}
	}
	pods := []string{
		fmt.Sprintf("127.0.0.1:%d", a.AdresseLocale().Port),
		fmt.Sprintf("127.0.0.1:%d", b.AdresseLocale().Port),
	}
	for _, r := range []*Relais{a, b} {
		r.Resoudre = func(context.Context) ([]string, error) { return pods, nil }
		go r.Servir(ctx)
	}

	// Plusieurs événements : un seul expéditeur, ils arrivent dans l'ordre.
	coups := []string{"e2e4", "e7e5", "g1f3", "b8c6", "f1b5"}
	for _, c := range coups {
		a.Livrer(joueurB, evenement(c))
	}
	attendre(t, func() bool { r, _ := localB.etat(); return len(r) == len(coups) })
	recus, _ := localB.etat()
	for i := range coups {
		if recus[i] != coups[i] {
			t.Fatalf("ordre : %v", recus)
		}
	}
	if r, _ := localA.etat(); len(r) != 0 {
		t.Fatalf("A n'a pas la session : %v", r)
	}

	// Nouvelle session de joueurB sur A : B ferme l'ancienne, A (l'émetteur) ne ferme rien.
	a.SessionOuverte(joueurB)
	attendre(t, func() bool { _, f := localB.etat(); return len(f) == 1 && f[0] == joueurB })
	time.Sleep(100 * time.Millisecond)
	if _, f := localA.etat(); len(f) != 0 {
		t.Fatalf("A a fermé sa propre session : %v", f)
	}
}

// Sans HOTE_RELAIS (un seul pod) : livraison locale seulement, aucun port ouvert.
func TestSansRelais(t *testing.T) {
	j := uuid.New()
	l := &localTest{sessions: map[uuid.UUID]bool{j: true}}
	r := Nouveau(Options{Secret: secret, Local: l})
	if err := r.Ouvrir(); err != nil || r.AdresseLocale() != nil {
		t.Fatal("aucun port ne devrait être ouvert")
	}
	r.Livrer(j, evenement("d2d4"))
	r.Livrer(uuid.New(), evenement("c2c4")) // absent : rien
	r.SessionOuverte(j)
	if recus, _ := l.etat(); len(recus) != 1 || recus[0] != "d2d4" {
		t.Fatalf("reçus : %v", recus)
	}
	if len(r.file) != 0 {
		t.Fatal("rien ne devrait être mis en file")
	}
}

func attendre(t *testing.T, cond func() bool) {
	t.Helper()
	limite := time.Now().Add(3 * time.Second)
	for time.Now().Before(limite) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("délai dépassé")
}
