package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func (s *Store) CreateAgentRole(workspaceID string, input models.AgentRoleCreate) (*models.AgentRole, error) {
	id := newID()
	ts := now()

	slug := input.Slug
	if slug == "" {
		slug = slugify(input.Name)
	}
	if slug == "" {
		slug = "role"
	}
	slug, err := s.uniqueSlug("agent_roles", "workspace_id", workspaceID, slug)
	if err != nil {
		return nil, fmt.Errorf("unique slug: %w", err)
	}

	_, err = s.db.Exec(s.q(`
		INSERT INTO agent_roles (id, workspace_id, slug, name, description, icon, tools, sort_order, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?)
	`), id, workspaceID, slug, input.Name, input.Description, input.Icon, input.Tools, ts, ts)
	if err != nil {
		return nil, fmt.Errorf("create agent role: %w", err)
	}

	return s.GetAgentRole(workspaceID, id)
}

func (s *Store) GetAgentRole(workspaceID, idOrSlug string) (*models.AgentRole, error) {
	var role models.AgentRole
	var createdAt, updatedAt string
	var parkMode string
	var parkSortOrder sql.NullInt64
	var parkSetAt, parkSetByUserID, parkSetBy sql.NullString
	var parkSeq int

	err := s.db.QueryRow(s.q(`
		SELECT r.id, r.workspace_id, r.slug, r.name, r.description, r.icon, r.tools, r.sort_order,
		       r.created_at, r.updated_at,
		       r.park_mode, r.park_sort_order, r.park_set_at, r.park_set_by_user_id, r.park_seq,
		       (SELECT CASE WHEN u.name <> '' THEN u.name ELSE u.username END FROM users u WHERE u.id = r.park_set_by_user_id)
		FROM agent_roles r
		WHERE r.workspace_id = ? AND (r.id = ? OR r.slug = ?)
	`), workspaceID, idOrSlug, idOrSlug).Scan(
		&role.ID, &role.WorkspaceID, &role.Slug, &role.Name, &role.Description,
		&role.Icon, &role.Tools, &role.SortOrder, &createdAt, &updatedAt,
		&parkMode, &parkSortOrder, &parkSetAt, &parkSetByUserID, &parkSeq, &parkSetBy,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get agent role: %w", err)
	}

	role.CreatedAt = parseTime(createdAt)
	role.UpdatedAt = parseTime(updatedAt)
	role.Park = buildRolePark(parkMode, parkSortOrder, parkSetAt, parkSetByUserID, parkSetBy, parkSeq)
	return &role, nil
}

func (s *Store) ListAgentRoles(workspaceID string) ([]models.AgentRole, error) {
	// item_count leaves out a soft-deleted collection's items: the role board
	// lists its items through ListItems, which does (BUG-3425), and the count
	// must agree. The check sits in the LEFT JOIN's ON so a role with no
	// items still lists. (A comment inside this SQL broke it on Postgres.)
	rows, err := s.db.Query(s.q(`
		SELECT r.id, r.workspace_id, r.slug, r.name, r.description, r.icon, r.tools, r.sort_order,
		       r.created_at, r.updated_at,
		       r.park_mode, r.park_sort_order, r.park_set_at, r.park_set_by_user_id, r.park_seq,
		       (SELECT CASE WHEN u.name <> '' THEN u.name ELSE u.username END FROM users u WHERE u.id = r.park_set_by_user_id),
		       COUNT(i.id) as item_count
		FROM agent_roles r
		LEFT JOIN items i ON i.agent_role_id = r.id AND i.deleted_at IS NULL
			AND EXISTS (SELECT 1 FROM collections rc WHERE rc.id = i.collection_id AND rc.deleted_at IS NULL)
		WHERE r.workspace_id = ?
		GROUP BY r.id
		ORDER BY r.sort_order ASC, r.name ASC
	`), workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list agent roles: %w", err)
	}
	defer rows.Close()

	var roles []models.AgentRole
	for rows.Next() {
		var role models.AgentRole
		var createdAt, updatedAt string
		var parkMode string
		var parkSortOrder sql.NullInt64
		var parkSetAt, parkSetByUserID, parkSetBy sql.NullString
		var parkSeq int
		if err := rows.Scan(
			&role.ID, &role.WorkspaceID, &role.Slug, &role.Name, &role.Description,
			&role.Icon, &role.Tools, &role.SortOrder, &createdAt, &updatedAt,
			&parkMode, &parkSortOrder, &parkSetAt, &parkSetByUserID, &parkSeq, &parkSetBy,
			&role.ItemCount,
		); err != nil {
			return nil, err
		}
		role.CreatedAt = parseTime(createdAt)
		role.UpdatedAt = parseTime(updatedAt)
		role.Park = buildRolePark(parkMode, parkSortOrder, parkSetAt, parkSetByUserID, parkSetBy, parkSeq)
		roles = append(roles, role)
	}
	if roles == nil {
		roles = []models.AgentRole{}
	}
	return roles, rows.Err()
}

// ListAgentRolesForOverviewQ returns the workspace's agent roles and their raw
// park state (without item_count or park setter display names) in one query.
func (s *Store) ListAgentRolesForOverviewQ(q Queryer, workspaceID string) ([]models.AgentRole, error) {
	rows, err := q.Query(s.q(`
		SELECT id, workspace_id, slug, name, description, icon, tools, sort_order,
		       created_at, updated_at,
		       park_mode, park_sort_order, park_set_at, park_set_by_user_id, park_seq
		FROM agent_roles
		WHERE workspace_id = ?
		ORDER BY sort_order ASC, name ASC
	`), workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list agent roles for overview: %w", err)
	}
	defer rows.Close()

	var roles []models.AgentRole
	for rows.Next() {
		var role models.AgentRole
		var createdAt, updatedAt string
		var parkMode string
		var parkSortOrder sql.NullInt64
		var parkSetAt, parkSetByUserID sql.NullString
		var parkSeq int
		if err := rows.Scan(
			&role.ID, &role.WorkspaceID, &role.Slug, &role.Name, &role.Description,
			&role.Icon, &role.Tools, &role.SortOrder, &createdAt, &updatedAt,
			&parkMode, &parkSortOrder, &parkSetAt, &parkSetByUserID, &parkSeq,
		); err != nil {
			return nil, err
		}
		role.CreatedAt = parseTime(createdAt)
		role.UpdatedAt = parseTime(updatedAt)
		role.Park = buildRolePark(parkMode, parkSortOrder, parkSetAt, parkSetByUserID, sql.NullString{}, parkSeq)
		roles = append(roles, role)
	}
	if roles == nil {
		roles = []models.AgentRole{}
	}
	return roles, rows.Err()
}

func (s *Store) UpdateAgentRole(workspaceID, id string, input models.AgentRoleUpdate) (*models.AgentRole, error) {
	existing, err := s.GetAgentRole(workspaceID, id)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, nil
	}

	ts := now()
	sets := []string{"updated_at = ?"}
	args := []interface{}{ts}

	if input.Name != nil {
		sets = append(sets, "name = ?")
		args = append(args, *input.Name)
	}
	if input.Slug != nil {
		sets = append(sets, "slug = ?")
		args = append(args, *input.Slug)
	}
	if input.Description != nil {
		sets = append(sets, "description = ?")
		args = append(args, *input.Description)
	}
	if input.Icon != nil {
		sets = append(sets, "icon = ?")
		args = append(args, *input.Icon)
	}
	if input.Tools != nil {
		sets = append(sets, "tools = ?")
		args = append(args, *input.Tools)
	}
	if input.SortOrder != nil {
		sets = append(sets, "sort_order = ?")
		args = append(args, *input.SortOrder)
	}

	args = append(args, existing.ID)
	query := fmt.Sprintf("UPDATE agent_roles SET %s WHERE id = ?", strings.Join(sets, ", "))
	_, err = s.db.Exec(s.q(query), args...)
	if err != nil {
		return nil, fmt.Errorf("update agent role: %w", err)
	}

	return s.GetAgentRole(workspaceID, existing.ID)
}

func (s *Store) DeleteAgentRole(workspaceID, id string) error {
	result, err := s.db.Exec(s.q(`
		DELETE FROM agent_roles WHERE workspace_id = ? AND (id = ? OR slug = ?)
	`), workspaceID, id, id)
	if err != nil {
		return fmt.Errorf("delete agent role: %w", err)
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// RoleBreakdown is a summary of items per role for the dashboard.
type RoleBreakdown struct {
	RoleID    *string  `json:"role_id"`
	RoleName  string   `json:"role_name"`
	RoleSlug  string   `json:"role_slug"`
	RoleIcon  string   `json:"role_icon"`
	Tools     string   `json:"tools"`
	ItemCount int      `json:"item_count"`
	Users     []string `json:"assigned_users"`
}

// GetRoleBreakdown returns item counts and assigned users grouped by agent role.
// Includes an entry for unassigned items (role_id = nil).
func (s *Store) GetRoleBreakdown(workspaceID string) ([]RoleBreakdown, error) {
	// Get all roles first (even those with 0 items)
	roles, err := s.ListAgentRoles(workspaceID)
	if err != nil {
		return nil, err
	}

	// Count non-terminal items per role using each collection's own
	// configured done field (board_group_by, defaulting to status). The
	// expression becomes an OR of per-collection clauses; negating
	// filters to items that are NOT in a terminal state.
	// Items of a reference collection (PLAN-3535) are not open work and
	// stay out of the counts too.
	filters := s.doneFiltersForWorkspace(workspaceID)
	doneExpr, doneArgs := s.buildChildrenDoneExpr(filters, "i")
	refExpr, refArgs := buildReferenceExpr(filters, "i")
	roleCountArgs := append(append([]any{workspaceID}, doneArgs...), refArgs...)
	groupConcatUsers := s.dialect.GroupConcat("u.name", true)
	rows, err := s.db.Query(s.q(fmt.Sprintf(`
		SELECT i.agent_role_id, COUNT(*) as cnt, %s as users
		FROM items i
		JOIN collections rc ON rc.id = i.collection_id AND rc.deleted_at IS NULL
		LEFT JOIN users u ON u.id = i.assigned_user_id
		WHERE i.workspace_id = ? AND i.deleted_at IS NULL
		  AND NOT %s
		  AND NOT %s
		GROUP BY i.agent_role_id
	`, groupConcatUsers, doneExpr, refExpr)), roleCountArgs...)
	if err != nil {
		return nil, fmt.Errorf("role breakdown: %w", err)
	}
	defer rows.Close()

	type countRow struct {
		roleID *string
		count  int
		users  string
	}
	counts := make(map[string]countRow) // key: role ID or ""
	var unassigned countRow

	for rows.Next() {
		var roleID *string
		var cnt int
		var users *string
		if err := rows.Scan(&roleID, &cnt, &users); err != nil {
			return nil, err
		}
		u := ""
		if users != nil {
			u = *users
		}
		if roleID == nil {
			unassigned = countRow{nil, cnt, u}
		} else {
			counts[*roleID] = countRow{roleID, cnt, u}
		}
	}

	var result []RoleBreakdown
	for _, role := range roles {
		cr := counts[role.ID]
		var userList []string
		if cr.users != "" {
			userList = strings.Split(cr.users, ",")
		}
		roleID := role.ID // local copy to avoid pointer to range variable
		result = append(result, RoleBreakdown{
			RoleID:    &roleID,
			RoleName:  role.Name,
			RoleSlug:  role.Slug,
			RoleIcon:  role.Icon,
			Tools:     role.Tools,
			ItemCount: cr.count,
			Users:     userList,
		})
	}

	// Add unassigned. BUG-987 bug 14: previously the unassigned row
	// was emitted with empty role_name + role_slug, which downstream
	// consumers parsed as a "phantom" entry — visually misleading
	// (appeared as a blank row with item_count > 0) and forced clients
	// to special-case empty strings as "unassigned." Use explicit
	// "Unassigned" / "unassigned" so the entry is self-describing,
	// while still keeping role_id null so it's distinguishable from
	// a real role with that slug (none can exist — `unassigned` is
	// reserved by virtue of role_id being nil).
	if unassigned.count > 0 {
		var userList []string
		if unassigned.users != "" {
			userList = strings.Split(unassigned.users, ",")
		}
		result = append(result, RoleBreakdown{
			RoleID:    nil,
			RoleName:  "Unassigned",
			RoleSlug:  "unassigned",
			RoleIcon:  "",
			ItemCount: unassigned.count,
			Users:     userList,
		})
	}

	return result, rows.Err()
}

// RoleBoardLane represents a single lane in the role board view.
type RoleBoardLane struct {
	Role  *models.AgentRole `json:"role"` // nil for unassigned
	Items []models.Item     `json:"items"`
	Users []string          `json:"assigned_users"`
}

// RoleBoardParams configures the role board query.
type RoleBoardParams struct {
	AssignedUserID string
	CollectionIDs  []string // permission filter: restrict to these collection IDs (nil = no filter)
	ItemIDs        []string // permission filter: additionally allow these specific item IDs (for item-level grants)
}

// GetRoleBoardItems returns non-terminal items across all collections, grouped by role.
func (s *Store) GetRoleBoardItems(workspaceID string, params RoleBoardParams) ([]RoleBoardLane, error) {
	// Get all roles
	roles, err := s.ListAgentRoles(workspaceID)
	if err != nil {
		return nil, err
	}

	// Fetch all non-archived items
	listParams := models.ItemListParams{
		IncludeArchived: false,
		CollectionIDs:   params.CollectionIDs,
		ItemIDs:         params.ItemIDs,
	}
	if params.AssignedUserID != "" {
		listParams.AssignedUserID = params.AssignedUserID
	}
	allItems, err := s.ListItems(workspaceID, listParams)
	if err != nil {
		return nil, err
	}

	// Filter out terminal-state items using each collection's configured
	// done field. buildCollectionDoneContextMap loads (schema, settings)
	// for every collection in the workspace once so we don't re-parse
	// per item.
	ctxMap, err := s.buildCollectionDoneContextMap(workspaceID)
	if err != nil {
		ctxMap = nil // falls through to status-based default list
	}
	var activeItems []models.Item
	for _, item := range allItems {
		if !isTerminalWithContext(item.Fields, item.CollectionID, ctxMap) {
			activeItems = append(activeItems, item)
		}
	}

	// Group by role
	roleMap := make(map[string]*RoleBoardLane) // role ID → lane
	var unassignedLane RoleBoardLane

	for _, role := range roles {
		r := role // copy
		roleMap[role.ID] = &RoleBoardLane{
			Role:  &r,
			Items: []models.Item{},
			Users: []string{},
		}
	}

	userSets := make(map[string]map[string]bool) // role ID → set of user names

	for _, item := range activeItems {
		var lane *RoleBoardLane
		roleKey := ""
		if item.AgentRoleID != nil && *item.AgentRoleID != "" {
			roleKey = *item.AgentRoleID
			lane = roleMap[roleKey]
		}
		if lane == nil {
			roleKey = ""
			unassignedLane.Items = append(unassignedLane.Items, item)
			if item.AssignedUserName != "" {
				if unassignedLane.Users == nil {
					unassignedLane.Users = []string{}
				}
			}
			continue
		}
		lane.Items = append(lane.Items, item)
		if item.AssignedUserName != "" {
			if userSets[roleKey] == nil {
				userSets[roleKey] = make(map[string]bool)
			}
			userSets[roleKey][item.AssignedUserName] = true
		}
	}

	// Build result in role order, sorting items within each lane in canonical lane order
	// Not nil: the API sends this as a JSON list, and nil encodes as null.
	result := []RoleBoardLane{}
	for _, role := range roles {
		lane := roleMap[role.ID]
		if us, ok := userSets[role.ID]; ok {
			for u := range us {
				lane.Users = append(lane.Users, u)
			}
		}
		SortRoleLane(lane.Items)
		result = append(result, *lane)
	}

	// Add unassigned lane in canonical lane order
	SortRoleLane(unassignedLane.Items)
	if len(unassignedLane.Items) > 0 {
		// Dedupe users
		userSet := make(map[string]bool)
		for _, item := range unassignedLane.Items {
			if item.AssignedUserName != "" {
				userSet[item.AssignedUserName] = true
			}
		}
		unassignedLane.Users = []string{}
		for u := range userSet {
			unassignedLane.Users = append(unassignedLane.Users, u)
		}
		result = append(result, unassignedLane)
	}

	return result, nil
}

// RoleOrderUpdate represents a single role's sort_order update for lane reordering.
type RoleOrderUpdate struct {
	RoleID    string `json:"role_id"`
	SortOrder int    `json:"sort_order"`
}

// UpdateAgentRoleOrder batch-updates sort_order for a list of roles.
func (s *Store) UpdateAgentRoleOrder(workspaceID string, updates []RoleOrderUpdate) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(s.q("UPDATE agent_roles SET sort_order = ?, updated_at = ? WHERE id = ? AND workspace_id = ?"))
	if err != nil {
		return fmt.Errorf("prepare role order update: %w", err)
	}
	defer stmt.Close()

	ts := now()
	for _, u := range updates {
		if _, err := stmt.Exec(u.SortOrder, ts, u.RoleID, workspaceID); err != nil {
			return fmt.Errorf("update sort order for role %s: %w", u.RoleID, err)
		}
	}

	return tx.Commit()
}

// RoleSortUpdate represents a single item's role_sort_order update.
type RoleSortUpdate struct {
	ItemID        string `json:"item_id"`
	RoleSortOrder int    `json:"role_sort_order"`
}

// ErrRoleSortItemNotFound reports that an UpdateRoleSortOrder entry named
// no live item in the workspace, so the batch was rolled back (BUG-3342).
var ErrRoleSortItemNotFound = errors.New("role sort: item not found in workspace")

// UpdateRoleSortOrder batch-updates role_sort_order for a list of items.
// Every entry must update exactly one live item in workspaceID, or the
// whole batch is rolled back with ErrRoleSortItemNotFound (BUG-3342).
// Each updated row also gets a fresh workspace-scoped seq so delta-sync
// clients see the reorder (PLAN-1343 / TASK-1352). Without this, a
// client polling /items-changes?since=cursor would miss role-board
// reorders until a full refresh.
func (s *Store) UpdateRoleSortOrder(workspaceID string, updates []RoleSortUpdate) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Serialize concurrent seq assignments per workspace on Postgres.
	// Held until COMMIT / ROLLBACK.
	if err := s.acquireWorkspaceSeqLock(tx, workspaceID); err != nil {
		return err
	}

	// Sequential UPDATEs each read MAX(seq)+1 inside the same
	// transaction so every row in the batch gets a strictly greater
	// seq than the row before it. Statements within a single
	// transaction see each other's effects on both SQLite and
	// Postgres (READ COMMITTED).
	stmt, err := tx.Prepare(s.q("UPDATE items SET role_sort_order = ?, seq = " + nextWorkspaceSeqSubquery + " WHERE id = ? AND workspace_id = ? AND deleted_at IS NULL"))
	if err != nil {
		return fmt.Errorf("prepare role sort update: %w", err)
	}
	defer stmt.Close()

	for _, u := range updates {
		res, err := stmt.Exec(u.RoleSortOrder, workspaceID, u.ItemID, workspaceID)
		if err != nil {
			return fmt.Errorf("update role sort for %s: %w", u.ItemID, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("update role sort for %s: rows affected: %w", u.ItemID, err)
		}
		if n != 1 {
			return fmt.Errorf("%w: %s", ErrRoleSortItemNotFound, u.ItemID)
		}
	}

	return tx.Commit()
}

// ResolveAgentRoleID resolves a role identifier (ID or slug) to its UUID.
// Returns empty string if the role doesn't exist.
func (s *Store) ResolveAgentRoleID(workspaceID, idOrSlug string) (string, error) {
	role, err := s.GetAgentRole(workspaceID, idOrSlug)
	if err != nil {
		return "", err
	}
	if role == nil {
		return "", nil
	}
	return role.ID, nil
}
