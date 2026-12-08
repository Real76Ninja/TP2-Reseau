package bd

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

// États d'une partie en base.
const (
	EtatEnAttente = "en_attente" // invitation envoyée
	EtatEnCours   = "en_cours"
	EtatSuspendue = "suspendue"
	EtatTerminee  = "terminee"
)

// ErrConflit : la mise à jour conditionnelle n'a modifié aucune ligne (un autre pod, ou une
// autre requête, a changé la partie entre-temps).
var ErrConflit = errors.New("la partie a changé entre-temps")

// Partie est une partie en base. Joueur2 = uuid.Nil en solitaire (Stockfish).
// Couleur1 est la couleur de Joueur1 (-1 tant que l'invitation n'est pas acceptée).
type Partie struct {
	UUID       uuid.UUID
	Mode       byte
	Joueur1    uuid.UUID
	Joueur2    uuid.UUID
	Couleur1   int
	Niveau     byte
	FEN        string
	Coups      []string // UCI, dans l'ordre
	Positions  []string // clés de répétition de toutes les positions (départ compris)
	DemiCoups  uint32
	Etat       string
	Resultat   byte // état final (pat, mat, nulle, abandon) quand Etat = terminee
	NullePar   uuid.UUID
	Invite     uuid.UUID // joueur qui doit répondre à l'invitation en attente
	Expiration time.Time
	MiseAJour  time.Time
}

// Participe indique si le joueur est dans la partie.
func (p *Partie) Participe(j uuid.UUID) bool {
	return j != uuid.Nil && (p.Joueur1 == j || p.Joueur2 == j)
}

// Adversaire retourne l'autre joueur (uuid.Nil = Stockfish).
func (p *Partie) Adversaire(j uuid.UUID) uuid.UUID {
	if p.Joueur1 == j {
		return p.Joueur2
	}
	return p.Joueur1
}

// CouleurDe retourne la couleur du joueur (0 blancs, 1 noirs).
func (p *Partie) CouleurDe(j uuid.UUID) byte {
	c := byte(p.Couleur1)
	if p.Joueur1 != j {
		c = 1 - c
	}
	return c
}

// DernierCoup retourne le dernier coup joué (vide s'il n'y en a pas).
func (p *Partie) DernierCoup() string {
	if len(p.Coups) == 0 {
		return ""
	}
	return p.Coups[len(p.Coups)-1]
}

func octetsOuNil(u uuid.UUID) any {
	if u == uuid.Nil {
		return nil
	}
	return u[:]
}

func couleurOuNil(c int) any {
	if c < 0 {
		return nil
	}
	return c
}

const colonnesPartie = `uuid, mode, joueur1, joueur2, couleur1, niveau, fen, coups, positions,
	demi_coups, etat, resultat, nulle_par, invite, expiration, mise_a_jour`

func scannerPartie(sc interface{ Scan(...any) error }) (Partie, error) {
	var (
		p                      Partie
		id, j1, j2, nulle, inv []byte
		couleur1, resultat     sql.NullInt64
		coups, positions       string
	)
	err := sc.Scan(&id, &p.Mode, &j1, &j2, &couleur1, &p.Niveau, &p.FEN, &coups, &positions,
		&p.DemiCoups, &p.Etat, &resultat, &nulle, &inv, &p.Expiration, &p.MiseAJour)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrIntrouvable
	}
	if err != nil {
		return p, err
	}
	p.UUID, _ = uuid.FromBytes(id)
	p.Joueur1, _ = uuid.FromBytes(j1)
	if len(j2) == 16 {
		p.Joueur2, _ = uuid.FromBytes(j2)
	}
	if len(nulle) == 16 {
		p.NullePar, _ = uuid.FromBytes(nulle)
	}
	if len(inv) == 16 {
		p.Invite, _ = uuid.FromBytes(inv)
	}
	p.Couleur1 = -1
	if couleur1.Valid {
		p.Couleur1 = int(couleur1.Int64)
	}
	p.Resultat = byte(resultat.Int64)
	p.Coups = strings.Fields(coups)
	if positions != "" {
		p.Positions = strings.Split(positions, "|")
	}
	return p, nil
}

// CreerPartie insère une nouvelle partie.
func (b *BD) CreerPartie(ctx context.Context, p *Partie) error {
	_, err := b.db.ExecContext(ctx,
		`INSERT INTO parties (`+colonnesPartie+`)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, ?, UTC_TIMESTAMP(3) + INTERVAL ? MICROSECOND, UTC_TIMESTAMP(3))`,
		p.UUID[:], p.Mode, p.Joueur1[:], octetsOuNil(p.Joueur2), couleurOuNil(p.Couleur1), p.Niveau,
		p.FEN, strings.Join(p.Coups, " "), strings.Join(p.Positions, "|"), p.DemiCoups, p.Etat,
		octetsOuNil(p.Invite), time.Until(p.Expiration).Microseconds())
	return err
}

// ChargerPartie lit une partie.
func (b *BD) ChargerPartie(ctx context.Context, id uuid.UUID) (Partie, error) {
	return scannerPartie(b.db.QueryRowContext(ctx,
		`SELECT `+colonnesPartie+` FROM parties WHERE uuid = ?`, id[:]))
}

// PartieActiveDe retourne la partie en cours, ou l'invitation en attente, du joueur.
func (b *BD) PartieActiveDe(ctx context.Context, joueur uuid.UUID, etats ...string) (Partie, error) {
	if len(etats) == 0 {
		etats = []string{EtatEnAttente, EtatEnCours}
	}
	marques := strings.TrimSuffix(strings.Repeat("?,", len(etats)), ",")
	args := []any{joueur[:], joueur[:]}
	for _, e := range etats {
		args = append(args, e)
	}
	return scannerPartie(b.db.QueryRowContext(ctx,
		`SELECT `+colonnesPartie+` FROM parties
		 WHERE (joueur1 = ? OR joueur2 = ?) AND etat IN (`+marques+`)
		 ORDER BY mise_a_jour DESC LIMIT 1`, args...))
}

// EnregistrerCoups enregistre la nouvelle position, à condition que personne n'ait joué entre
// temps (demi_coups inchangé) et que la partie soit toujours en cours. Repousse l'expiration.
func (b *BD) EnregistrerCoups(ctx context.Context, p *Partie, demiCoupsAvant uint32, expiration time.Duration) error {
	etat := p.Etat
	var resultat any
	if etat == EtatTerminee {
		resultat = p.Resultat
	}
	res, err := b.db.ExecContext(ctx,
		`UPDATE parties SET fen = ?, coups = ?, positions = ?, demi_coups = ?, etat = ?, resultat = ?,
		   nulle_par = NULL, expiration = UTC_TIMESTAMP(3) + INTERVAL ? MICROSECOND, mise_a_jour = UTC_TIMESTAMP(3)
		 WHERE uuid = ? AND etat = 'en_cours' AND demi_coups = ?`,
		p.FEN, strings.Join(p.Coups, " "), strings.Join(p.Positions, "|"), p.DemiCoups, etat, resultat,
		expiration.Microseconds(), p.UUID[:], demiCoupsAvant)
	return uneLigne(res, err)
}

// ChangerEtat fait passer la partie de l'état de à l'état vers (mise à jour conditionnelle :
// une seule requête, ou un seul pod, y parvient).
func (b *BD) ChangerEtat(ctx context.Context, id uuid.UUID, de, vers string, resultat byte) error {
	var r any
	if vers == EtatTerminee {
		r = resultat
	}
	res, err := b.db.ExecContext(ctx,
		`UPDATE parties SET etat = ?, resultat = ?, nulle_par = NULL, mise_a_jour = UTC_TIMESTAMP(3)
		 WHERE uuid = ? AND etat = ?`, vers, r, id[:], de)
	return uneLigne(res, err)
}

// Reprendre remet une partie suspendue en cours (ou en attente, pour une reprise en ligne qui
// passe par une nouvelle invitation adressée à invite) et fixe sa nouvelle expiration.
func (b *BD) Reprendre(ctx context.Context, id uuid.UUID, vers string, invite uuid.UUID, expiration time.Duration) error {
	res, err := b.db.ExecContext(ctx,
		`UPDATE parties SET etat = ?, nulle_par = NULL, invite = ?,
		   expiration = UTC_TIMESTAMP(3) + INTERVAL ? MICROSECOND, mise_a_jour = UTC_TIMESTAMP(3)
		 WHERE uuid = ? AND etat = 'suspendue'`, vers, octetsOuNil(invite), expiration.Microseconds(), id[:])
	return uneLigne(res, err)
}

// ProposerNulle note la proposition de nulle du joueur.
func (b *BD) ProposerNulle(ctx context.Context, id, joueur uuid.UUID) error {
	res, err := b.db.ExecContext(ctx,
		`UPDATE parties SET nulle_par = ? WHERE uuid = ? AND etat = 'en_cours'`, joueur[:], id[:])
	return uneLigne(res, err)
}

// RetirerNulle efface la proposition de nulle faite par l'adversaire du joueur.
func (b *BD) RetirerNulle(ctx context.Context, id, proposeur uuid.UUID) error {
	res, err := b.db.ExecContext(ctx,
		`UPDATE parties SET nulle_par = NULL WHERE uuid = ? AND etat = 'en_cours' AND nulle_par = ?`,
		id[:], proposeur[:])
	return uneLigne(res, err)
}

// AccepterNulle termine la partie par nulle si l'adversaire l'a proposée.
func (b *BD) AccepterNulle(ctx context.Context, id, proposeur uuid.UUID, nulle byte) error {
	res, err := b.db.ExecContext(ctx,
		`UPDATE parties SET etat = 'terminee', resultat = ?, nulle_par = NULL, mise_a_jour = UTC_TIMESTAMP(3)
		 WHERE uuid = ? AND etat = 'en_cours' AND nulle_par = ?`, nulle, id[:], proposeur[:])
	return uneLigne(res, err)
}

// PartiesAExpirer liste les parties en cours dont l'expiration est passée.
func (b *BD) PartiesAExpirer(ctx context.Context) ([]Partie, error) {
	return b.lister(ctx, `SELECT `+colonnesPartie+` FROM parties
		WHERE etat = 'en_cours' AND expiration < UTC_TIMESTAMP(3) LIMIT 500`)
}

// SuspendreSiExpiree : UPDATE conditionnel ; seul le pod qui modifie la ligne relaie l'événement.
func (b *BD) SuspendreSiExpiree(ctx context.Context, id uuid.UUID) error {
	res, err := b.db.ExecContext(ctx,
		`UPDATE parties SET etat = 'suspendue', nulle_par = NULL, mise_a_jour = UTC_TIMESTAMP(3)
		 WHERE uuid = ? AND etat = 'en_cours' AND expiration < UTC_TIMESTAMP(3)`, id[:])
	return uneLigne(res, err)
}

// InvitationsAExpirer liste les invitations en attente depuis plus que leur délai.
func (b *BD) InvitationsAExpirer(ctx context.Context) ([]Partie, error) {
	return b.lister(ctx, `SELECT `+colonnesPartie+` FROM parties
		WHERE etat = 'en_attente' AND expiration < UTC_TIMESTAMP(3) LIMIT 500`)
}

// AnnulerInvitation retire une invitation en attente. Une nouvelle partie (sans coup joué)
// est supprimée ; une reprise retourne à l'état suspendue. Conditionnel : un seul pod y parvient.
// Si expiree est vrai, seule une invitation dont le délai est passé est visée.
func (b *BD) AnnulerInvitation(ctx context.Context, id uuid.UUID, expiree bool) error {
	cond := ""
	if expiree {
		cond = " AND expiration < UTC_TIMESTAMP(3)"
	}
	res, err := b.db.ExecContext(ctx,
		`DELETE FROM parties WHERE uuid = ? AND etat = 'en_attente' AND demi_coups = 0 AND couleur1 IS NULL`+cond, id[:])
	if err := uneLigne(res, err); err == nil {
		return nil
	} else if !errors.Is(err, ErrConflit) {
		return err
	}
	res, err = b.db.ExecContext(ctx,
		`UPDATE parties SET etat = 'suspendue', invite = NULL, mise_a_jour = UTC_TIMESTAMP(3)
		 WHERE uuid = ? AND etat = 'en_attente'`+cond, id[:])
	return uneLigne(res, err)
}

// DemarrerEnLigne fait passer une invitation acceptée en cours, avec les couleurs tirées.
func (b *BD) DemarrerEnLigne(ctx context.Context, id uuid.UUID, couleur1 byte, expiration time.Duration) error {
	res, err := b.db.ExecContext(ctx,
		`UPDATE parties SET etat = 'en_cours', couleur1 = ?, invite = NULL,
		   expiration = UTC_TIMESTAMP(3) + INTERVAL ? MICROSECOND, mise_a_jour = UTC_TIMESTAMP(3)
		 WHERE uuid = ? AND etat = 'en_attente'`, couleur1, expiration.Microseconds(), id[:])
	return uneLigne(res, err)
}

func (b *BD) lister(ctx context.Context, q string, args ...any) ([]Partie, error) {
	rows, err := b.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var liste []Partie
	for rows.Next() {
		p, err := scannerPartie(rows)
		if err != nil {
			return nil, err
		}
		liste = append(liste, p)
	}
	return liste, rows.Err()
}

func uneLigne(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflit
	}
	return nil
}
