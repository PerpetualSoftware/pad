package store

import (
	"fmt"
	"time"
)

// AppCodeRedemptionRetention is how long redeemed native-app sign-in code IDs
// are retained past their expiry before being pruned. It must remain strictly
// greater than the HTTP handler's clock-skew window plus the sidecar's code
// lifetime so a code can never be replayed after pruning.
const AppCodeRedemptionRetention = 10 * time.Minute

// RedeemAppCode records a single-use native-app sign-in code redemption.
// It first prunes rows whose expires_at is older than now minus
// AppCodeRedemptionRetention, then atomically inserts codeID with
// ON CONFLICT DO NOTHING and returns true only on the first redemption.
// Errors wrap with fixed messages only and never include codeID.
func (s *Store) RedeemAppCode(codeID string, expiresAt time.Time) (bool, error) {
	if codeID == "" {
		return false, fmt.Errorf("redeem app code: code_id is required")
	}

	now := time.Now().UTC()
	cutoff := now.Add(-AppCodeRedemptionRetention).Format(time.RFC3339)

	if _, err := s.db.Exec(
		s.q(`DELETE FROM app_code_redemptions WHERE expires_at < ?`),
		cutoff,
	); err != nil {
		return false, fmt.Errorf("prune app code redemptions: %w", err)
	}

	res, err := s.db.Exec(
		s.q(`INSERT INTO app_code_redemptions (code_id, expires_at, redeemed_at) VALUES (?, ?, ?) ON CONFLICT (code_id) DO NOTHING`),
		codeID, expiresAt.UTC().Format(time.RFC3339), now.Format(time.RFC3339),
	)
	if err != nil {
		return false, fmt.Errorf("redeem app code: %w", err)
	}

	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("redeem app code: rows affected: %w", err)
	}
	return n == 1, nil
}
