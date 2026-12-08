package regles

import (
	"testing"

	"tp2echecs/internal/protocole"
)

// Une ligne par ligne du tableau de l'énoncé, plus des cas où la partie continue.
func TestMaterielInsuffisant(t *testing.T) {
	cas := []struct {
		nom     string
		fen     string
		attendu bool
	}{
		// Nulle
		{"deux rois seuls", "8/8/4k3/8/8/3K4/8/8 w - - 0 1", true},
		{"un seul fou (blanc)", "8/8/4k3/8/8/3K4/5B2/8 w - - 0 1", true},
		{"un seul fou (noir)", "8/8/4k3/8/2b5/3K4/8/8 b - - 0 1", true},
		{"un seul cavalier (blanc)", "8/8/4k3/8/8/3K4/8/6N1 w - - 0 1", true},
		{"un seul cavalier (noir)", "8/2n5/4k3/8/8/3K4/8/8 w - - 0 1", true},
		// c1 : 3+1 = 4 pair → foncée ; f8 : 6+8 = 14 pair → foncée.
		{"un fou de chaque côté, cases foncées", "5b2/8/4k3/8/8/3K4/8/2B5 w - - 0 1", true},
		// f1 : 6+1 = 7 impair → claire ; c8 : 3+8 = 11 impair → claire.
		{"un fou de chaque côté, cases claires", "2b5/8/4k3/8/8/3K4/8/5B2 w - - 0 1", true},

		// La partie continue
		{"position de départ", FENDepart, false},
		{"un pion", "8/8/4k3/8/8/3K4/4P3/8 w - - 0 1", false},
		{"une tour", "8/8/4k3/8/8/3K4/8/R7 w - - 0 1", false},
		{"une dame", "8/8/4k3/8/8/3K4/8/q7 w - - 0 1", false},
		{"fous de couleurs différentes", "2b5/8/4k3/8/8/3K4/8/2B5 w - - 0 1", false},
		{"deux fous du même côté", "8/8/4k3/8/8/3K4/8/2B2B2 w - - 0 1", false},
		{"deux cavaliers du même côté", "8/8/4k3/8/8/3K4/8/1N4N1 w - - 0 1", false},
		{"fou et cavalier", "8/8/4k3/8/8/3K4/8/2B3n1 w - - 0 1", false},
		{"cavalier de chaque côté", "6n1/8/4k3/8/8/3K4/8/1N6 w - - 0 1", false},
	}
	for _, c := range cas {
		if got := MaterielInsuffisant(c.fen); got != c.attendu {
			t.Errorf("%s : %v, %v attendu", c.nom, got, c.attendu)
		}
	}
}

func TestEvaluer(t *testing.T) {
	depart := []string{CleRepetition(FENDepart)}
	cas := []struct {
		nom       string
		fen       string
		coups     int
		echec     bool
		positions []string
		attendu   byte
	}{
		{"en cours", FENDepart, 20, false, depart, protocole.EtatEnCours},
		{"échec", FENDepart, 3, true, depart, protocole.EtatEchec},
		{"mat", FENDepart, 0, true, depart, protocole.EtatMat},
		{"pat", FENDepart, 0, false, depart, protocole.EtatPat},
		{"50 coups", "8/8/4k3/8/8/3K4/8/R7 w - - 100 80", 10, false, nil, protocole.EtatNulle},
		{"99 demi-coups : continue", "8/8/4k3/8/8/3K4/8/R7 w - - 99 80", 10, false, nil, protocole.EtatEnCours},
		{"3e répétition", FENDepart, 20, false, []string{depart[0], "x", depart[0], "y", depart[0]}, protocole.EtatNulle},
		{"2e répétition : continue", FENDepart, 20, false, []string{depart[0], "x", depart[0]}, protocole.EtatEnCours},
		{"matériel insuffisant", "8/8/4k3/8/8/3K4/8/8 w - - 0 1", 8, false, nil, protocole.EtatNulle},
		{"mat prime sur 50 coups", "8/8/4k3/8/8/3K4/8/R7 w - - 100 80", 0, true, nil, protocole.EtatMat},
	}
	for _, c := range cas {
		if got := Evaluer(c.fen, c.coups, c.echec, c.positions); got != c.attendu {
			t.Errorf("%s : %d, %d attendu", c.nom, got, c.attendu)
		}
	}
}

func TestOutilsFEN(t *testing.T) {
	if Trait(FENDepart) != protocole.CouleurBlancs || Trait("8/8/8/8/8/8/8/8 b - - 0 1") != protocole.CouleurNoirs {
		t.Error("Trait")
	}
	if CleRepetition("rnbqkbnr/pppppppp/8/8/4P3/8/PPPP1PPP/RNBQKBNR b KQkq e3 0 1") !=
		"rnbqkbnr/pppppppp/8/8/4P3/8/PPPP1PPP/RNBQKBNR b KQkq e3" {
		t.Error("CleRepetition")
	}
	if CompteurDemiCoups("8/8/8/8/8/8/8/8 w - - 37 50") != 37 {
		t.Error("CompteurDemiCoups")
	}
	for _, c := range []string{"e2e4", "e7e8q", "a1h8"} {
		if !CoupValide(c) {
			t.Errorf("%s refusé", c)
		}
	}
	for _, c := range []string{"", "e2", "e2e9", "e7e8k", "E2E4", "e2e4 ", "i1a1"} {
		if CoupValide(c) {
			t.Errorf("%q accepté", c)
		}
	}
	if !CaseValide("e2") || CaseValide("e9") || CaseValide("e2e4") {
		t.Error("CaseValide")
	}
}
