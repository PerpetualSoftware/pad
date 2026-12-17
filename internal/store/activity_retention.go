package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Personal data in activities rows, and how long it stays.
//
// Every activities row carries the request's ip_address and user_agent, and
// auth events put the account's email in metadata. Account deletion used to
// keep those rows with only user_id nulled, so the IP, user agent and email of
// a deleted account stayed in the live database indefinitely. Two mechanisms
// now bound that:
//
//   - scrubUserActivitiesTxCtx, called from eraseUserTxCtx (every path that
//     deletes a users row goes through it), clears IP, user agent and the
//     personal metadata keys on the account's rows in the deleting
//     transaction, and does the same to workspace-less rows that name the
//     account's email (failed sign-in attempts carry no user_id).
//   - SweepWorkspacelessActivities deletes workspace-less rows (auth and
//     account audit events) past WorkspacelessActivityRetention. Workspace
//     rows are the workspace's history and leave with the workspace's purge.

// activityPersonalMetadataKeys are the metadata keys that hold personal data
// rather than ids or enums. The writers: email in every sign-in, register,
// password, OAuth and invitation event; old_ip/new_ip and
// session_ip/client_ip in the session IP and user-agent change events;
// requester_ip in CLI sign-in approvals; stripe_customer_id in billing
// events; name in token events (a label the user chose).
var activityPersonalMetadataKeys = []string{
	"email", "name",
	"old_ip", "new_ip", "session_ip", "client_ip", "requester_ip",
	"stripe_customer_id",
}

// activityMetadataScrubExpr is the SQL expression for an activities row's
// metadata with every personal key removed. Metadata that is not a JSON
// object (invalid text left by an old writer on SQLite, or a non-object
// value) cannot have one key removed, so it becomes an empty object: it may
// hold the same data under no recognisable key.
func (s *Store) activityMetadataScrubExpr() string {
	if s.dialect.Driver() == DriverPostgres {
		keys := make([]string, len(activityPersonalMetadataKeys))
		for i, k := range activityPersonalMetadataKeys {
			keys[i] = "'" + k + "'"
		}
		return `CASE WHEN jsonb_typeof(metadata) = 'object' THEN metadata - ARRAY[` +
			strings.Join(keys, ", ") + `]::text[] ELSE '{}'::jsonb END`
	}
	paths := make([]string, len(activityPersonalMetadataKeys))
	for i, k := range activityPersonalMetadataKeys {
		paths[i] = "'$." + k + "'"
	}
	// CASE, not AND: SQLite does not promise to evaluate json_valid before
	// json_type, and json_type raises an error on malformed JSON.
	return `CASE WHEN json_valid(metadata) THEN CASE WHEN json_type(metadata) = 'object' THEN json_remove(metadata, ` +
		strings.Join(paths, ", ") + `) ELSE '{}' END ELSE '{}' END`
}

// scrubUserActivitiesTxCtx removes a deleted account's personal data from
// activities, in the deleting transaction.
//
//  1. Every row with user_id = userID keeps its place in the history, but its
//     ip_address, user_agent and user_id become NULL and the personal metadata
//     keys go. Nulling user_id here is what the ON DELETE SET NULL foreign key
//     would do at DELETE FROM users.
//  2. Workspace-less rows whose metadata email is the account's email, compared
//     the way the users table normalises it (strings.TrimSpace, then
//     strings.ToLower), lose the same keys. Failed sign-in attempts for the
//     address carry no user_id, so step 1 cannot reach them. Where the row
//     has no user_id (step 1 has already nulled this account's) its IP and
//     user agent go too; a row another account wrote (an admin acting on
//     this address) keeps that account's IP and user agent and loses only
//     the address.
//
// Workspace rows matched only by email are not touched here.
func (s *Store) scrubUserActivitiesTxCtx(ctx context.Context, tx *sql.Tx, userID string) error {
	if userID == "" {
		// An empty id would match every unattributed row. Refuse instead.
		return fmt.Errorf("activities: scrub user: no user id")
	}
	var email string
	err := tx.QueryRowContext(ctx, s.q(`SELECT email FROM users WHERE id = ?`), userID).Scan(&email)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("activities: scrub user: read email: %w", err)
	}

	if _, err := tx.ExecContext(ctx, s.q(`
		UPDATE activities
		SET ip_address = NULL, user_agent = NULL, user_id = NULL,
		    metadata = `+s.activityMetadataScrubExpr()+`
		WHERE user_id = ?
	`), userID); err != nil {
		return fmt.Errorf("activities: scrub user rows: %w", err)
	}

	if _, err := tx.ExecContext(ctx, s.q(`UPDATE activities SET subject_user_id = NULL WHERE subject_user_id = ?`), userID); err != nil {
		return fmt.Errorf("activities: clear subject: %w", err)
	}

	email = normalizeUserEmail(email)
	if email == "" {
		return nil
	}
	ids, err := s.workspacelessActivitiesNamingEmailTx(ctx, tx, email)
	if err != nil {
		return err
	}
	const batch = 200
	for start := 0; start < len(ids); start += batch {
		end := min(start+batch, len(ids))
		args := make([]any, 0, end-start)
		for _, id := range ids[start:end] {
			args = append(args, id)
		}
		marks := strings.TrimSuffix(strings.Repeat("?, ", end-start), ", ")
		if _, err := tx.ExecContext(ctx, s.q(`
			UPDATE activities
			SET ip_address = CASE WHEN user_id IS NULL THEN NULL ELSE ip_address END,
			    user_agent = CASE WHEN user_id IS NULL THEN NULL ELSE user_agent END,
			    metadata = `+s.activityMetadataScrubExpr()+`
			WHERE id IN (`+marks+`)
		`), args...); err != nil {
			return fmt.Errorf("activities: scrub rows naming the email: %w", err)
		}
	}
	return nil
}

// normalizeUserEmail is the normalisation every users.email write applies.
func normalizeUserEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// workspacelessActivitiesNamingEmailTx returns, in ascending id order (the
// order the caller locks them in), the workspace-less activities rows whose
// metadata email normalises to email.
//
// SQL narrows the scan and Go decides. SQL LOWER and TRIM fold ASCII letters
// and strip spaces only, while strings.ToLower folds every Unicode letter
// (the Kelvin sign becomes k) and strings.TrimSpace strips every Unicode
// space. For a value made only of printable ASCII the two agree, so the SQL
// equality is exact there; any value with another character is also fetched
// and compared in Go. Postgres LOWER runs under the C collation so a
// database locale (Turkish dotless i) cannot fold ASCII differently.
func (s *Store) workspacelessActivitiesNamingEmailTx(ctx context.Context, tx *sql.Tx, email string) ([]string, error) {
	var query string
	if s.dialect.Driver() == DriverPostgres {
		query = `
			SELECT id, metadata->>'email' FROM activities
			WHERE workspace_id IS NULL
			  AND jsonb_typeof(metadata->'email') = 'string'
			  AND (LOWER(BTRIM(metadata->>'email', ' ') COLLATE "C") = ?
			       OR (metadata->>'email') ~ '[^ -~]')`
	} else {
		query = `
			SELECT id, e FROM (
				SELECT id, CASE WHEN json_valid(metadata) THEN
					CASE WHEN json_type(metadata, '$.email') = 'text' THEN json_extract(metadata, '$.email') END
				END AS e
				FROM activities
				WHERE workspace_id IS NULL
			)
			WHERE e IS NOT NULL AND (LOWER(TRIM(e)) = ? OR e GLOB '*[^ -~]*')`
	}
	rows, err := tx.QueryContext(ctx, s.q(query), email)
	if err != nil {
		return nil, fmt.Errorf("activities: find rows naming the email: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id, e string
		if err := rows.Scan(&id, &e); err != nil {
			rows.Close()
			return nil, fmt.Errorf("activities: find rows naming the email: %w", err)
		}
		if normalizeUserEmail(e) == email {
			ids = append(ids, id)
		}
	}
	err = rows.Err()
	// Read fully, then write: the cursor is closed before any UPDATE.
	rows.Close()
	if err != nil {
		return nil, fmt.Errorf("activities: find rows naming the email: %w", err)
	}
	sort.Strings(ids)
	return ids, nil
}

// WorkspacelessActivityRetention is how long an activities row with no
// workspace (sign-in, registration, password, token, OAuth and other account
// audit events, each carrying an IP address and user agent) is kept. 90 days
// matches the MCP audit log (mcpAuditRetention in the server package), the
// other per-request audit trail. These rows belong to no workspace, so no
// workspace purge ever removes them.
const WorkspacelessActivityRetention = 90 * 24 * time.Hour

const (
	// workspacelessActivitySweepBatch bounds one DELETE, so a backlog (the
	// first run on an instance with years of auth events) never holds the
	// write lock for one long statement.
	workspacelessActivitySweepBatch = 1000
	// workspacelessActivitySweepMaxBatches bounds one pass; a larger backlog
	// drains over the following passes.
	workspacelessActivitySweepMaxBatches = 20
)

// SweepWorkspacelessActivities deletes workspace-less activities rows older
// than WorkspacelessActivityRetention, in batches, and returns how many it
// deleted.
func (s *Store) SweepWorkspacelessActivities(now time.Time) (int64, error) {
	return s.sweepWorkspacelessActivities(now, workspacelessActivitySweepBatch, workspacelessActivitySweepMaxBatches)
}

func (s *Store) sweepWorkspacelessActivities(now time.Time, batch, maxBatches int) (int64, error) {
	cutoff := now.Add(-WorkspacelessActivityRetention).UTC().Format(time.RFC3339)
	// comments.activity_id references activities without ON DELETE. No writer
	// links a comment to a workspace-less row, but one that did must not stop
	// the sweep for every row behind it, so such a row is skipped.
	query := s.q(`
		DELETE FROM activities WHERE id IN (
			SELECT a.id FROM activities a
			WHERE a.workspace_id IS NULL AND a.created_at < ?
			  AND NOT EXISTS (SELECT 1 FROM comments c WHERE c.activity_id = a.id)
			ORDER BY a.created_at
			LIMIT ?
		)`)
	var total int64
	for i := 0; i < maxBatches; i++ {
		res, err := s.db.Exec(query, cutoff, batch)
		if err != nil {
			return total, fmt.Errorf("sweep workspace-less activities: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, fmt.Errorf("sweep workspace-less activities: %w", err)
		}
		total += n
		if n < int64(batch) {
			break
		}
	}
	return total, nil
}
