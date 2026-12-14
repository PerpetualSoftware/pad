package models

import "time"

// Support access use kinds recorded in support_access_uses.kind.
const (
	SupportAccessKindList       = "list"
	SupportAccessKindSearch     = "search"
	SupportAccessKindItem       = "item"
	SupportAccessKindAttachment = "attachment"
)

// Support access grant end reasons recorded in support_access_grants.end_reason.
const (
	SupportAccessEndRevoked = "revoked"
	SupportAccessEndExpired = "expired"
)

// SupportAccessGrant is one time-limited, view-only grant allowing platform
// admins on browser cookie sessions to inspect a workspace.
type SupportAccessGrant struct {
	ID            string     `json:"id"`
	WorkspaceID   string     `json:"workspace_id"`
	GrantedBy     string     `json:"granted_by,omitempty"`
	GrantedByName string     `json:"granted_by_name"`
	Note          string     `json:"note"`
	CreatedAt     time.Time  `json:"created_at"`
	ExpiresAt     time.Time  `json:"expires_at"`
	EndedAt       *time.Time `json:"ended_at"`
	EndedBy       string     `json:"ended_by,omitempty"`
	EndedByName   string     `json:"ended_by_name"`
	EndReason     *string    `json:"end_reason"`
	UseCount      int        `json:"use_count"`
}

// SupportAccessUse is one deduplicated hourly record of an admin viewing
// workspace data under a support grant.
type SupportAccessUse struct {
	ID        string    `json:"id"`
	GrantID   string    `json:"grant_id"`
	AdminID   string    `json:"admin_id,omitempty"`
	AdminName string    `json:"admin_name"`
	Kind      string    `json:"kind"`
	ObjectID  string    `json:"object_id,omitempty"`
	Hour      string    `json:"hour"`
	CreatedAt time.Time `json:"created_at"`
}

// AdminOpenSupportGrant is one row of the admin list of currently open support
// grants across live workspaces.
type AdminOpenSupportGrant struct {
	ID            string    `json:"id"`
	WorkspaceID   string    `json:"workspace_id"`
	WorkspaceName string    `json:"workspace_name"`
	WorkspaceSlug string    `json:"workspace_slug"`
	OwnerUsername string    `json:"owner_username"`
	GrantedByName string    `json:"granted_by_name"`
	Note          string    `json:"note"`
	CreatedAt     time.Time `json:"created_at"`
	ExpiresAt     time.Time `json:"expires_at"`
}
