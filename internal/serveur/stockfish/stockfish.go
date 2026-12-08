// Package stockfish pilote Stockfish par le protocole UCI : un processus enfant par pod,
// partagé par toutes les parties. Un mutex garantit qu'une seule suite commande-réponse se
// déroule à la fois. Les lignes inattendues (info string, info depth, lignes vides) sont ignorées.
package stockfish

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SkillLevel associe le niveau du protocole (champ 7) à l'option Skill Level de Stockfish.
var SkillLevel = map[byte]int{0: 0, 1: 5, 2: 10, 3: 20}

// MoveTime : temps de réflexion de Stockfish pour un coup (go movetime).
const MoveTime = 500 * time.Millisecond

const delaiReponse = 10 * time.Second

// ErrMoteur : Stockfish ne répond pas ou a quitté.
var ErrMoteur = errors.New("Stockfish indisponible")

// Moteur est un processus Stockfish.
type Moteur struct {
	chemin string

	mu     sync.Mutex
	cmd    *exec.Cmd
	entree io.WriteCloser
	lignes chan string
}

// Demarrer lance Stockfish et attend uciok puis readyok.
func Demarrer(chemin string) (*Moteur, error) {
	m := &Moteur{chemin: chemin}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.lancer(); err != nil {
		return nil, err
	}
	return m, nil
}

// lancer démarre le processus. Appelé avec mu verrouillé.
func (m *Moteur) lancer() error {
	cmd := exec.Command(m.chemin)
	entree, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	sortie, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("lancement de Stockfish (%s) : %w", m.chemin, err)
	}
	lignes := make(chan string, 256)
	go func() {
		sc := bufio.NewScanner(sortie)
		for sc.Scan() {
			lignes <- sc.Text()
		}
		close(lignes)
		cmd.Wait()
	}()
	m.cmd, m.entree, m.lignes = cmd, entree, lignes

	if err := m.envoyer("uci"); err != nil {
		return err
	}
	if _, err := m.attendre(func(l string) bool { return l == "uciok" }); err != nil {
		return err
	}
	return m.synchroniser()
}

// Fermer arrête Stockfish.
func (m *Moteur) Fermer() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entree != nil {
		m.envoyer("quit")
		m.entree.Close()
	}
}

func (m *Moteur) envoyer(lignes ...string) error {
	for _, l := range lignes {
		if _, err := io.WriteString(m.entree, l+"\n"); err != nil {
			return fmt.Errorf("%w : %v", ErrMoteur, err)
		}
	}
	return nil
}

// attendre lit les lignes jusqu'à celle qui satisfait fin ; les autres sont passées à garder
// (si non nil), puis ignorées.
func (m *Moteur) attendreAvec(fin func(string) bool, garder func(string)) (string, error) {
	minuterie := time.NewTimer(delaiReponse)
	defer minuterie.Stop()
	for {
		select {
		case l, ok := <-m.lignes:
			if !ok {
				return "", fmt.Errorf("%w : le processus a quitté", ErrMoteur)
			}
			l = strings.TrimSpace(l)
			if fin(l) {
				return l, nil
			}
			if garder != nil {
				garder(l)
			}
		case <-minuterie.C:
			return "", fmt.Errorf("%w : aucune réponse", ErrMoteur)
		}
	}
}

func (m *Moteur) attendre(fin func(string) bool) (string, error) {
	return m.attendreAvec(fin, nil)
}

func (m *Moteur) synchroniser() error {
	if err := m.envoyer("isready"); err != nil {
		return err
	}
	_, err := m.attendre(func(l string) bool { return l == "readyok" })
	return err
}

// executer exécute f avec le verrou ; en cas de panne de Stockfish, il le relance une fois.
func (m *Moteur) executer(ctx context.Context, f func() error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	err := f()
	if errors.Is(err, ErrMoteur) {
		slog.Warn("Stockfish ne répond plus : relance", "erreur", err)
		if m.cmd != nil && m.cmd.Process != nil {
			m.cmd.Process.Kill()
		}
		if errLancer := m.lancer(); errLancer != nil {
			return errLancer
		}
		err = f()
	}
	return err
}

var lignePerft = regexp.MustCompile(`^([a-h][1-8][a-h][1-8][qrbn]?): \d+$`)

// CoupsLegaux liste les coups légaux de la position (commande non standard « go perft 1 »).
func (m *Moteur) CoupsLegaux(ctx context.Context, fen string) ([]string, error) {
	var coups []string
	err := m.executer(ctx, func() error {
		coups = nil
		if err := m.envoyer("position fen "+fen, "go perft 1"); err != nil {
			return err
		}
		_, err := m.attendreAvec(
			func(l string) bool { return strings.HasPrefix(l, "Nodes searched:") },
			func(l string) {
				if g := lignePerft.FindStringSubmatch(l); g != nil {
					coups = append(coups, g[1])
				}
			})
		return err
	})
	return coups, err
}

// Jouer applique un coup (supposé légal) et retourne la nouvelle FEN et si le camp qui a le
// trait est en échec (commande non standard « d » : lignes « Fen: » et « Checkers: »).
// Avec un coup vide, il analyse la position telle quelle.
func (m *Moteur) Jouer(ctx context.Context, fen, coup string) (nouvelle string, echec bool, err error) {
	err = m.executer(ctx, func() error {
		nouvelle, echec = "", false
		position := "position fen " + fen
		if coup != "" {
			position += " moves " + coup
		}
		if err := m.envoyer(position, "d"); err != nil {
			return err
		}
		ligne, err := m.attendreAvec(
			func(l string) bool { return strings.HasPrefix(l, "Checkers:") },
			func(l string) {
				if f, ok := strings.CutPrefix(l, "Fen: "); ok {
					nouvelle = strings.TrimSpace(f)
				}
			})
		if err != nil {
			return err
		}
		echec = strings.TrimSpace(strings.TrimPrefix(ligne, "Checkers:")) != ""
		if nouvelle == "" {
			return fmt.Errorf("%w : pas de ligne Fen", ErrMoteur)
		}
		return nil
	})
	return nouvelle, echec, err
}

// MeilleurCoup fait jouer Stockfish au niveau donné (Skill Level réglé avant chaque go,
// puisque deux parties en solitaire n'ont pas forcément le même niveau).
func (m *Moteur) MeilleurCoup(ctx context.Context, fen string, niveau byte) (string, error) {
	skill, ok := SkillLevel[niveau]
	if !ok {
		skill = SkillLevel[2]
	}
	var coup string
	err := m.executer(ctx, func() error {
		if err := m.envoyer("setoption name Skill Level value " + strconv.Itoa(skill)); err != nil {
			return err
		}
		if err := m.synchroniser(); err != nil {
			return err
		}
		if err := m.envoyer("position fen "+fen, fmt.Sprintf("go movetime %d", MoveTime.Milliseconds())); err != nil {
			return err
		}
		ligne, err := m.attendre(func(l string) bool { return strings.HasPrefix(l, "bestmove") })
		if err != nil {
			return err
		}
		champs := strings.Fields(ligne) // bestmove e2e4 [ponder e7e5] : ponder est ignoré
		if len(champs) < 2 || champs[1] == "(none)" {
			return errors.New("Stockfish n'a aucun coup à jouer")
		}
		coup = champs[1]
		return nil
	})
	return coup, err
}

// CheminStockfish (développement et tests) cherche Stockfish : STOCKFISH_CHEMIN, sinon l'installation winget, sinon le PATH.
func CheminStockfish() string {
	if c := os.Getenv("STOCKFISH_CHEMIN"); c != "" {
		return c
	}
	if racine := os.Getenv("LOCALAPPDATA"); racine != "" {
		motif := filepath.Join(racine, "Microsoft", "WinGet", "Packages", "Stockfish*", "stockfish", "stockfish*.exe")
		if trouves, _ := filepath.Glob(motif); len(trouves) > 0 {
			return trouves[0]
		}
	}
	return "stockfish"
}
