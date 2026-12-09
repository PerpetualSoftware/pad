-- Layer B of the NUL invariant (DOC-2823 S2), for columns added after 084.
--
-- GENERATED from internal/store/nulcolumns.go. Do not edit by hand — run
--   GEN_NUL_TRIGGERS=1 go test ./internal/store/ -run TestGenerateNULTriggerMigration
-- and commit the result. TestNULTriggersMatchTheList fails if this file and the
-- Go list disagree.
--
-- WHY A SEPARATE FILE (BUG-3108). A trigger can only follow its column. 084
-- runs before these columns exist, and SQLite re-parses every trigger during
-- an ALTER TABLE ... RENAME, so a trigger there naming a later column breaks
-- the next table rebuild. The predicate, the marker and the SQLite-only scope
-- are those of 084; its header carries the measurements.

CREATE TRIGGER IF NOT EXISTS pad_nul207_conversation_message_receipts_receiver_agent_key_ins
BEFORE INSERT ON conversation_message_receipts
FOR EACH ROW WHEN NEW.receiver_agent_key IS NOT NULL AND (
			instr(NEW.receiver_agent_key, char(0)) > 0
)
BEGIN
	SELECT RAISE(ABORT, 'pad_nul_invariant: conversation_message_receipts.receiver_agent_key must not contain a NUL');
END;

CREATE TRIGGER IF NOT EXISTS pad_nul207_conversation_message_receipts_receiver_agent_key_upd
BEFORE UPDATE OF receiver_agent_key ON conversation_message_receipts
FOR EACH ROW WHEN NEW.receiver_agent_key IS NOT NULL AND (
			instr(NEW.receiver_agent_key, char(0)) > 0
)
BEGIN
	SELECT RAISE(ABORT, 'pad_nul_invariant: conversation_message_receipts.receiver_agent_key must not contain a NUL');
END;

CREATE TRIGGER IF NOT EXISTS pad_nul207_conversation_message_receipts_receiver_session_ins
BEFORE INSERT ON conversation_message_receipts
FOR EACH ROW WHEN NEW.receiver_session IS NOT NULL AND (
			instr(NEW.receiver_session, char(0)) > 0
)
BEGIN
	SELECT RAISE(ABORT, 'pad_nul_invariant: conversation_message_receipts.receiver_session must not contain a NUL');
END;

CREATE TRIGGER IF NOT EXISTS pad_nul207_conversation_message_receipts_receiver_session_upd
BEFORE UPDATE OF receiver_session ON conversation_message_receipts
FOR EACH ROW WHEN NEW.receiver_session IS NOT NULL AND (
			instr(NEW.receiver_session, char(0)) > 0
)
BEGIN
	SELECT RAISE(ABORT, 'pad_nul_invariant: conversation_message_receipts.receiver_session must not contain a NUL');
END;

