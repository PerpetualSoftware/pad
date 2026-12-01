-- BUG-4956: workspace audit rows for an invitation (member_invited and
-- member_invite_declined) recorded the invitee email in metadata. The
-- invitee may never become a user, so the account-deletion scrub and the
-- workspace-less sweep never reach these rows. The writers now record the
-- invitation id and the role. This removes the email key from rows written
-- before that change and leaves every other key and column alone.
--
-- Metadata that is not a JSON object is left as it is. The arrow operator
-- answers NULL on a non-object, so the key test cannot raise.
UPDATE activities
SET metadata = metadata - 'email'
WHERE workspace_id IS NOT NULL
  AND action IN ('member_invited', 'member_invite_declined')
  AND jsonb_typeof(metadata) = 'object'
  AND metadata -> 'email' IS NOT NULL;
