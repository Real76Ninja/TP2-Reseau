package bd

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
)

// Joueur est un compte (aucune donnée personnelle : un nom généré et un hachage bcrypt).
type Joueur struct {
	UUID        uuid.UUID
	Utilisateur string
	Hash        string
}

// JoueurPublic est la forme renvoyée par GET /joueurs.
type JoueurPublic struct {
	UUID        string `json:"uuid"`
	Utilisateur string `json:"utilisateur"`
}

// PartieSauvegardee est la forme renvoyée par GET /parties.
type PartieSauvegardee struct {
	UUID               string `json:"uuid"`
	Mode               string `json:"mode"`
	Adversaire         string `json:"adversaire"`
	AdversaireConnecte bool   `json:"adversaire_connecte"`
	Couleur            string `json:"couleur"`
	Position           string `json:"position"`
	MiseAJour          string `json:"mise_a_jour"`
}

// ---------------------------------------------------------------------------
// Comptes
// ---------------------------------------------------------------------------

// CreerJoueur insère un compte ; ErrDoublon si le nom existe déjà.
func (b *BD) CreerJoueur(ctx context.Context, j Joueur) error {
	_, err := b.db.ExecContext(ctx,
		`INSERT INTO joueurs (uuid, utilisateur, mot_de_passe, cree_le) VALUES (?, ?, ?, UTC_TIMESTAMP())`,
		j.UUID[:], j.Utilisateur, j.Hash)
	if estDoublon(err) {
		return ErrDoublon
	}
	return err
}

// JoueurParNom retrouve un compte par son nom d'utilisateur.
func (b *BD) JoueurParNom(ctx context.Context, nom string) (Joueur, error) {
	return b.unJoueur(ctx, `SELECT uuid, utilisateur, mot_de_passe FROM joueurs WHERE utilisateur = ?`, nom)
}

// JoueurParUUID retrouve un compte par son UUID.
func (b *BD) JoueurParUUID(ctx context.Context, id uuid.UUID) (Joueur, error) {
	return b.unJoueur(ctx, `SELECT uuid, utilisateur, mot_de_passe FROM joueurs WHERE uuid = ?`, id[:])
}

func (b *BD) unJoueur(ctx context.Context, q string, arg any) (Joueur, error) {
	var j Joueur
	var id []byte
	err := b.db.QueryRowContext(ctx, q, arg).Scan(&id, &j.Utilisateur, &j.Hash)
	if errors.Is(err, sql.ErrNoRows) {
		return j, ErrIntrouvable
	}
	if err != nil {
		return j, err
	}
	j.UUID, err = uuid.FromBytes(id)
	return j, err
}

// ---------------------------------------------------------------------------
// Révocation des jetons (/logout)
// ---------------------------------------------------------------------------

// Revoquer inscrit un identifiant (jti ou sid) jusqu'à son expiration.
func (b *BD) Revoquer(ctx context.Context, id string, expiration time.Time) error {
	_, err := b.db.ExecContext(ctx,
		`INSERT INTO revocations (id, expiration) VALUES (?, ?)
		 ON DUPLICATE KEY UPDATE expiration = GREATEST(expiration, VALUES(expiration))`,
		id, expiration.UTC())
	return err
}

// EstRevoque indique si l'un des identifiants est révoqué.
func (b *BD) EstRevoque(ctx context.Context, ids ...string) (bool, error) {
	for _, id := range ids {
		if id == "" {
			continue
		}
		var n int
		err := b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM revocations WHERE id = ?`, id).Scan(&n)
		if err != nil {
			return false, err
		}
		if n > 0 {
			return true, nil
		}
	}
	return false, nil
}

// ---------------------------------------------------------------------------
// Limitation des essais de /login (délai croissant)
// ---------------------------------------------------------------------------

// BloqueJusqua retourne la fin du blocage de cette clé (zéro si elle n'est pas bloquée).
func (b *BD) BloqueJusqua(ctx context.Context, cle string) (time.Time, error) {
	var t sql.NullTime
	err := b.db.QueryRowContext(ctx,
		`SELECT bloque_jusqu FROM essais_login WHERE cle = ? AND bloque_jusqu > UTC_TIMESTAMP(3)`, cle).Scan(&t)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return t.Time, nil
}

// EnregistrerEchec compte un échec (le compteur repart à zéro après une heure sans échec)
// et bloque la clé pendant delai(echecs).
func (b *BD) EnregistrerEchec(ctx context.Context, cle string, delai func(echecs int) time.Duration) error {
	_, err := b.db.ExecContext(ctx,
		`INSERT INTO essais_login (cle, echecs, bloque_jusqu, maj) VALUES (?, 1, NULL, UTC_TIMESTAMP())
		 ON DUPLICATE KEY UPDATE
		   echecs = IF(maj < UTC_TIMESTAMP() - INTERVAL 1 HOUR, 1, echecs + 1),
		   maj = UTC_TIMESTAMP()`, cle)
	if err != nil {
		return err
	}
	var echecs int
	if err := b.db.QueryRowContext(ctx, `SELECT echecs FROM essais_login WHERE cle = ?`, cle).Scan(&echecs); err != nil {
		return err
	}
	if d := delai(echecs); d > 0 {
		_, err = b.db.ExecContext(ctx,
			`UPDATE essais_login SET bloque_jusqu = UTC_TIMESTAMP(3) + INTERVAL ? MICROSECOND WHERE cle = ?`,
			d.Microseconds(), cle)
	}
	return err
}

// EffacerEssais remet le compteur à zéro après une connexion réussie.
func (b *BD) EffacerEssais(ctx context.Context, cle string) error {
	_, err := b.db.ExecContext(ctx, `DELETE FROM essais_login WHERE cle = ?`, cle)
	return err
}

// ---------------------------------------------------------------------------
// Limitation du débit (fenêtre fixe)
// ---------------------------------------------------------------------------

// Compter ajoute un appel dans la fenêtre courante de la clé et retourne le total de la fenêtre.
func (b *BD) Compter(ctx context.Context, cle string, fenetre time.Duration) (int, error) {
	s := int(fenetre.Seconds())
	_, err := b.db.ExecContext(ctx,
		`INSERT INTO compteurs (cle, debut, nombre) VALUES (?, UTC_TIMESTAMP(), 1)
		 ON DUPLICATE KEY UPDATE
		   nombre = IF(debut <= UTC_TIMESTAMP() - INTERVAL ? SECOND, 1, nombre + 1),
		   debut  = IF(debut <= UTC_TIMESTAMP() - INTERVAL ? SECOND, UTC_TIMESTAMP(), debut)`,
		cle, s, s)
	if err != nil {
		return 0, err
	}
	var n int
	err = b.db.QueryRowContext(ctx, `SELECT nombre FROM compteurs WHERE cle = ?`, cle).Scan(&n)
	return n, err
}

// Nettoyer supprime les révocations, essais et compteurs périmés.
func (b *BD) Nettoyer(ctx context.Context) error {
	for _, q := range []string{
		`DELETE FROM revocations WHERE expiration < UTC_TIMESTAMP()`,
		`DELETE FROM essais_login WHERE maj < UTC_TIMESTAMP() - INTERVAL 1 HOUR AND (bloque_jusqu IS NULL OR bloque_jusqu < UTC_TIMESTAMP())`,
		`DELETE FROM compteurs WHERE debut < UTC_TIMESTAMP() - INTERVAL 1 HOUR`,
	} {
		if _, err := b.db.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Lectures de l'API
// ---------------------------------------------------------------------------

// condDisponible : connecté (signe de vie récent), actif, sans partie en cours ni invitation en attente.
// Le paramètre est la durée de vie d'une session sans message, en millisecondes.
const condDisponible = `c.statut = 1
	AND c.dernier_signe > UTC_TIMESTAMP(3) - INTERVAL ? * 1000 MICROSECOND
	AND NOT EXISTS (SELECT 1 FROM parties p
		WHERE p.etat IN ('en_attente', 'en_cours') AND (p.joueur1 = c.joueur OR p.joueur2 = c.joueur))`

// JoueursDisponibles liste les joueurs qu'on peut inviter, sauf le demandeur.
func (b *BD) JoueursDisponibles(ctx context.Context, sauf uuid.UUID, session time.Duration) ([]JoueurPublic, error) {
	rows, err := b.db.QueryContext(ctx,
		`SELECT j.uuid, j.utilisateur FROM connectes c JOIN joueurs j ON j.uuid = c.joueur
		 WHERE c.joueur <> ? AND `+condDisponible+` ORDER BY j.utilisateur LIMIT 500`,
		sauf[:], session.Milliseconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	liste := []JoueurPublic{}
	for rows.Next() {
		var id []byte
		var p JoueurPublic
		if err := rows.Scan(&id, &p.Utilisateur); err != nil {
			return nil, err
		}
		u, err := uuid.FromBytes(id)
		if err != nil {
			return nil, err
		}
		p.UUID = u.String()
		liste = append(liste, p)
	}
	return liste, rows.Err()
}

// EstDisponible indique si un joueur est connecté, actif et sans partie en cours.
func (b *BD) EstDisponible(ctx context.Context, joueur uuid.UUID, session time.Duration) (bool, error) {
	var n int
	err := b.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM connectes c WHERE c.joueur = ? AND `+condDisponible,
		joueur[:], session.Milliseconds()).Scan(&n)
	return n > 0, err
}

// PartiesSauvegardees liste les parties suspendues du joueur.
func (b *BD) PartiesSauvegardees(ctx context.Context, joueur uuid.UUID, session time.Duration) ([]PartieSauvegardee, error) {
	rows, err := b.db.QueryContext(ctx,
		`SELECT p.uuid, p.mode, p.joueur1, p.joueur2, p.couleur1, p.fen, p.mise_a_jour,
		        j.utilisateur,
		        EXISTS (SELECT 1 FROM connectes c WHERE c.joueur = IF(p.joueur1 = ?, p.joueur2, p.joueur1) AND `+condDisponible+`)
		 FROM parties p
		 LEFT JOIN joueurs j ON j.uuid = IF(p.joueur1 = ?, p.joueur2, p.joueur1)
		 WHERE p.etat = 'suspendue' AND (p.joueur1 = ? OR p.joueur2 = ?)
		 ORDER BY p.mise_a_jour DESC LIMIT 200`,
		joueur[:], session.Milliseconds(), joueur[:], joueur[:], joueur[:])
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	liste := []PartieSauvegardee{}
	for rows.Next() {
		var (
			id, j1, j2 []byte
			mode       int
			couleur1   sql.NullInt64
			fen        string
			maj        time.Time
			nomAdv     sql.NullString
			connecte   bool
		)
		if err := rows.Scan(&id, &mode, &j1, &j2, &couleur1, &fen, &maj, &nomAdv, &connecte); err != nil {
			return nil, err
		}
		u, _ := uuid.FromBytes(id)
		p := PartieSauvegardee{UUID: u.String(), Position: fen, MiseAJour: maj.UTC().Format(time.RFC3339)}

		// Couleur du demandeur : couleur1 s'il est joueur1, l'autre sinon.
		moi := couleur1.Int64
		if string(j1) != string(joueur[:]) {
			moi = 1 - moi
		}
		p.Couleur = "blancs"
		if moi == 1 {
			p.Couleur = "noirs"
		}

		if mode == 0 {
			p.Mode, p.Adversaire, p.AdversaireConnecte = "solitaire", "stockfish", true
		} else {
			p.Mode, p.Adversaire, p.AdversaireConnecte = "en_ligne", nomAdv.String, connecte
		}
		liste = append(liste, p)
	}
	return liste, rows.Err()
}
