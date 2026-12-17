-- The subject owns the affected account. The actor may be someone else.
ALTER TABLE activities ADD COLUMN subject_user_id TEXT REFERENCES users(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_activities_subject ON activities(subject_user_id, created_at, id)
    WHERE subject_user_id IS NOT NULL;

-- Resolve targets first, including keys revoked by a workspace owner.
UPDATE activities
SET subject_user_id = (
    SELECT id FROM users
    WHERE id <> '' AND id =
        CASE WHEN json_valid(metadata) THEN
             CASE WHEN json_type(metadata, '$.target_user_id') = 'text'
                  THEN json_extract(metadata, '$.target_user_id') END
        END
)
WHERE workspace_id IS NULL
  AND action IN ('password_reset_by_admin', 'user_disabled', 'user_enabled', 'role_changed', 'token_revoked');

-- A revocation without an existing target falls back to the actor.
UPDATE activities
SET subject_user_id = user_id
WHERE workspace_id IS NULL
  AND subject_user_id IS NULL
  AND action IN ('login', 'oauth_login', 'password_changed', 'password_reset', 'account_claimed',
                 'totp_enabled', 'totp_disabled', 'token_created', 'token_rotated', 'token_updated',
                 'cli_auth.approved', 'cli_auth.denied', 'session_ip_changed', 'session_ua_changed',
                 'oauth_connection_revoked', 'token_revoked')
  AND user_id <> ''
  AND EXISTS (SELECT 1 FROM users WHERE id = activities.user_id);
