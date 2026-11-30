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

CREATE TRIGGER IF NOT EXISTS pad_nul198_agent_signups_agent_name_ins
BEFORE INSERT ON agent_signups
FOR EACH ROW WHEN NEW.agent_name IS NOT NULL AND (
			instr(NEW.agent_name, char(0)) > 0
)
BEGIN
	SELECT RAISE(ABORT, 'pad_nul_invariant: agent_signups.agent_name must not contain a NUL');
END;

CREATE TRIGGER IF NOT EXISTS pad_nul198_agent_signups_agent_name_upd
BEFORE UPDATE OF agent_name ON agent_signups
FOR EACH ROW WHEN NEW.agent_name IS NOT NULL AND (
			instr(NEW.agent_name, char(0)) > 0
)
BEGIN
	SELECT RAISE(ABORT, 'pad_nul_invariant: agent_signups.agent_name must not contain a NUL');
END;

CREATE TRIGGER IF NOT EXISTS pad_nul198_agent_signups_template_ins
BEFORE INSERT ON agent_signups
FOR EACH ROW WHEN NEW.template IS NOT NULL AND (
			instr(NEW.template, char(0)) > 0
)
BEGIN
	SELECT RAISE(ABORT, 'pad_nul_invariant: agent_signups.template must not contain a NUL');
END;

CREATE TRIGGER IF NOT EXISTS pad_nul198_agent_signups_template_upd
BEFORE UPDATE OF template ON agent_signups
FOR EACH ROW WHEN NEW.template IS NOT NULL AND (
			instr(NEW.template, char(0)) > 0
)
BEGIN
	SELECT RAISE(ABORT, 'pad_nul_invariant: agent_signups.template must not contain a NUL');
END;

CREATE TRIGGER IF NOT EXISTS pad_nul198_agent_signups_user_agent_ins
BEFORE INSERT ON agent_signups
FOR EACH ROW WHEN NEW.user_agent IS NOT NULL AND (
			instr(NEW.user_agent, char(0)) > 0
)
BEGIN
	SELECT RAISE(ABORT, 'pad_nul_invariant: agent_signups.user_agent must not contain a NUL');
END;

CREATE TRIGGER IF NOT EXISTS pad_nul198_agent_signups_user_agent_upd
BEFORE UPDATE OF user_agent ON agent_signups
FOR EACH ROW WHEN NEW.user_agent IS NOT NULL AND (
			instr(NEW.user_agent, char(0)) > 0
)
BEGIN
	SELECT RAISE(ABORT, 'pad_nul_invariant: agent_signups.user_agent must not contain a NUL');
END;

