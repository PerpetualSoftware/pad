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

CREATE TRIGGER IF NOT EXISTS pad_nul202_item_ref_aliases_created_at_ins
BEFORE INSERT ON item_ref_aliases
FOR EACH ROW WHEN NEW.created_at IS NOT NULL AND (
			instr(NEW.created_at, char(0)) > 0
)
BEGIN
	SELECT RAISE(ABORT, 'pad_nul_invariant: item_ref_aliases.created_at must not contain a NUL');
END;

CREATE TRIGGER IF NOT EXISTS pad_nul202_item_ref_aliases_created_at_upd
BEFORE UPDATE OF created_at ON item_ref_aliases
FOR EACH ROW WHEN NEW.created_at IS NOT NULL AND (
			instr(NEW.created_at, char(0)) > 0
)
BEGIN
	SELECT RAISE(ABORT, 'pad_nul_invariant: item_ref_aliases.created_at must not contain a NUL');
END;

CREATE TRIGGER IF NOT EXISTS pad_nul202_item_ref_aliases_item_id_ins
BEFORE INSERT ON item_ref_aliases
FOR EACH ROW WHEN NEW.item_id IS NOT NULL AND (
			instr(NEW.item_id, char(0)) > 0
)
BEGIN
	SELECT RAISE(ABORT, 'pad_nul_invariant: item_ref_aliases.item_id must not contain a NUL');
END;

CREATE TRIGGER IF NOT EXISTS pad_nul202_item_ref_aliases_item_id_upd
BEFORE UPDATE OF item_id ON item_ref_aliases
FOR EACH ROW WHEN NEW.item_id IS NOT NULL AND (
			instr(NEW.item_id, char(0)) > 0
)
BEGIN
	SELECT RAISE(ABORT, 'pad_nul_invariant: item_ref_aliases.item_id must not contain a NUL');
END;

CREATE TRIGGER IF NOT EXISTS pad_nul202_item_ref_aliases_prefix_ins
BEFORE INSERT ON item_ref_aliases
FOR EACH ROW WHEN NEW.prefix IS NOT NULL AND (
			instr(NEW.prefix, char(0)) > 0
)
BEGIN
	SELECT RAISE(ABORT, 'pad_nul_invariant: item_ref_aliases.prefix must not contain a NUL');
END;

CREATE TRIGGER IF NOT EXISTS pad_nul202_item_ref_aliases_prefix_upd
BEFORE UPDATE OF prefix ON item_ref_aliases
FOR EACH ROW WHEN NEW.prefix IS NOT NULL AND (
			instr(NEW.prefix, char(0)) > 0
)
BEGIN
	SELECT RAISE(ABORT, 'pad_nul_invariant: item_ref_aliases.prefix must not contain a NUL');
END;

CREATE TRIGGER IF NOT EXISTS pad_nul202_item_ref_aliases_provenance_ins
BEFORE INSERT ON item_ref_aliases
FOR EACH ROW WHEN NEW.provenance IS NOT NULL AND (
			instr(NEW.provenance, char(0)) > 0
)
BEGIN
	SELECT RAISE(ABORT, 'pad_nul_invariant: item_ref_aliases.provenance must not contain a NUL');
END;

CREATE TRIGGER IF NOT EXISTS pad_nul202_item_ref_aliases_provenance_upd
BEFORE UPDATE OF provenance ON item_ref_aliases
FOR EACH ROW WHEN NEW.provenance IS NOT NULL AND (
			instr(NEW.provenance, char(0)) > 0
)
BEGIN
	SELECT RAISE(ABORT, 'pad_nul_invariant: item_ref_aliases.provenance must not contain a NUL');
END;

CREATE TRIGGER IF NOT EXISTS pad_nul202_item_ref_aliases_workspace_id_ins
BEFORE INSERT ON item_ref_aliases
FOR EACH ROW WHEN NEW.workspace_id IS NOT NULL AND (
			instr(NEW.workspace_id, char(0)) > 0
)
BEGIN
	SELECT RAISE(ABORT, 'pad_nul_invariant: item_ref_aliases.workspace_id must not contain a NUL');
END;

CREATE TRIGGER IF NOT EXISTS pad_nul202_item_ref_aliases_workspace_id_upd
BEFORE UPDATE OF workspace_id ON item_ref_aliases
FOR EACH ROW WHEN NEW.workspace_id IS NOT NULL AND (
			instr(NEW.workspace_id, char(0)) > 0
)
BEGIN
	SELECT RAISE(ABORT, 'pad_nul_invariant: item_ref_aliases.workspace_id must not contain a NUL');
END;

