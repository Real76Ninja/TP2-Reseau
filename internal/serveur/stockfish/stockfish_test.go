package stockfish

import (
	"context"
	"testing"
)

func moteurDeTest(t *testing.T) *Moteur {
	t.Helper()
	m, err := Demarrer(CheminStockfish())
	if err != nil {
		t.Skipf("Stockfish indisponible : %v", err)
	}
	t.Cleanup(m.Fermer)
	return m
}

const depart = "rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1"

func TestCoupsLegaux(t *testing.T) {
	m := moteurDeTest(t)
	coups, err := m.CoupsLegaux(context.Background(), depart)
	if err != nil {
		t.Fatal(err)
	}
	if len(coups) != 20 {
		t.Fatalf("%d coups légaux au départ, 20 attendus : %v", len(coups), coups)
	}
	// Promotion : le pion en e7 a quatre promotions vers e8.
	coups, _ = m.CoupsLegaux(context.Background(), "k7/4P3/8/8/8/8/8/K7 w - - 0 1")
	n := 0
	for _, c := range coups {
		if len(c) == 5 && c[:4] == "e7e8" {
			n++
		}
	}
	if n != 4 {
		t.Errorf("%d promotions, 4 attendues : %v", n, coups)
	}
}

func TestJouerEtEchec(t *testing.T) {
	m := moteurDeTest(t)
	fen, echec, err := m.Jouer(context.Background(), depart, "e2e4")
	if err != nil {
		t.Fatal(err)
	}
	if fen != "rnbqkbnr/pppppppp/8/8/4P3/8/PPPP1PPP/RNBQKBNR b KQkq - 0 1" || echec {
		t.Fatalf("après e2e4 : %q, échec=%v", fen, echec)
	}
	// Mat du berger : après Dxf7#, les noirs sont en échec sans coup légal.
	avant := "r1bqkbnr/pppp1ppp/2n5/4p2Q/2B1P3/8/PPPP1PPP/RNB1K1NR w KQkq - 4 4"
	fen, echec, err = m.Jouer(context.Background(), avant, "h5f7")
	if err != nil || !echec {
		t.Fatalf("Dxf7 : échec=%v, %v", echec, err)
	}
	coups, _ := m.CoupsLegaux(context.Background(), fen)
	if len(coups) != 0 {
		t.Errorf("mat : %d coups légaux", len(coups))
	}
	// Analyse sans coup.
	if _, echec, _ := m.Jouer(context.Background(), fen, ""); !echec {
		t.Error("analyse de la position : échec non détecté")
	}
}

func TestMeilleurCoup(t *testing.T) {
	m := moteurDeTest(t)
	for niveau := byte(0); niveau <= 3; niveau++ {
		coup, err := m.MeilleurCoup(context.Background(), depart, niveau)
		if err != nil {
			t.Fatal(err)
		}
		legaux, _ := m.CoupsLegaux(context.Background(), depart)
		ok := false
		for _, c := range legaux {
			ok = ok || c == coup
		}
		if !ok {
			t.Errorf("niveau %d : coup %q illégal", niveau, coup)
		}
	}
}
