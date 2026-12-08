// Package regles détecte les fins de partie que Stockfish ne déclare pas. Le serveur obtient de
// Stockfish les coups légaux (go perft 1) et l'échec (ligne Checkers de la commande d) ; ce
// paquet en déduit l'état de la partie, et code lui-même la nulle par matériel insuffisant.
package regles

import (
	"errors"
	"regexp"
	"strconv"
	"strings"

	"tp2echecs/internal/protocole"
)

// FENDepart est la position de départ.
const FENDepart = "rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1"

var (
	formatCoup = regexp.MustCompile(`^[a-h][1-8][a-h][1-8][qrbn]?$`)
	formatCase = regexp.MustCompile(`^[a-h][1-8]$`)
)

// CoupValide vérifie le format UCI d'un coup (e2e4, e7e8q).
func CoupValide(coup string) bool { return formatCoup.MatchString(coup) }

// CaseValide vérifie le format d'une case (e2).
func CaseValide(c string) bool { return formatCase.MatchString(c) }

// champs découpe une FEN en ses six champs.
func champs(fen string) ([]string, error) {
	f := strings.Fields(fen)
	if len(f) != 6 {
		return nil, errors.New("FEN : six champs attendus")
	}
	return f, nil
}

// Trait retourne la couleur qui a le trait (0 blancs, 1 noirs).
func Trait(fen string) byte {
	f, err := champs(fen)
	if err == nil && f[1] == "b" {
		return protocole.CouleurNoirs
	}
	return protocole.CouleurBlancs
}

// CleRepetition : les 4 premiers champs (pièces, trait, roques, prise en passant).
func CleRepetition(fen string) string {
	f := strings.Fields(fen)
	if len(f) < 4 {
		return fen
	}
	return strings.Join(f[:4], " ")
}

// CompteurDemiCoups : 5ᵉ champ (règle des 50 coups).
func CompteurDemiCoups(fen string) int {
	f, err := champs(fen)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(f[4])
	return n
}

// Evaluer donne l'état de la partie après un coup, pour le camp qui a maintenant le trait :
//   - aucun coup légal et roi en échec : mat ; sans échec : pat ;
//   - compteur de demi-coups de la FEN à 100 (50 coups de chaque joueur sans prise ni
//     mouvement de pion) : nulle ;
//   - même position (4 premiers champs FEN) pour la 3ᵉ fois : nulle ;
//   - matériel insuffisant : nulle ;
//   - sinon échec ou en cours.
//
// positions contient les clés de répétition de toutes les positions de la partie, y compris
// la position actuelle. Le serveur applique les nulles automatiquement (simplification).
func Evaluer(fen string, nbCoupsLegaux int, enEchec bool, positions []string) byte {
	if nbCoupsLegaux == 0 {
		if enEchec {
			return protocole.EtatMat
		}
		return protocole.EtatPat
	}
	if CompteurDemiCoups(fen) >= 100 {
		return protocole.EtatNulle
	}
	cle := CleRepetition(fen)
	n := 0
	for _, p := range positions {
		if p == cle {
			n++
		}
	}
	if n >= 3 {
		return protocole.EtatNulle
	}
	if MaterielInsuffisant(fen) {
		return protocole.EtatNulle
	}
	if enEchec {
		return protocole.EtatEchec
	}
	return protocole.EtatEnCours
}

// EstTerminee indique si l'état met fin à la partie.
func EstTerminee(etat byte) bool {
	switch etat {
	case protocole.EtatPat, protocole.EtatMat, protocole.EtatNulle, protocole.EtatAbandon:
		return true
	}
	return false
}

// MaterielInsuffisant : en plus des deux rois, il ne reste que
//   - aucune pièce ;
//   - un seul fou ;
//   - un seul cavalier ;
//   - un fou de chaque côté, sur des cases de même couleur.
//
// Une case est foncée quand colonne (a=1 … h=8) + rangée est paire (a1 est foncée).
func MaterielInsuffisant(fen string) bool {
	rangees := strings.Split(strings.Fields(fen + " ")[0], "/")
	if len(rangees) != 8 {
		return false
	}
	type fou struct {
		blanc  bool
		foncee bool
	}
	var fous []fou
	cavaliers := 0

	for i, r := range rangees {
		rangee := 8 - i
		colonne := 1
		for _, c := range r {
			if c >= '1' && c <= '8' {
				colonne += int(c - '0')
				continue
			}
			switch c {
			case 'K', 'k':
			case 'P', 'p', 'R', 'r', 'Q', 'q':
				return false // un pion, une tour ou une dame suffit à faire mat
			case 'N', 'n':
				cavaliers++
			case 'B', 'b':
				fous = append(fous, fou{blanc: c == 'B', foncee: (colonne+rangee)%2 == 0})
			default:
				return false
			}
			colonne++
		}
	}

	mineures := cavaliers + len(fous)
	switch {
	case mineures == 0:
		return true
	case mineures == 1:
		return true // un seul fou ou un seul cavalier
	case mineures == 2 && len(fous) == 2:
		return fous[0].blanc != fous[1].blanc && fous[0].foncee == fous[1].foncee
	}
	return false
}
