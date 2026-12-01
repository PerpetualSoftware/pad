-- BUG-4956: workspace audit rows for an invitation (member_invited and
-- member_invite_declined) recorded the invitee email in metadata. The
-- invitee may never become a user, so the account-deletion scrub and the
-- workspace-less sweep never reach these rows. The writers now record the
-- invitation id and the role. This removes the email key from rows written
-- before that change and leaves every other key and column alone.
--
-- Metadata that is not a JSON object is left as it is. The CASE (not AND)
-- keeps json_type away from malformed text, since SQLite does not promise
-- to evaluate json_valid first and json_type raises on malformed JSON.
UPDATE activities
SET metadata = json_remove(metadata, '$.email')
WHERE workspace_id IS NOT NULL
  AND action IN ('member_invited', 'member_invite_declined')
  AND CASE WHEN json_valid(metadata)
           THEN CASE WHEN json_type(metadata) = 'object'
                     THEN json_type(metadata, '$.email') IS NOT NULL
                     ELSE 0 END
           ELSE 0 END;
