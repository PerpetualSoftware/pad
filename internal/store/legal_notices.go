package store

import (
	"database/sql"
	"fmt"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// RecordLegalNoticeSeen records that userID has dismissed the given notice
// version. The first write wins: repeated calls keep the original seen_at.
func (s *Store) RecordLegalNoticeSeen(userID, version string) error {
	_, err := s.db.Exec(s.q(`
		INSERT INTO user_legal_notices (user_id, version, seen_at)
		VALUES (?, ?, ?)
		ON CONFLICT (user_id, version) DO NOTHING
	`), userID, version, now())
	if err != nil {
		return fmt.Errorf("record legal notice seen: %w", err)
	}
	return nil
}

// HasSeenLegalNotice reports whether userID has a record for version.
func (s *Store) HasSeenLegalNotice(userID, version string) (bool, error) {
	var one int
	err := s.db.QueryRow(s.q(`
		SELECT 1 FROM user_legal_notices WHERE user_id = ? AND version = ?
	`), userID, version).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("has seen legal notice: %w", err)
	}
	return true, nil
}

// ListLegalNoticesSeen returns every notice version userID has dismissed,
// ordered by seen_at, then version.
func (s *Store) ListLegalNoticesSeen(userID string) ([]models.LegalNoticeSeen, error) {
	rows, err := s.db.Query(s.q(`
		SELECT version, seen_at
		FROM user_legal_notices
		WHERE user_id = ?
		ORDER BY seen_at ASC, version ASC
	`), userID)
	if err != nil {
		return nil, fmt.Errorf("list legal notices seen: %w", err)
	}
	defer rows.Close()

	out := []models.LegalNoticeSeen{}
	for rows.Next() {
		var row models.LegalNoticeSeen
		if err := rows.Scan(&row.Version, &row.SeenAt); err != nil {
			return nil, fmt.Errorf("list legal notices seen: scan: %w", err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}
