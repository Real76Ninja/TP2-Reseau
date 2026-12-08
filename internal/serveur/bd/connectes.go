package bd

import (
	"context"
	"database/sql"
	"errors"

	"github.com/google/uuid"
)

// MarquerConnecte inscrit (ou remplace) la session active du joueur sur ce pod.
func (b *BD) MarquerConnecte(ctx context.Context, joueur uuid.UUID, pod string, statut byte) error {
	_, err := b.db.ExecContext(ctx,
		`INSERT INTO connectes (joueur, pod, statut, dernier_signe) VALUES (?, ?, ?, UTC_TIMESTAMP(3))
		 ON DUPLICATE KEY UPDATE pod = VALUES(pod), statut = VALUES(statut), dernier_signe = VALUES(dernier_signe)`,
		joueur[:], pod, statut)
	return err
}

// SigneDeVie met à jour le dernier signe de vie, si la session est toujours sur ce pod.
func (b *BD) SigneDeVie(ctx context.Context, joueur uuid.UUID, pod string) error {
	_, err := b.db.ExecContext(ctx,
		`UPDATE connectes SET dernier_signe = UTC_TIMESTAMP(3) WHERE joueur = ? AND pod = ?`, joueur[:], pod)
	return err
}

// ChangerStatut change le statut (0 inactif, 1 actif) du joueur.
func (b *BD) ChangerStatut(ctx context.Context, joueur uuid.UUID, pod string, statut byte) error {
	_, err := b.db.ExecContext(ctx,
		`UPDATE connectes SET statut = ?, dernier_signe = UTC_TIMESTAMP(3) WHERE joueur = ? AND pod = ?`,
		statut, joueur[:], pod)
	return err
}

// RetirerConnecte retire le joueur des connectés, seulement si sa session est sur ce pod
// (une session plus récente sur un autre pod n'est pas touchée).
func (b *BD) RetirerConnecte(ctx context.Context, joueur uuid.UUID, pod string) error {
	_, err := b.db.ExecContext(ctx, `DELETE FROM connectes WHERE joueur = ? AND pod = ?`, joueur[:], pod)
	return err
}

// PodDuJoueur retourne le pod qui détient la session du joueur (vide s'il n'est pas connecté).
func (b *BD) PodDuJoueur(ctx context.Context, joueur uuid.UUID) (string, error) {
	var pod string
	err := b.db.QueryRowContext(ctx, `SELECT pod FROM connectes WHERE joueur = ?`, joueur[:]).Scan(&pod)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return pod, err
}
