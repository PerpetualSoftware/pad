package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/PerpetualSoftware/pad/internal/collections"
	"github.com/PerpetualSoftware/pad/internal/kernelevents"
	"github.com/PerpetualSoftware/pad/internal/models"
)

var (
	ErrAgentClaimNotFound        = errors.New("agent claim not found")
	ErrAgentClaimIneligible      = errors.New("account cannot claim a workspace")
	ErrAgentClaimSecretCollision = errors.New("agent claim secret collision")
)

type AgentClaimInput struct {
	SecretHash     string
	ByCode         bool
	ClaimerID      string
	ClaimerEpoch   int64
	Keep           bool
	EnforceLimits  bool
	TokenExpiresAt *time.Time
}
type AgentClaimResult struct {
	UnclaimedUserID, WorkspaceID, WorkspaceSlug, AgentName                string
	KeptTokenIDs, DeletedTokenIDs, PausedPlaybookIDs, PausedConventionIDs []string
	// Includes start-only demotions as well as items drafted, for after-commit events.
	UpdatedItemIDs   []string
	CollectionsReset int
}
type AgentClaimPreview struct {
	AgentName, WorkspaceName, CreatedAt, ExpiresAt                  string
	ItemCount, PausedPlaybooks, PausedConventions, CollectionsReset int
}

func agentClaimColumn(byCode bool) string {
	if byCode {
		return "claim_code_hash"
	}
	return "claim_token_hash"
}

// LookupAgentClaim neither writes nor consumes the credential.
func (s *Store) LookupAgentClaim(secretHash string, byCode bool, at time.Time) (*AgentClaimPreview, error) {
	var out AgentClaimPreview
	var ws string
	err := s.db.QueryRow(s.q(`SELECT s.workspace_id,s.agent_name,s.created_at,s.expires_at,w.name
 FROM agent_signups s JOIN users u ON u.id=s.user_id JOIN workspaces w ON w.id=s.workspace_id
 WHERE s.`+agentClaimColumn(byCode)+`=? AND s.expires_at>? AND u.disabled_at IS NULL
 AND u.unclaimed_until IS NOT NULL AND w.deleted_at IS NULL AND w.owner_id=s.user_id`), secretHash, signupTime(at)).Scan(&ws, &out.AgentName, &out.CreatedAt, &out.ExpiresAt, &out.WorkspaceName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := s.db.QueryRow(s.q(`SELECT COUNT(*) FROM items WHERE workspace_id=? AND deleted_at IS NULL`), ws).Scan(&out.ItemCount); err != nil {
		return nil, err
	}
	plan, err := s.agentClaimPauseTargetsQ(s.db, ws)
	if err != nil {
		return nil, err
	}
	out.PausedConventions, out.PausedPlaybooks = plan.counts()
	out.CollectionsReset = len(plan.collections)
	return &out, nil
}
func (s *Store) RotateAgentClaimSecrets(userID, tokenHash, codeHash string, at time.Time) (time.Time, error) {
	var expires string
	err := s.db.QueryRow(s.q(`UPDATE agent_signups SET claim_token_hash=?,claim_code_hash=?
 WHERE user_id=? AND expires_at>? AND EXISTS (SELECT 1 FROM users WHERE id=? AND unclaimed_until IS NOT NULL AND disabled_at IS NULL)
 RETURNING expires_at`), tokenHash, codeHash, userID, signupTime(at), userID).Scan(&expires)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, ErrAgentClaimNotFound
	}
	if isUniqueViolation(err) {
		return time.Time{}, ErrAgentClaimSecretCollision
	}
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339, expires)
}

// Every entry is workspace-scoped. The schema guard requires a disposition
// for every user reference and ties the content classifications to this list.
var agentClaimRepoint = []struct{ Table, Column, SQL string }{
	{"items", "created_by_user_id", `UPDATE items SET created_by_user_id=?,created_by='agent' WHERE workspace_id=? AND created_by_user_id=?`},
	{"items", "last_modified_by_user_id", `UPDATE items SET last_modified_by_user_id=?,last_modified_by='agent' WHERE workspace_id=? AND last_modified_by_user_id=?`},
	{"items", "assigned_user_id", `UPDATE items SET assigned_user_id=? WHERE workspace_id=? AND assigned_user_id=?`},
	{"items", "lease_user_id", `UPDATE items SET lease_user_id=? WHERE workspace_id=? AND lease_user_id=?`},
	{"comments", "user_id", `UPDATE comments SET user_id=?,created_by='agent' WHERE workspace_id=? AND user_id=?`},
	{"comment_reactions", "user_id", `UPDATE comment_reactions SET user_id=?,actor='agent' WHERE comment_id IN (SELECT id FROM comments WHERE workspace_id=?) AND user_id=?`},
	{"item_links", "user_id", `UPDATE item_links SET user_id=?,created_by='agent' WHERE workspace_id=? AND user_id=?`},
	{"item_versions", "user_id", `UPDATE item_versions SET user_id=?,created_by='agent' WHERE item_id IN (SELECT id FROM items WHERE workspace_id=?) AND user_id=?`},
	{"activities", "user_id", `UPDATE activities SET user_id=?,actor='agent' WHERE workspace_id=? AND user_id=?`},
	{"agent_roles", "park_set_by_user_id", `UPDATE agent_roles SET park_set_by_user_id=? WHERE workspace_id=? AND park_set_by_user_id=?`},
	{"attachments", "uploaded_by", `UPDATE attachments SET uploaded_by=? WHERE workspace_id=? AND uploaded_by=?`},
	{"item_verifications", "user_id", `UPDATE item_verifications SET user_id=?,created_by='agent',agent_name=CASE WHEN agent_name='' THEN ? ELSE agent_name END WHERE workspace_id=? AND user_id=?`},
	{"milestone_children", "added_by", `UPDATE milestone_children SET added_by=? WHERE workspace_id=? AND added_by=?`},
	{"milestone_children", "removed_by", `UPDATE milestone_children SET removed_by=? WHERE workspace_id=? AND removed_by=?`},
	// SetForecast uses actorKindOf: the stored values are user and agent.
	{"schedule_forecasts", "set_by", `UPDATE schedule_forecasts SET set_by=?,set_by_kind='agent' WHERE workspace_id=? AND set_by=?`},
	{"schedule_forecast_events", "set_by", `UPDATE schedule_forecast_events SET set_by=?,set_by_kind='agent' WHERE workspace_id=? AND set_by=?`},
	{"item_workspace_moves", "created_by", `UPDATE item_workspace_moves SET created_by=? WHERE (source_workspace_id=? OR target_workspace_id=?) AND created_by=?`},
}

// Each retry is one transaction with no externally visible effects before commit.
func (s *Store) ClaimAgentSignup(in AgentClaimInput) (*AgentClaimResult, error) {
	var res *AgentClaimResult
	var injected int
	err := s.retryOnDeadlock("agent_claim", func() error { var err error; res, err = s.claimAgentSignupOnce(in, &injected); return err })
	return res, err
}
func (s *Store) claimAgentSignupOnce(in AgentClaimInput, injected *int) (*AgentClaimResult, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	pg := s.dialect.Driver() == DriverPostgres
	if pg {
		if _, err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtext('pad:account-deletion'))`); err != nil {
			return nil, err
		}
	}
	col := agentClaimColumn(in.ByCode)
	var prov, ws string
	err = tx.QueryRow(s.q(`SELECT user_id,workspace_id FROM agent_signups WHERE `+col+`=? AND expires_at>?`), in.SecretHash, signupTime(time.Now())).Scan(&prov, &ws)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAgentClaimNotFound
	}
	if err != nil {
		return nil, err
	}
	if in.EnforceLimits {
		keys := []string{prov, in.ClaimerID}
		sort.Strings(keys)
		for _, key := range keys {
			if err := s.acquirePlanLimitLock(tx, key, "storage_bytes"); err != nil {
				return nil, err
			}
		}
	}
	res := &AgentClaimResult{}
	err = tx.QueryRow(s.q(`DELETE FROM agent_signups WHERE `+col+`=? AND expires_at>? RETURNING user_id,workspace_id,agent_name`), in.SecretHash, signupTime(time.Now())).Scan(&res.UnclaimedUserID, &res.WorkspaceID, &res.AgentName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAgentClaimNotFound
	}
	if err != nil {
		return nil, err
	}
	if res.UnclaimedUserID != prov || res.WorkspaceID != ws {
		return nil, ErrAgentClaimNotFound
	}
	if err := s.acquireWorkspaceSeqLock(tx, ws); err != nil {
		return nil, err
	}
	q := `SELECT CASE WHEN disabled_at IS NULL THEN 0 ELSE 1 END,COALESCE(unclaimed_until,''),kind FROM users WHERE id=?`
	if pg {
		q += ` FOR UPDATE`
	}
	var disabled int
	var unclaimed, kind string
	err = tx.QueryRow(s.q(q), prov).Scan(&disabled, &unclaimed, &kind)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAgentClaimNotFound
	}
	if err != nil {
		return nil, err
	}
	if disabled != 0 || unclaimed == "" || kind != models.UserKindHuman {
		return nil, ErrAgentClaimNotFound
	}
	q = `SELECT CASE WHEN disabled_at IS NULL THEN 0 ELSE 1 END,kind,credential_epoch,COALESCE(email_verified_at,''),COALESCE(unclaimed_until,'') FROM users WHERE id=?`
	if pg {
		q += ` FOR NO KEY UPDATE`
	}
	var epoch int64
	var verified string
	err = tx.QueryRow(s.q(q), in.ClaimerID).Scan(&disabled, &kind, &epoch, &verified, &unclaimed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUserDisabled
	}
	if err != nil {
		return nil, err
	}
	if disabled != 0 {
		return nil, ErrUserDisabled
	}
	if epoch != in.ClaimerEpoch {
		return nil, ErrCredentialsChanged
	}
	if kind != models.UserKindHuman || unclaimed != "" || verified == "" || in.ClaimerID == prov {
		return nil, ErrAgentClaimIneligible
	}
	ts := now()
	err = tx.QueryRow(s.q(`UPDATE workspaces SET owner_id=?,updated_at=? WHERE id=? AND owner_id=? AND deleted_at IS NULL RETURNING slug`), in.ClaimerID, ts, ws, prov).Scan(&res.WorkspaceSlug)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAgentClaimNotFound
	}
	if err != nil {
		return nil, err
	}
	if in.EnforceLimits {
		if err := s.agentClaimLimitsTx(tx, in, prov, ws); err != nil {
			return nil, err
		}
	}
	changed, err := tx.Exec(s.q(`UPDATE workspace_members SET user_id=?,role='owner' WHERE workspace_id=? AND user_id=?`), in.ClaimerID, ws, prov)
	if err != nil {
		return nil, err
	}
	if n, err := changed.RowsAffected(); err != nil || n != 1 {
		return nil, fmt.Errorf("agent claim: owner membership missing: %w", err)
	}
	if _, err := tx.Exec(s.q(`DELETE FROM member_collection_access WHERE workspace_id=? AND user_id=?`), ws, prov); err != nil {
		return nil, err
	}
	if err := s.emitMemberEventTx(tx, kernelevents.MemberJoined, ws, in.ClaimerID, "owner", ts); err != nil {
		return nil, err
	}
	if err := s.lockCommentsRootFirstTx(tx, "user_id", prov); err != nil {
		return nil, err
	}
	for _, r := range agentClaimRepoint {
		args := []any{in.ClaimerID, ws, prov}
		if r.Table == "item_verifications" {
			args = []any{in.ClaimerID, res.AgentName, ws, prov}
		}
		if r.Table == "item_workspace_moves" {
			args = []any{in.ClaimerID, ws, ws, prov}
		}
		if _, err := tx.Exec(s.q(r.SQL), args...); err != nil {
			return nil, fmt.Errorf("agent claim: re-point %s.%s: %w", r.Table, r.Column, err)
		}
	}
	q = `DELETE FROM api_tokens WHERE user_id=? RETURNING id`
	args := []any{prov}
	if in.Keep {
		var expiry any
		if in.TokenExpiresAt != nil {
			expiry = in.TokenExpiresAt.UTC().Format(time.RFC3339)
		}
		q = `UPDATE api_tokens SET user_id=?,name=?,expires_at=? WHERE user_id=? AND workspace_id=? RETURNING id`
		args = []any{in.ClaimerID, "Agent: " + res.AgentName, expiry, prov, ws}
	}
	rows, err := tx.Query(s.q(q), args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		if in.Keep {
			res.KeptTokenIDs = append(res.KeptTokenIDs, id)
		} else {
			res.DeletedTokenIDs = append(res.DeletedTokenIDs, id)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	plan, err := s.agentClaimPauseTargetsQ(tx, ws)
	if err != nil {
		return nil, err
	}
	if err := s.applyAgentClaimPauseTx(tx, ws, ts, plan, res); err != nil {
		return nil, err
	}
	if err := s.eraseUserTx(tx, prov); err != nil {
		return nil, err
	}
	if err := s.injectedDeadlock("agent_claim", injected); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, &commitStepError{err: err}
	}
	return res, nil
}
func (s *Store) agentClaimLimitsTx(tx *sql.Tx, in AgentClaimInput, prov, ws string) error {
	over := func(r *LimitResult, extra int) error {
		if r.Limit >= 0 && r.Current+extra > r.Limit {
			r.Allowed = false
			return &PlanLimitError{Result: *r}
		}
		return nil
	}
	r, err := s.checkUserLimitOn(tx, in.ClaimerID, "workspaces")
	if err != nil {
		return err
	}
	if err := over(r, 0); err != nil {
		return err
	}
	if in.Keep {
		var n int
		if err := tx.QueryRow(s.q(`SELECT COUNT(*) FROM api_tokens WHERE user_id=? AND workspace_id=?`), prov, ws).Scan(&n); err != nil {
			return err
		}
		r, err := s.checkUserLimitOn(tx, in.ClaimerID, "api_tokens")
		if err != nil {
			return err
		}
		if err := over(r, n); err != nil {
			return err
		}
	}
	for _, feature := range []string{"items_per_workspace", "members_per_workspace"} {
		r, err := s.checkLimitOn(tx, ws, feature)
		if err != nil {
			return err
		}
		if err := over(r, 0); err != nil {
			return err
		}
	}
	info, owner, err := s.workspaceStorageInfoQ(tx, ws)
	if err != nil {
		return err
	}
	if info.LimitBytes >= 0 && info.UsedBytes > info.LimitBytes {
		r := LimitResult{Allowed: false, Feature: "storage_bytes", Limit: int(info.LimitBytes), Current: int(info.UsedBytes), Plan: info.Plan, Scope: info.Scope}
		if owner != nil {
			r.PayerID = owner.ID
			r.PayerName = owner.Name
		}
		return &PlanLimitError{Result: r}
	}
	return nil
}

type pauseTarget struct {
	ID                      string
	Seq                     int64
	NewFields, Change, Kind string
	Drafted                 bool
}
type agentClaimCollectionReset struct{ ID, Traits, Schema string }
type agentClaimPausePlan struct {
	items       []pauseTarget
	collections []agentClaimCollectionReset
}

func (p agentClaimPausePlan) counts() (conventions, playbooks int) {
	for _, it := range p.items {
		if !it.Drafted {
			continue
		}
		if it.Kind == "convention" {
			conventions++
		} else {
			playbooks++
		}
	}
	return
}

// Canonical status definitions come from the same definitions as templates.
// Only the status field is replaced; all other schema fields remain opaque.
func agentClaimStatusSchema(raw, slug string) (string, bool, error) {
	var status models.FieldDef
	for _, coll := range collections.Defaults() {
		if coll.Slug == slug {
			for _, f := range coll.Schema.Fields {
				if f.Key == "status" {
					status = f
				}
			}
		}
	}
	if status.Key == "" {
		return "", false, fmt.Errorf("agent claim: no canonical status for %s", slug)
	}
	var schema map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &schema); err != nil {
		return "", false, err
	}
	var fields []json.RawMessage
	if err := json.Unmarshal(schema["fields"], &fields); err != nil {
		return "", false, err
	}
	canonical, err := json.Marshal(status)
	if err != nil {
		return "", false, err
	}
	found := false
	changed := false
	for i, f := range fields {
		var field map[string]any
		if err := models.DecodeJSONKeepingNumbers(f, &field); err != nil {
			return "", false, err
		}
		if field["key"] != "status" {
			continue
		}
		found = true
		var want map[string]any
		if err := models.DecodeJSONKeepingNumbers(canonical, &want); err != nil {
			return "", false, err
		}
		if !reflect.DeepEqual(field, want) {
			fields[i] = canonical
			changed = true
		}
	}
	if !found {
		fields = append(fields, canonical)
		changed = true
	}
	if !changed {
		return raw, false, nil
	}
	schema["fields"], err = json.Marshal(fields)
	if err != nil {
		return "", false, err
	}
	out, err := json.Marshal(schema)
	return string(out), true, err
}

// Includes archived collections and deleted items. Only the oldest collection
// of each first-party kind keeps behavior; every other collection becomes inert.
func (s *Store) agentClaimPauseTargetsQ(q Queryer, ws string) (agentClaimPausePlan, error) {
	plan := agentClaimPausePlan{}
	rows, err := q.Query(s.q(`SELECT id,slug,traits,schema FROM collections WHERE workspace_id=? ORDER BY created_at,id`), ws)
	if err != nil {
		return plan, err
	}
	type coll struct {
		id, slug, raw, schema string
		traits                models.CollectionTraits
	}
	var colls []coll
	for rows.Next() {
		var c coll
		if err := rows.Scan(&c.id, &c.slug, &c.raw, &c.schema); err != nil {
			rows.Close()
			return plan, err
		}
		c.traits, err = models.ParseCollectionTraits(c.raw)
		if err != nil {
			rows.Close()
			return plan, err
		}
		colls = append(colls, c)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return plan, err
	}
	kept := map[string]bool{}
	for _, c := range colls {
		kind := ""
		if c.traits.ArtifactKind != nil {
			kind = c.traits.ArtifactKind.Kind
		}
		canonical := models.CollectionTraits{}
		schema := c.schema
		schemaChanged := false
		if (kind == "convention" || kind == "playbook") && !kept[kind] {
			kept[kind] = true
			slug := kind + "s"
			canonical = collections.CanonicalTraitsForSlug(slug)
			schema, schemaChanged, err = agentClaimStatusSchema(c.schema, slug)
			if err != nil {
				return plan, err
			}
		} else {
			kind = ""
		}
		if !reflect.DeepEqual(c.traits, canonical) || schemaChanged {
			raw, err := canonical.JSON()
			if err != nil {
				return plan, err
			}
			plan.collections = append(plan.collections, agentClaimCollectionReset{c.id, raw, schema})
		}
		itemKind := kind
		// Client reads resolve instruction collections by name, including the singular.
		if itemKind == "" {
			switch c.slug {
			case "conventions", "convention":
				itemKind = "convention"
			case "playbooks", "playbook":
				itemKind = "playbook"
			}
		}
		if itemKind == "" {
			continue
		}
		rows, err := q.Query(s.q(`SELECT id,seq,fields FROM items WHERE workspace_id=? AND collection_id=? ORDER BY id`), ws, c.id)
		if err != nil {
			return plan, err
		}
		for rows.Next() {
			it := pauseTarget{Kind: itemKind}
			var raw string
			if err := rows.Scan(&it.ID, &it.Seq, &raw); err != nil {
				rows.Close()
				return plan, err
			}
			fields := map[string]any{}
			if err := models.DecodeJSONKeepingNumbers([]byte(raw), &fields); err != nil {
				rows.Close()
				return plan, err
			}
			if fields == nil {
				fields = map[string]any{}
			}
			var changes []string
			status, _ := fields["status"].(string)
			if status != "draft" && status != "disabled" && status != "deprecated" {
				fields["status"] = "draft"
				it.Drafted = true
				changes = append(changes, "status: "+status+" → draft")
			}
			if itemKind == "playbook" && fields["start"] == "run" {
				fields["start"] = "offer"
				changes = append(changes, "start: run → offer")
			}
			if len(changes) == 0 {
				continue
			}
			encoded, err := json.Marshal(fields)
			if err != nil {
				rows.Close()
				return plan, err
			}
			it.NewFields = string(encoded)
			it.Change = strings.Join(changes, "; ")
			plan.items = append(plan.items, it)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return plan, err
		}
	}
	return plan, nil
}
func (s *Store) applyAgentClaimPauseTx(tx *sql.Tx, ws, ts string, plan agentClaimPausePlan, res *AgentClaimResult) error {
	for _, it := range plan.items {
		r, err := tx.Exec(s.q(`UPDATE items SET fields=?,seq=`+nextWorkspaceSeqSubquery+`,updated_at=? WHERE id=? AND workspace_id=? AND seq=?`), it.NewFields, ws, ts, it.ID, ws, it.Seq)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("agent claim: pause target changed under seq lock")
		}
		var seq int64
		if err := tx.QueryRow(s.q(`SELECT seq FROM items WHERE id=?`), it.ID).Scan(&seq); err != nil {
			return err
		}
		meta, err := json.Marshal(map[string]any{"changes": it.Change, "reason": "agent_claim", ActivityMetaPrevSeq: it.Seq, ActivityMetaSeq: seq})
		if err != nil {
			return err
		}
		if _, err := s.createActivityQ(tx, models.Activity{WorkspaceID: ws, DocumentID: it.ID, Action: "updated", Actor: "system", Source: "system", Metadata: string(meta)}); err != nil {
			return err
		}
		res.UpdatedItemIDs = append(res.UpdatedItemIDs, it.ID)
		if it.Drafted {
			if it.Kind == "convention" {
				res.PausedConventionIDs = append(res.PausedConventionIDs, it.ID)
			} else {
				res.PausedPlaybookIDs = append(res.PausedPlaybookIDs, it.ID)
			}
		}
	}
	// Clear changed declarations before installing canonical ones, so a routing
	// declaration on another collection cannot trip the existing unique index.
	for _, c := range plan.collections {
		if _, err := tx.Exec(s.q(`UPDATE collections SET traits='{}' WHERE id=? AND workspace_id=?`), c.ID, ws); err != nil {
			return err
		}
	}
	for _, c := range plan.collections {
		if _, err := tx.Exec(s.q(`UPDATE collections SET traits=?,schema=?,updated_at=? WHERE id=? AND workspace_id=?`), c.Traits, c.Schema, ts, c.ID, ws); err != nil {
			return err
		}
	}
	res.CollectionsReset = len(plan.collections)
	return nil
}
