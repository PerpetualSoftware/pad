package main

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/config"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

// pgDbnameFromURL extracts just the database name from a PostgreSQL DSN for
// display purposes. Handles both the URI form (postgres://.../dbname) and the
// libpq keyword=value form ("host=... dbname=foo ..."). Returns "unknown" when
// the dbname can't be determined — this is display-only, not used to build
// the actual connection.
func pgDbnameFromURL(raw string) string {
	// URI form: postgres://user:pass@host/dbname?opts
	if strings.HasPrefix(raw, "postgres://") || strings.HasPrefix(raw, "postgresql://") {
		if u, err := url.Parse(raw); err == nil {
			if name := strings.TrimPrefix(u.Path, "/"); name != "" {
				return name
			}
		}
	}
	// libpq keyword=value form: "host=... dbname=foo ..."
	for _, tok := range strings.Fields(raw) {
		if strings.HasPrefix(tok, "dbname=") {
			return strings.TrimPrefix(tok, "dbname=")
		}
	}
	return "unknown"
}

// resolveSQLiteDBPath returns the SQLite database path using the SAME
// precedence the server uses (PAD_DB_PATH > PAD_DATA_DIR/pad.db > ~/.pad/pad.db),
// via the shared config loader rather than a hardcoded HOME path. This keeps
// the backup/restore/migrate commands in sync with wherever the server
// actually stores its database — notably PAD_DATA_DIR=/data inside the Docker
// image, and non-HOME layouts on Windows.
func resolveSQLiteDBPath() (string, error) {
	cfg, err := config.Load()
	if err != nil {
		return "", fmt.Errorf("load config: %w", err)
	}
	return cfg.DBPath, nil
}

// backupSQLite writes an online-safe, self-contained copy of the SQLite
// database at srcPath to outPath using `VACUUM INTO`. Unlike an io.Copy of the
// pad.db/-wal/-shm trio, VACUUM INTO produces a single fully-checkpointed file
// and is safe to run while the server is actively writing: SQLite reads a
// consistent snapshot through the engine instead of us copying live pages out
// from under an in-flight WAL checkpoint. The copy is staged inside a private
// temporary directory next to the destination, restricted to mode 0600 and
// synced before being published without overwriting an existing file.
func backupSQLite(srcPath, outPath string) error {
	// VACUUM INTO refuses to write to an existing file; surface a clear error
	// rather than SQLite's terse "output file already exists".
	if _, err := os.Stat(outPath); err == nil {
		return fmt.Errorf("output file already exists: %s (remove it or choose another -o path)", outPath)
	}

	resolvedOut, err := resolveDBFilePath(outPath)
	if err != nil {
		return fmt.Errorf("resolve output path: %w", err)
	}
	// Resolve to an absolute path so the target doesn't depend on the SQLite
	// engine's notion of the current directory.
	absOut, err := filepath.Abs(resolvedOut)
	if err != nil {
		return fmt.Errorf("resolve output path: %w", err)
	}

	// busy_timeout lets the read wait out a transient write lock instead of
	// failing immediately with SQLITE_BUSY. No _txlock=immediate — VACUUM INTO
	// only reads the source database.
	dsn := srcPath + "?_pragma=busy_timeout(30000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer db.Close()

	stageDir, err := os.MkdirTemp(filepath.Dir(absOut), ".pad-backup-*")
	if err != nil {
		return fmt.Errorf("stage SQLite backup: %w", err)
	}
	defer os.RemoveAll(stageDir)
	stagePath := filepath.Join(stageDir, "backup.db")

	if _, err := db.Exec("VACUUM INTO ?", stagePath); err != nil {
		return fmt.Errorf("vacuum into %s: %w", outPath, err)
	}

	file, err := os.OpenFile(stagePath, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("open staged backup: %w", err)
	}
	if err := errors.Join(file.Chmod(0o600), file.Sync(), file.Close()); err != nil {
		return fmt.Errorf("prepare staged backup: %w", err)
	}

	err = linkFile(stagePath, absOut)
	if err != nil && !errors.Is(err, fs.ErrExist) {
		// No hard links on this filesystem: an exclusive create keeps the
		// no-overwrite guarantee that a check followed by a rename cannot.
		err = copyFileExclusive(stagePath, absOut)
	}
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("output file already exists: %s (remove it or choose another -o path)", outPath)
	}
	if err != nil {
		return fmt.Errorf("publish SQLite backup: %w", err)
	}
	return nil
}

// linkFile is os.Link, replaceable in tests to exercise the copy fallback.
var linkFile = os.Link

// copyFileExclusive copies src to a new file at dst, created with mode 0600,
// and fails with fs.ErrExist rather than replace anything already at dst. A
// failed copy removes the file it created.
func copyFileExclusive(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(dst)
		}
	}()
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Chmod(0o600), out.Sync(), out.Close())
}

func dumpPostgres(dbURL, path string) error {
	pgCmd, err := postgresClient("pg_dump", dbURL,
		"--format", "plain", "--clean", "--if-exists", "--file", path)
	if err != nil {
		return err
	}
	pgCmd.Stdout = os.Stdout
	pgCmd.Stderr = os.Stderr
	if err := pgCmd.Run(); err != nil {
		return fmt.Errorf("pg_dump failed: %w", err)
	}
	return nil
}

func backupPostgres(dbURL, outPath string) (string, error) {
	if outPath == "-" {
		return "", dumpPostgres(dbURL, outPath)
	}

	outPath, err := resolveDBFilePath(outPath)
	if err != nil {
		return "", fmt.Errorf("resolve backup destination: %w", err)
	}
	info, err := os.Lstat(outPath)
	if err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("inspect backup destination: %w", err)
	}
	if info != nil && !info.Mode().IsRegular() {
		return "", fmt.Errorf("backup destination must be a regular file: %s", outPath)
	}

	// Use the resolved destination throughout so a rotating symlink cannot redirect publication.
	stageDir, err := os.MkdirTemp(filepath.Dir(outPath), ".pad-backup-*")
	if err != nil {
		return "", fmt.Errorf("stage PostgreSQL backup: %w", err)
	}
	defer os.RemoveAll(stageDir)
	stagePath := filepath.Join(stageDir, "dump.sql")
	if err := dumpPostgres(dbURL, stagePath); err != nil {
		return "", err
	}
	file, err := os.OpenFile(stagePath, os.O_RDWR, 0)
	if err != nil {
		return "", fmt.Errorf("open staged backup: %w", err)
	}
	if info != nil {
		err = errors.Join(preserveDBFileOwnership(file, info), file.Chmod(info.Mode().Perm()), file.Sync(), file.Close())
	} else {
		err = errors.Join(file.Chmod(0o600), file.Sync(), file.Close())
	}
	if err != nil {
		return "", fmt.Errorf("prepare staged backup: %w", err)
	}
	if err := os.Rename(stagePath, outPath); err != nil {
		return "", fmt.Errorf("publish PostgreSQL backup: %w", err)
	}
	return outPath, nil
}

func dbBackupCmd() *cobra.Command {
	var output string
	var cronMode bool

	cmd := &cobra.Command{
		Use:     "backup",
		Short:   "Back up the database",
		Example: `  pad db backup --output pad-backup.db`,
		Long: `Creates a backup of the Pad database.

For PostgreSQL (PAD_DB_DRIVER=postgres): creates a SQL dump using pg_dump.
For SQLite (default): writes an online-safe single-file backup via VACUUM INTO —
safe to run while the server is live. The database path is resolved the same way
the server resolves it (PAD_DB_PATH > PAD_DATA_DIR/pad.db > ~/.pad/pad.db).`,
		RunE: func(cmd *cobra.Command, args []string) error {
			dbDriver := os.Getenv("PAD_DB_DRIVER")
			dbURL := os.Getenv("PAD_DATABASE_URL")

			if dbDriver == "postgres" || dbURL != "" {
				// PostgreSQL backup via pg_dump
				if dbURL == "" {
					return fmt.Errorf("PAD_DATABASE_URL is required when PAD_DB_DRIVER=postgres")
				}

				if output == "" {
					output = fmt.Sprintf("pad-backup-%s.sql", time.Now().Format("20060102-150405"))
				}

				dbname := pgDbnameFromURL(dbURL)
				if !cronMode {
					fmt.Fprintf(os.Stderr, "Backing up PostgreSQL database %s to %s...\n", dbname, output)
				}

				published, err := backupPostgres(dbURL, output)
				if err != nil {
					if cronMode {
						slog.Error("backup failed", "error", err, "output", output)
					}
					return err
				}
				if published == "" {
					return nil
				}

				if info, err := os.Stat(published); err == nil {
					sizeMB := float64(info.Size()) / 1024 / 1024
					if cronMode {
						slog.Info("backup completed", "output", output, "size_mb", fmt.Sprintf("%.1f", sizeMB))
					} else {
						fmt.Fprintf(os.Stderr, "Backup complete: %s (%.1f MB)\n", output, sizeMB)
					}
				}

				return nil
			}

			// SQLite backup via VACUUM INTO — online-safe single file.
			srcPath, err := resolveSQLiteDBPath()
			if err != nil {
				return err
			}
			if _, err := os.Stat(srcPath); os.IsNotExist(err) {
				return fmt.Errorf("SQLite database not found: %s", srcPath)
			}

			if output == "" {
				output = fmt.Sprintf("pad-backup-%s.db", time.Now().Format("20060102-150405"))
			}

			if !cronMode {
				fmt.Fprintf(os.Stderr, "Backing up SQLite database %s to %s...\n", srcPath, output)
			}

			if err := backupSQLite(srcPath, output); err != nil {
				if cronMode {
					slog.Error("backup failed", "error", err, "output", output)
				}
				return err
			}

			if info, err := os.Stat(output); err == nil {
				sizeMB := float64(info.Size()) / 1024 / 1024
				if cronMode {
					slog.Info("backup completed", "output", output, "size_mb", fmt.Sprintf("%.1f", sizeMB))
				} else {
					fmt.Fprintf(os.Stderr, "Backup complete: %s (%.1f MB)\n", output, sizeMB)
				}
			}

			return nil
		},
	}

	cmd.Flags().StringVarP(&output, "output", "o", "", "output file path (default: pad-backup-YYYYMMDD-HHMMSS.db or .sql)")
	cmd.Flags().BoolVar(&cronMode, "cron", false, "cron mode: structured log output, no interactive messages")

	return cmd
}

func dbRestoreCmd() *cobra.Command {
	var force bool

	cmd := &cobra.Command{
		Use:     "restore <file>",
		Short:   "Restore a database from a backup",
		Example: `  pad db restore pad-backup.db`,
		Long: `Restores a Pad database from a backup created by 'pad db backup'.

For PostgreSQL: restores in one transaction using psql, stopping on SQL errors
and ignoring psql startup files. Requires PAD_DATABASE_URL.
For SQLite (default): stages and checks the backup before atomically replacing
the live database after checkpointing existing WAL data. The database path
is resolved the same way the server resolves it (PAD_DB_PATH > PAD_DATA_DIR/pad.db
> ~/.pad/pad.db). Stop the server first — restore refuses to run while it detects
a live server (a running WAL checkpoint could clobber the restored file); use
--force to override.

WARNING: This will overwrite the current database contents.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			inputFile := args[0]
			inputInfo, err := os.Stat(inputFile)
			if err != nil {
				if os.IsNotExist(err) {
					return fmt.Errorf("backup file not found: %s", inputFile)
				}
				return fmt.Errorf("stat backup file: %w", err)
			}

			dbDriver := os.Getenv("PAD_DB_DRIVER")
			dbURL := os.Getenv("PAD_DATABASE_URL")

			if dbDriver == "postgres" || dbURL != "" {
				// PostgreSQL restore via psql
				if dbURL == "" {
					return fmt.Errorf("PAD_DATABASE_URL is required when PAD_DB_DRIVER=postgres")
				}

				dbname := pgDbnameFromURL(dbURL)
				if !force {
					fmt.Fprintf(os.Stderr, "WARNING: This will overwrite the PostgreSQL database '%s' with data from %s.\n", dbname, inputFile)
					fmt.Fprintf(os.Stderr, "Run with --force to skip this confirmation, or press Ctrl+C to abort.\n")
					fmt.Fprintf(os.Stderr, "Continue? [y/N] ")
					var confirm string
					fmt.Scanln(&confirm)
					if confirm != "y" && confirm != "Y" {
						fmt.Fprintln(os.Stderr, "Aborted.")
						return nil
					}
				}

				psqlArgs := []string{
					"--file", inputFile,
					"--single-transaction",
					"--no-psqlrc",
					"--set=ON_ERROR_STOP=on",
				}

				psqlCmd, err := postgresClient("psql", dbURL, psqlArgs...)
				if err != nil {
					return err
				}
				psqlCmd.Stdout = os.Stdout
				psqlCmd.Stderr = os.Stderr

				fmt.Fprintf(os.Stderr, "Restoring database %s from %s...\n", dbname, inputFile)

				if err := psqlCmd.Run(); err != nil {
					return fmt.Errorf("psql restore failed: %w", err)
				}

				fmt.Fprintln(os.Stderr, "Restore complete.")
				return nil
			}

			// SQLite restore via staged, self-contained publication
			cfg, err := config.Load()
			if err != nil {
				return fmt.Errorf("load config: %w", err)
			}
			dstPath := cfg.DBPath
			if dstInfo, err := os.Stat(dstPath); err == nil {
				if os.SameFile(inputInfo, dstInfo) {
					return fmt.Errorf("backup file %s is the SQLite database being restored; choose a different backup file", inputFile)
				}
			} else if !os.IsNotExist(err) {
				return fmt.Errorf("stat database: %w", err)
			}

			// Refuse to overwrite the database out from under a running server:
			// the server holds it open and its background WAL checkpointer could
			// write pages back over the freshly restored file, corrupting it.
			// Require the server to be stopped (or an explicit --force override).
			if cli.IsServerRunning(cfg) {
				if !force {
					return fmt.Errorf("the Pad server appears to be running at %s:%d — stop it first ('pad server stop') so it can't overwrite the restored database, or re-run with --force to override", cfg.Host, cfg.Port)
				}
				fmt.Fprintln(os.Stderr, "WARNING: the Pad server appears to be running; restoring anyway because --force was given. Stop and restart the server around the restore to avoid corruption.")
			}

			if !force {
				fmt.Fprintf(os.Stderr, "WARNING: This will overwrite the SQLite database at %s with data from %s.\n", dstPath, inputFile)
				fmt.Fprintf(os.Stderr, "Run with --force to skip this confirmation, or press Ctrl+C to abort.\n")
				fmt.Fprintf(os.Stderr, "Continue? [y/N] ")
				var confirm string
				fmt.Scanln(&confirm)
				if confirm != "y" && confirm != "Y" {
					fmt.Fprintln(os.Stderr, "Aborted.")
					return nil
				}
			}

			fmt.Fprintf(os.Stderr, "Restoring SQLite database %s from %s...\n", dstPath, inputFile)

			if err := restoreSQLite(inputFile, dstPath); err != nil {
				return err
			}

			fmt.Fprintln(os.Stderr, "Restore complete. Restart the Pad server to pick up the restored database.")
			return nil
		},
	}

	cmd.Flags().BoolVar(&force, "force", false, "skip confirmation prompt")

	return cmd
}

func dbMigrateToPgCmd() *cobra.Command {
	var fromPath string
	var toURL string
	var discardUnflushedEdits bool
	var forceLiveServer bool

	cmd := &cobra.Command{
		Use:     "migrate-to-pg",
		Short:   "Migrate data from SQLite to PostgreSQL",
		Example: `  pad db migrate-to-pg --to postgres://pad@localhost:5432/pad`,
		Long: `One-time migration from a SQLite database to PostgreSQL.
Uses application-level export/import to transfer all workspace data.

This reads each workspace from the SQLite database and imports it into
the PostgreSQL database. Users, platform settings, and auth data are
NOT migrated — only workspace content (collections, items, comments,
links, versions, status history, former references, reminders, verifications,
schedules, occurrence actuals, overrides, schedule changes, time links,
commitment gates and attachment records). A schedule or change the import refuses is
reported, not migrated.

Attachment files are not moved: the new server must use the same data
directory, or a copy of its attachments folder. Files of archived items and of
deleted workspaces are not kept; the new server's cleanup deletes them.

Steps:
  1. Set up a fresh PostgreSQL database
  2. Run 'pad server start' with PAD_DB_DRIVER=postgres once to create the schema
  3. Stop the server
  4. Run this command to migrate workspace data`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if fromPath == "" {
				resolved, err := resolveSQLiteDBPath()
				if err != nil {
					return err
				}
				fromPath = resolved
			}
			if _, err := os.Stat(fromPath); os.IsNotExist(err) {
				return fmt.Errorf("SQLite database not found: %s", fromPath)
			}

			// BUG-3032: REMOVE THE APPENDER rather than race it.
			//
			// A post-export bundle check narrows the TOCTOU window from
			// "pre-pass → export" to "export → import", but narrowing
			// is not closing: the source read and the destination write
			// are in two different databases, so no transaction can span them and
			// no amount of re-checking makes them atomic.
			//
			// What CAN be removed is the appender. `item_yjs_updates` has exactly
			// ONE non-test writer in this codebase — `internal/collab/room.go`'s
			// readLoop, reached only through the collab WebSocket — so an append
			// requires a live HTTP server with a client attached. (Nothing lowers
			// `content_flushed_op_log_id` either, so a row cannot become stale by
			// the watermark regressing; and a prune only ever makes a row less
			// stale.) `pad db restore` already refuses on the same structural
			// ground, for the WAL rather than the op-log, and docs/backup.md step
			// 3 is already "Stop the server" — this enforces the step the docs
			// ask for.
			//
			// THE CLAIM IS DELIBERATELY NOT "the window cannot exist". The probe
			// asks whether something healthy answers at the CONFIGURED host and
			// port; it cannot see a second server on another port against this
			// same SQLite file, and it does not verify that what answered is
			// serving this database at all. So: no reachable server at the
			// configured address, which is the honest scope. That imprecision cuts
			// both ways, which is why --force exists (mirroring restore's) and why
			// the pre-pass and the post-export bundle check both stay — under
			// --force, or against a server this probe cannot see, they are the
			// remaining protection and the window is narrowed rather than gone.
			//
			// The residual was tracked as BUG-3072 and is now closed from the
			// OTHER END rather than here: this probe still asks about an
			// ADDRESS when the real question is about a FILE, and it still
			// cannot see a second server on another port or any other caller of
			// the exported Store.AppendYjsUpdate. What changed is that a
			// successful migration MARKS the source (MarkMigratedTx below), so
			// such a writer is refused by the database itself instead of
			// succeeding into a file nothing will read again. This probe
			// remains as the cheap EARLY refusal — it fails before any work is
			// done, and its message tells an operator to do the one thing that
			// makes the whole question moot.
			cfg, cfgErr := config.Load()
			if cfgErr != nil {
				// FAIL CLOSED. The previous version warned and
				// proceeded, on the reasoning that an unrelated config problem
				// should not block a migration. That gets the direction backwards
				// for this particular gate: its entire job is to establish that
				// nothing can append, and a config it cannot read is a gate that
				// cannot establish anything. Disclosure is not safety — a warning
				// on a terminal nobody is reading still ends with the migration
				// running against a live server.
				//
				// --force is the escape and already exists, so this is not a dead
				// end for an operator with a broken config who knows the server is
				// down.
				if !forceLiveServer {
					return fmt.Errorf("could not load config to check for a running Pad server (%w) — "+
						"stop the server and re-run with --force if you know it is down. An edit made while "+
						"this migration reads the database is not carried (the bundle has no op-log) and the "+
						"SQLite file holding it is abandoned afterwards", cfgErr)
				}
				fmt.Fprintf(os.Stderr, "WARNING: could not load config (%v), so the running-server check was "+
					"SKIPPED; proceeding because --force was given.\n", cfgErr)
			} else if cli.IsServerRunning(cfg) {
				if !forceLiveServer {
					return fmt.Errorf("the Pad server appears to be running at %s:%d — stop it first "+
						"('pad server stop') so nothing can append collaborative edits while this migration "+
						"reads the database, or re-run with --force to override. An edit landing mid-migration "+
						"is not carried (the bundle has no op-log) and the SQLite file holding it is abandoned "+
						"after this command", cfg.Host, cfg.Port)
				}
				fmt.Fprintf(os.Stderr, "WARNING: the Pad server appears to be running at %s:%d; migrating anyway "+
					"because --force was given. An edit made in a browser tab during this migration may not "+
					"reach PostgreSQL.\n", cfg.Host, cfg.Port)
			}

			if toURL == "" {
				toURL = os.Getenv("PAD_DATABASE_URL")
			}
			if toURL == "" {
				return fmt.Errorf("target PostgreSQL URL required: use --to or set PAD_DATABASE_URL")
			}

			// Open source SQLite
			fmt.Fprintf(os.Stderr, "Opening SQLite database: %s\n", fromPath)
			srcStore, err := store.New(fromPath)
			if err != nil {
				return fmt.Errorf("open SQLite: %w", err)
			}
			defer srcStore.Close()

			// Open target PostgreSQL
			fmt.Fprintf(os.Stderr, "Connecting to PostgreSQL: %s\n", maskPassword(toURL))
			dstStore, err := store.NewPostgres(toURL)
			if err != nil {
				return fmt.Errorf("open PostgreSQL: %w", err)
			}
			defer dstStore.Close()

			// PREFLIGHT: refuse BEFORE moving anything (DOC-2823 S3).
			//
			// The reason this is a preflight and not an error mid-copy is the
			// shape of the failure it replaces. A legacy row carrying a NUL
			// reaches PostgreSQL's jsonb parser during ImportWorkspace and
			// fails there — at a point where earlier workspaces have already
			// been written, so the operator is left with a half-moved
			// database and an error naming a driver, not a cause. The scan is
			// read-only and cheap next to the copy it guards.
			//
			// It does NOT repair: a migration that rewrites user content
			// would be deciding consent for the operator, so this prints the
			// exact command that asks for it.
			if err := preflightNULForMigration(srcStore, fromPath); err != nil {
				return err
			}

			// ONE SNAPSHOT ACROSS THE WHOLE MIGRATION (BUG-3072).
			//
			// Every read below runs on this transaction: the workspace list,
			// the unflushed-edits gate, and every workspace's export. It is
			// opened BEFORE the gate and released only after the last import,
			// so the whole command is one instant.
			//
			// WHAT THE TRANSACTION BUYS is that nothing can commit underneath
			// it. SQLite has one write lock and `_txlock=immediate` takes it
			// here, on Begin — measured on BUG-3072: another handle's write
			// stays blocked for as long as this is held and lands only after
			// the commit. That is what makes the bundle internally consistent,
			// and it is a real defect closed rather than a tidy-up:
			// ExportWorkspace used to issue six pooled queries with nothing
			// enclosing them, so a concurrent writer could land between any two
			// SECTIONS and produce a bundle that disagrees with itself — an
			// item naming a collection captured before it existed, a link whose
			// endpoint arrived after the items section was read. It is also why
			// the gate below can no longer measure a different instant than the
			// bundles it is gating.
			//
			// The *Q read variants are used throughout for a narrower reason,
			// stated where they are defined: while ONE transaction spans the
			// whole run the pool would answer identically, so threading the
			// executor is what stops that from being load-bearing. Split this
			// transaction and pooled reads diverge silently; transaction-scoped
			// ones do not.
			//
			// THE SNAPSHOT IS NOT WHAT STOPS A CONCURRENT APPEND FROM BEING
			// LOST. Measured on BUG-3072: busy_timeout belongs to the
			// APPENDER's connection, so holding this lock DEFERS that write
			// rather than refusing it, and the deferred write then lands in the
			// file this command is about to abandon. What refuses it is the
			// marker installed below, published by this transaction's COMMIT.
			//
			// A rollback anywhere before that commit leaves the source
			// completely untouched and the command re-runnable.
			snapshot, err := srcStore.BeginSnapshot()
			if err != nil {
				return fmt.Errorf("open migration snapshot on %s: %w", fromPath, err)
			}
			committed := false
			defer func() {
				if !committed {
					_ = snapshot.Rollback()
				}
			}()

			// List workspaces from source
			workspaces, err := srcStore.ListWorkspacesQ(snapshot)
			if err != nil {
				return fmt.Errorf("list workspaces: %w", err)
			}

			claims, err := srcStore.WorkspaceSlugClaimsQ(snapshot)
			if err != nil {
				return fmt.Errorf("read workspace slug claims: %w", err)
			}
			claimCounts := make(map[string]int)
			for _, id := range claims {
				claimCounts[id]++
			}
			liveIDs := make(map[string]bool, len(workspaces))
			for _, ws := range workspaces {
				liveIDs[ws.ID] = true
			}
			for slug, id := range claims {
				// Only migrated workspaces can own claims at the destination.
				if !liveIDs[id] || claimCounts[id] == 1 {
					delete(claims, slug)
				}
			}
			if len(claims) != 0 {
				existing, err := dstStore.WorkspaceSlugClaims()
				if err != nil {
					return fmt.Errorf("read destination workspace slug claims: %w", err)
				}
				if len(existing) != 0 {
					return fmt.Errorf("migrating workspace aliases requires a fresh destination to preserve their ownership; nothing was migrated")
				}
			}

			if len(workspaces) == 0 && len(claims) == 0 {
				fmt.Fprintln(os.Stderr, "No workspaces found in SQLite database.")
				return nil
			}

			fmt.Fprintf(os.Stderr, "Found %d workspace(s) to migrate:\n", len(workspaces))
			for _, ws := range workspaces {
				fmt.Fprintf(os.Stderr, "  - %s (%s)\n", ws.Name, ws.Slug)
			}
			fmt.Fprintln(os.Stderr)

			// BUG-3032: refuse the migration while any item's stored body is
			// BEHIND its live collaborative document.
			//
			// This gate exists here and nowhere else because this is the only
			// door that ABANDONS its source database. The bundle carries no
			// op-log — models.WorkspaceExport enumerates its sections and
			// item_yjs_updates is not among them — and ImportWorkspace writes
			// ItemExport.Content back as the destination's canonical content.
			// Everywhere else a stale body is merely served late and the real
			// text stays reachable: the two HTTP export/import doors leave the
			// source workspace in place, a cross-workspace copy leaves the
			// source item untouched, and `pad db backup` / `pad db restore`
			// don't come through here at all (VACUUM INTO / pg_dump copy the
			// whole database, op-log included). After this command the operator
			// switches to Postgres and the SQLite file stops being read, so the
			// same staleness is permanent loss.
			//
			// THE CHECK COVERS EVERY WORKSPACE BEFORE THE FIRST IMPORT, so the
			// refusal can truthfully say nothing has been migrated — the same
			// promise the NUL preflight above makes. It is one indexed EXISTS
			// per item rather than a scan of pre-built bundles, which would mean
			// holding every workspace in memory to read one field.
			//
			// The remedy is a browser tab, or a RUNNING server's op-log recovery
			// (TASK-2198 U4, internal/materialize), which this command cannot
			// use: it runs with the server stopped. The two other server-side
			// paths that touch the op-log, PruneAndApply and ForceRefreshRoom,
			// write CALLER-supplied content and prune, which would DISCARD
			// exactly these edits. That is why the escape hatch is named for
			// what it does to the data.
			pendingByWorkspace := map[string][]store.PendingFlushItem{}
			pendingTotal := 0
			for _, ws := range workspaces {
				pending, err := srcStore.ListItemsPendingContentFlushQ(snapshot, ws.ID)
				if err != nil {
					return fmt.Errorf("check for unflushed edits in %s: %w", ws.Slug, err)
				}
				if len(pending) > 0 {
					pendingByWorkspace[ws.Slug] = pending
					pendingTotal += len(pending)
				}
			}
			report, err := gateUnflushedEdits(workspaces, pendingByWorkspace, pendingTotal, discardUnflushedEdits)
			if report != "" {
				fmt.Fprint(os.Stderr, report)
			}
			if err != nil {
				return err
			}

			migrated := 0
			archivedFiles := 0
			var droppedAll []migrateDropped
			destinationIDs := make(map[string]string)
			for _, ws := range workspaces {
				fmt.Fprintf(os.Stderr, "Migrating workspace: %s...\n", ws.Name)

				// A FAILURE HERE IS FATAL, where it used to `continue`
				// (BUG-3072).
				//
				// Skipping was defensible while the command's only effect was
				// on the DESTINATION: a workspace that failed to copy simply
				// was not there, the exit status said so, and the source was
				// untouched. It stops being defensible the moment success
				// MARKS the source as abandoned. A partial run must leave the
				// source unmarked and fully usable, so there is exactly one
				// outcome in which the marker goes on: every workspace
				// migrated. Anything else rolls the snapshot back.
				data, err := srcStore.ExportWorkspaceQ(snapshot, ws.Slug)
				if err != nil {
					return fmt.Errorf("export %s: %w (nothing has been marked; the SQLite database is unchanged)", ws.Slug, err)
				}

				// BUG-3032: the pre-pass above closes the
				// all-or-nothing question, not the TOCTOU one. It reads the
				// database at one instant; `ExportWorkspace` reads it at
				// another, and a tab can append to the op-log in between — so a
				// bundle can carry `content_state` on an item the pre-pass saw
				// as current, and without this check the migration would import
				// that body and then abandon the only copy of the real text.
				//
				// The check is on the BUNDLE rather than on the database, which
				// is the point: the bundle is the artifact about to be written,
				// its marker was evaluated against the row it actually
				// serialised, and no window separates the two. That makes the
				// guarantee exact for the bytes that move, where the pre-pass
				// can only ever be exact for the moment it ran.
				//
				// It costs nothing — the marker is already in hand — and in the
				// intended procedure (docs/backup.md: stop the server, then
				// migrate) it can never fire, because nothing is appending. It
				// exists for the operator who did not stop the server, which
				// nothing enforces.
				if report, err := gateLateStale(ws.Slug, staleBundleItems(data), migrated, discardUnflushedEdits); err != nil {
					fmt.Fprint(os.Stderr, report)
					return err
				}

				stats := fmt.Sprintf("%d collections, %d items, %d comments, %d schedule gates",
					len(data.Collections), len(data.Items), len(data.Comments), len(data.ScheduleGates))

				// Empty source: this is an operator-run copy of an existing
				// workspace, not a creation surface, and inventing "cli"
				// here would relabel every migrated workspace's origin.
				// Fatal for the same reason the export is (BUG-3072). The
				// DESTINATION is left partially populated by a mid-loop
				// failure — that is pre-existing, there is no transaction
				// spanning two databases, and this unit does not change it.
				// What this unit does guarantee is the half it can: the
				// SOURCE is unmarked, so the operator still has a working
				// database to re-run from.
				moved, drops, files, err := migrateWorkspaceWithAttachments(dstStore, srcStore, snapshot, ws.ID, data, os.Stderr)
				if err != nil {
					return fmt.Errorf("import %s: %w (nothing has been marked; the SQLite database is unchanged, "+
						"but PostgreSQL is now PARTIALLY populated — drop and recreate it before re-running)", ws.Slug, err)
				}

				if claimCounts[ws.ID] > 1 {
					if moved.Slug != ws.Slug {
						return fmt.Errorf("canonical slug %q changed while migrating its aliases; SQLite is unchanged and PostgreSQL is partially populated", ws.Slug)
					}
					destinationIDs[ws.ID] = moved.ID
				}
				if len(drops) > 0 {
					droppedAll = append(droppedAll, migrateDropped{Workspace: ws.Name, Drops: drops})
				}
				archivedFiles += files.ArchivedItemOriginals
				fmt.Fprintf(os.Stderr, "  OK: %s, %d attachments\n", stats, files.Originals)
				migrated++
			}

			if len(claims) != 0 {
				for slug, sourceID := range claims {
					if id := destinationIDs[sourceID]; id != "" {
						claims[slug] = id
					}
				}
				if err := dstStore.ImportWorkspaceSlugClaims(claims); err != nil {
					return fmt.Errorf("restore workspace slug claims: %w (SQLite is unchanged and PostgreSQL is partially populated)", err)
				}
			}

			// Every workspace landed, so this is the one path that marks the
			// source (BUG-3072). The two arms above return on any failure, so
			// `migrated < len(workspaces)` is now unreachable here — the check
			// that used to live at this spot said "some workspaces failed",
			// which can no longer be true of a run that reaches this line.
			//
			// The order is: mark INSIDE the snapshot, then commit. The commit
			// publishes the refusal triggers and releases the write lock in
			// one step, which is the only ordering in which an appender that
			// has been waiting out its busy_timeout cannot slip between the
			// lock going away and the refusal existing. Measured on BUG-3072:
			// that append then returns SQLITE_CONSTRAINT_TRIGGER naming the
			// migration, where before it returned nil.
			//
			// maskPassword, not toURL: this string is WRITTEN INTO the
			// database and rendered in every refusal message thereafter, so a
			// password in the connection URL would be persisted in the clear
			// and printed to anyone who trips a trigger.
			if err := srcStore.MarkMigratedTx(snapshot, maskPassword(toURL)); err != nil {
				return fmt.Errorf("mark %s as migrated: %w (nothing has been marked; the SQLite database is unchanged, "+
					"but PostgreSQL is now fully populated)", fromPath, err)
			}
			if err := snapshot.Commit(); err != nil {
				// A FAILED COMMIT HAS AN OUTCOME THIS CODE DOES NOT KNOW, and
				// every other failure message in this command can honestly
				// promise the source is unchanged because a rollback undoes
				// the work. This one cannot: the transaction is finished
				// either way, and the deferred Rollback cannot undo a commit
				// that did land. Asserting "unchanged" here would be the exact
				// failure this whole unit exists to remove — telling an
				// operator something about a one-shot irreversible command
				// that nobody measured.
				//
				// So it is MEASURED. The marker is the observable, and reading
				// it on the pool — a different connection from the dead
				// transaction — distinguishes the three real outcomes. Only
				// the third is genuinely unknown, and it says so rather than
				// picking the comfortable answer.
				committed = true // the tx is finished; the deferred rollback has nothing to do
				remedy, checkErr := srcStore.MigratedRemedy()
				switch {
				case checkErr != nil:
					return fmt.Errorf("commit migration snapshot on %s: %w — and re-reading the marker "+
						"afterwards ALSO failed (%v), so whether the commit landed is UNKNOWN. PostgreSQL "+
						"is fully populated. Do NOT re-run until you check: `pad server start` against %s "+
						"either works (the commit did not land) or refuses naming PostgreSQL (it did)",
						fromPath, err, checkErr, fromPath)
				case remedy != "":
					// The commit landed despite the error. Everything the
					// operator asked for has happened, so reporting failure
					// would send them to re-run a migration that is complete.
					fmt.Fprintf(os.Stderr, "WARNING: committing the migration snapshot on %s reported an "+
						"error (%v), but the marker is present, so the commit DID land. The migration is "+
						"COMPLETE — do not re-run it.\n", fromPath, err)
				default:
					return fmt.Errorf("commit migration snapshot on %s: %w (verified: the marker is absent, "+
						"so the SQLite database is unchanged — but PostgreSQL is now fully populated, so "+
						"drop and recreate it before re-running)", fromPath, err)
				}
			} else {
				committed = true
			}

			fmt.Fprintf(os.Stderr, "\nMigration complete: %d/%d workspace(s) migrated.\n", migrated, len(workspaces))
			fmt.Fprintf(os.Stderr, "%s is now marked as migrated and will refuse writes and refuse to be opened.\n", fromPath)

			fmt.Fprintln(os.Stderr, "\nNext steps:")
			fmt.Fprintln(os.Stderr, "  1. Set PAD_DB_DRIVER=postgres and PAD_DATABASE_URL in your environment")
			fmt.Fprintln(os.Stderr, "  2. Attachment files are not moved: the new server must use the same data directory, or a copy of its attachments folder")
			fmt.Fprintln(os.Stderr, "  3. Start the server: pad server start")
			fmt.Fprintln(os.Stderr, "  4. Run 'pad auth setup' to create an admin account on the new database")
			fmt.Fprintln(os.Stderr, "  5. Verify your data in the web UI")
			printMigrateArchivedFiles(os.Stderr, archivedFiles)
			printMigrateDropSummary(os.Stderr, droppedAll, fromPath)

			return nil
		},
	}

	cmd.Flags().StringVar(&fromPath, "from", "", "SQLite database path (default: server-resolved — PAD_DB_PATH > PAD_DATA_DIR/pad.db > ~/.pad/pad.db)")
	cmd.Flags().StringVar(&toURL, "to", "", "PostgreSQL connection URL (default: PAD_DATABASE_URL)")
	cmd.Flags().BoolVar(&forceLiveServer, "force", false,
		"migrate even though a Pad server appears to be running, OR the config needed to check for one "+
			"could not be read (an edit made during the migration may be lost)")
	cmd.Flags().BoolVar(&discardUnflushedEdits, "discard-unflushed-edits", false,
		"migrate even though some items have edits only in the collaborative op-log, permanently losing them")

	return cmd
}

// gateLateStale is the invariant check on a built bundle: no item the bundle
// carries may be marked as behind its live collaborative document (BUG-3032,
// reshaped by BUG-3072 and BUG-3077).
//
// WHAT IT USED TO BE, AND WHY THAT CHANGED. It was written as a TOCTOU gate:
// the pre-pass read the database at one instant, ExportWorkspace read it at
// another, and an editor could append between the two. BUG-3072 put the
// pre-pass and every export inside ONE snapshot transaction, so those two
// reads are now the same instant by construction and no editor can slip
// between them. The race it was built for cannot occur any more.
//
// SO ITS MESSAGE HAD TO CHANGE, not just its plumbing. Telling an operator
// that "an editor appended while this command was running" is now telling them
// something that cannot have happened, and sending them to stop a server that
// is not the problem. If this fires with discard=false, the pre-pass passed
// these items and the bundle then read them stale INSIDE one snapshot — which
// is a defect in this command, not an operator error, and the message says so
// and asks for it to be filed.
//
// `discard` is BUG-3077, and without it the gate made
// `--discard-unflushed-edits` unreachable: the pre-pass returns (warning, nil)
// under that flag, nothing flushes those items in between, so the bundle still
// carries the marker on exactly them and this refused what the operator had
// just been shown and had just approved. The flag worked only when there was
// nothing to discard — and the unflushed-edits refusal names it as the only
// way out, so an operator whose edits were in a tab that is now gone was
// pointed at a door that was nailed shut.
//
// Separated from the command's RunE for the reason gateUnflushedEdits is: the
// wording is the whole product here, and a message reachable only by running
// two live databases is a message nobody checks until an operator hits it
// during a migration they cannot retry.
//
// `migratedSoFar` is what makes this message different from the pre-pass's.
// The pre-pass runs before the first import and can promise nothing has been
// migrated; this fires mid-loop, so earlier workspaces are already in
// PostgreSQL and claiming otherwise would be false. It says PARTIALLY
// populated instead — still true of the Postgres side, which BUG-3072's
// source-side snapshot does not span — and only falls back to the pre-pass's
// promise when the count is genuinely 0.
func gateLateStale(wsSlug string, stale []store.PendingFlushItem, migratedSoFar int, discard bool) (string, error) {
	if len(stale) == 0 {
		return "", nil
	}
	// The operator was shown these items by the pre-pass and chose to lose
	// them. Re-refusing here would be the command changing its mind about a
	// decision it already took the operator's answer on.
	if discard {
		return "", nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\nINTERNAL: %d item(s) in %s passed the pre-flight check and then read as\n", len(stale), wsSlug)
	fmt.Fprint(&b, "stale in the exported bundle. Both reads run inside one snapshot transaction,\n")
	fmt.Fprint(&b, "so this cannot be an editor appending mid-migration — it is a defect in\n")
	fmt.Fprint(&b, "migrate-to-pg. Refusing rather than migrating a body whose real text this\n")
	fmt.Fprint(&b, "migration would then abandon:\n\n")
	for _, it := range stale {
		fmt.Fprintf(&b, "    %-12s %s\n", it.Ref, it.Title)
	}
	fmt.Fprint(&b, "\nPlease report this, with the refs above (BUG-3072 / BUG-3077 for context).\n")
	if migratedSoFar > 0 {
		fmt.Fprintf(&b, "%d workspace(s) were already migrated before this refusal; the destination is "+
			"PARTIALLY populated.\n", migratedSoFar)
	} else {
		fmt.Fprint(&b, "Nothing has been migrated.\n")
	}
	fmt.Fprintf(&b, "The SQLite database at the source is UNCHANGED and has NOT been marked as migrated.\n")
	return b.String(), fmt.Errorf("%s: %d item(s) read as stale inside the migration snapshot; refused", wsSlug, len(stale))
}

// staleBundleItems names the items in a built bundle whose bodies the exporter
// marked as behind their live collaborative documents (BUG-3032).
//
// It reads the bundle's OWN marker rather than re-querying, which is what makes
// it a TOCTOU fix rather than a second race: the marker was evaluated in the
// same SELECT that read the body, so bundle and marker cannot disagree, and
// there is no instant between them for an editor to slip into.
//
// Ref falls back to the slug when the bundle carries no collection prefix for
// the item, on the same reasoning as ListItemsPendingContentFlush: a refusal
// exists to tell an operator what to open, and a fabricated "PREFIX-0" sends
// them looking for something that does not exist.
//
// Only applied_pending_flush counts. superseded_set_aside (BUG-3244) marks
// edits the bundle CARRIES (ItemExport.CollabSetAside), so migrating them loses
// nothing and opening a tab would not recover them anyway. An item holding
// both reads superseded_set_aside here, which is why the pre-export gate asks
// the op-log on its own and runs first.
func staleBundleItems(data *models.WorkspaceExport) []store.PendingFlushItem {
	if data == nil {
		return nil
	}
	prefix := map[string]string{}
	for _, c := range data.Collections {
		prefix[c.ID] = c.Prefix
	}
	var out []store.PendingFlushItem
	for _, it := range data.Items {
		if it.ContentState != models.ContentStatePendingFlush {
			continue
		}
		ref := it.Slug
		if p := prefix[it.CollectionID]; p != "" && it.ItemNumber > 0 {
			ref = fmt.Sprintf("%s-%d", p, it.ItemNumber)
		}
		out = append(out, store.PendingFlushItem{Ref: ref, Title: it.Title})
	}
	return out
}

// gateUnflushedEdits decides whether a SQLite→PostgreSQL migration may proceed
// when some items' stored bodies are BEHIND their live collaborative documents
// (BUG-3032), and renders the operator-facing detail block either way.
//
// Separated from the command's RunE, and the reason is the NUL gate next door:
// its logic is reachable from a test without two live databases, which is why
// its refusal wording and its exit-status arithmetic both have coverage. A gate
// whose only entry point is a cobra RunE that opens two stores from the
// environment is a gate whose message nobody checks until an operator reads it
// during a migration they cannot retry.
//
// Returns (report, nil) to proceed — report non-empty only under the discard
// flag, carrying the WARNING banner so the loss lands on the terminal record
// rather than being implied by a flag name in shell history — and ("", err) to
// refuse, with the detail block inside the error so the caller cannot print a
// refusal without its reason. `workspaces` supplies the ORDER and the display
// names; a workspace with no pending items contributes nothing.
func gateUnflushedEdits(workspaces []models.Workspace, pending map[string][]store.PendingFlushItem, total int, discard bool) (string, error) {
	if total == 0 {
		return "", nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n%d item(s) have edits that exist only in the collaborative op-log,\n", total)
	fmt.Fprint(&b, "which this migration does NOT carry. Their bodies would arrive in PostgreSQL\n")
	fmt.Fprint(&b, "as they stand in SQLite now — missing those edits — and the SQLite database\n")
	fmt.Fprint(&b, "holding the real text is abandoned after this command.\n\n")
	for _, ws := range workspaces {
		items := pending[ws.Slug]
		if len(items) == 0 {
			continue
		}
		fmt.Fprintf(&b, "  %s (%s):\n", ws.Name, ws.Slug)
		for _, it := range items {
			fmt.Fprintf(&b, "    %-12s %s\n", it.Ref, it.Title)
		}
	}
	// The remedy a stopped server leaves. A running server's op-log recovery
	// (TASK-2198 U4) also moves this content into items.content, but this
	// command runs with the server stopped; the other two server-side paths
	// that touch the op-log, PruneAndApply and ForceRefreshRoom, write
	// CALLER-supplied content and prune, which would DISCARD exactly these edits.
	fmt.Fprint(&b, "\nOpen each of those items in the web UI so the tab flushes its pending edits\n")
	fmt.Fprint(&b, "into the database, then re-run this command. To migrate anyway and lose those\n")
	fmt.Fprint(&b, "edits, re-run with --discard-unflushed-edits.\n")

	if !discard {
		return "", fmt.Errorf("%s\n%d item(s) carry unflushed edits; nothing has been migrated", b.String(), total)
	}
	return "WARNING: --discard-unflushed-edits was given, so these edits will be LOST:\n" + b.String() + "\n", nil
}

// maskPassword replaces the password in a PostgreSQL URL for safe display.
func maskPassword(pgURL string) string {
	u, err := url.Parse(pgURL)
	if err != nil {
		return "***"
	}
	if _, hasPW := u.User.Password(); hasPW {
		u.User = url.UserPassword(u.User.Username(), "***")
	}
	return u.String()
}

// --- audit-log ---

// preflightNULForMigration refuses a SQLite-to-PostgreSQL migration whose
// source carries values PostgreSQL will not accept, listing them and naming the
// repair command.
//
// Nothing has been written to the destination when this runs — it sits above
// the workspace loop, which is the whole point: the failure it replaces
// happened partway through the copy.
//
// ONE CHECK: the scan's violations. That means values every layer refuses for
// a NUL, and, since BUG-3222 (c31fb06c), values that are not valid UTF-8,
// which PostgreSQL refuses too. It used to be two. A NUL in a value shadowed by a LITERAL duplicate key was invisible to
// every layer until BUG-2812, so pre-filter matches the predicate cleared were
// kept as a SUSPECT class and cast on the destination. The token walk reports
// that shape as a violation, and the suspects left were doubled-backslash
// literals the destination accepts, so the class and its destination cast were
// deleted (BUG-3220). ScanNUL judges STORED BYTES, so the same holds for a value
// any earlier release wrote; the PostgreSQL 12 and 17 matrix behind that is on
// BUG-3220's trail.
func preflightNULForMigration(src *store.Store, fromPath string) error {
	report, err := src.ScanNUL()
	if err != nil {
		return fmt.Errorf("NUL preflight: %w", err)
	}
	if !report.Applicable {
		return nil
	}

	// REFUSE only on rows the migration will actually copy. It reads the
	// tables store.MigratedTables names; a NUL in users, platform settings,
	// sessions or the oauth tables cannot break a copy that never touches them,
	// and blocking on one would demand the operator rewrite content unrelated
	// to the migration they asked for.
	//
	// The others are still REPORTED, below. They are real, `pad db scan-nul`
	// lists them, and staying silent about a broken row because this
	// particular command does not care about it would be the
	// information-discarding this preflight already had to be corrected for
	// once.
	migrated := store.MigratedTables()
	var blocking []store.NULViolation
	var elsewhere []store.NULViolation
	for _, v := range report.Violations {
		if migrated[v.Table] {
			blocking = append(blocking, v)
		} else {
			elsewhere = append(elsewhere, v)
		}
	}

	if n := len(elsewhere); n > 0 {
		fmt.Fprintf(os.Stderr,
			"\nNOTE: %d value(s) carrying a NUL or invalid UTF-8 are in tables this migration does not copy\n"+
				"(users, platform settings, auth data). They do not block it, and\n"+
				"'%s' will repair them:\n\n", n, repairNULCommandHint)
		for _, v := range elsewhere {
			fmt.Fprintf(os.Stderr, "  %s\n", v)
		}
	}

	if len(blocking) == 0 {
		return nil
	}

	fmt.Fprintf(os.Stderr, "\nPreflight found %d stored value(s) in %s that PostgreSQL will not accept:\n\n",
		len(blocking), fromPath)
	for _, v := range blocking {
		fmt.Fprintf(os.Stderr, "  %s\n", v)
	}
	fmt.Fprintf(os.Stderr, "\nEach carries a NUL or invalid UTF-8. PostgreSQL refuses a NUL in text (SQLSTATE 22021),\n"+
		"a NUL escape in jsonb (22P05) and invalid UTF-8 (22021). Migrating risks failing partway through the copy, after\n"+
		"some workspaces have already moved, so it is refused up front.\n\n"+
		"Nothing has been migrated. Repair them first:\n\n    %s\n\n"+
		"then re-run this command. To see the same list without migrating: pad db scan-nul\n",
		repairNULCommandHint)

	// The count of BLOCKING rows, the same number the listing above printed.
	// An earlier version returned a different total than it listed, and a
	// refusal whose own reason disagrees with its list is worse than either.
	return fmt.Errorf("%d stored value(s) carry a NUL or invalid UTF-8; nothing was migrated", len(blocking))
}

// migrateImportWorkspace lands one exported workspace in the destination of
// `pad db migrate-to-pg`. Empty source: an operator-run copy is not a creation
// surface. The slug is preserved verbatim (BUG-3769): every other import door
// canonicalizes it, but this is the same workspace on a new database, and its
// slug is already in URLs, bookmarks and .pad.toml links.
func migrateImportWorkspace(dst *store.Store, data *models.WorkspaceExport) (*models.Workspace, error) {
	ws, _, err := migrateImportWorkspaceReporting(dst, data, io.Discard)
	return ws, err
}

// migrateDropped is one workspace's refused schedules, for the closing summary.
type migrateDropped struct {
	Workspace string
	Drops     []models.ImportScheduleDrop
}

// migrateImportWorkspaceReporting is migrateImportWorkspace that also prints
// each schedule the import refused, as it happens, and returns them (TASK-4104).
// Print-only: the SQLite source is untouched, so nothing is lost.
func migrateImportWorkspaceReporting(dst *store.Store, data *models.WorkspaceExport, w io.Writer) (*models.Workspace, []models.ImportScheduleDrop, error) {
	ws, rep, err := migrateImportWorkspaceReport(dst, data, w)
	if err != nil {
		return nil, nil, err
	}
	return ws, rep.DroppedSchedules, nil
}

// migrateWorkspaceWithAttachments is the command's step for one workspace: the
// import, then the attachment rows the export does not carry (BUG-5516), read
// on the same snapshot q the export was.
func migrateWorkspaceWithAttachments(dst, src *store.Store, q store.Queryer, sourceWorkspaceID string, data *models.WorkspaceExport, w io.Writer) (*models.Workspace, []models.ImportScheduleDrop, store.MigratedAttachments, error) {
	ws, rep, err := migrateImportWorkspaceReport(dst, data, w)
	if err != nil {
		return nil, nil, store.MigratedAttachments{}, err
	}
	files, err := dst.CopyWorkspaceAttachments(src, q, sourceWorkspaceID, ws.ID, rep.ItemIDs)
	if err != nil {
		return nil, nil, store.MigratedAttachments{}, fmt.Errorf("copy attachment records: %w", err)
	}
	return ws, rep.DroppedSchedules, files, nil
}

// printMigrateArchivedFiles says what happens to the files of archived items,
// which the migration leaves behind.
func printMigrateArchivedFiles(w io.Writer, n int) {
	if n == 0 {
		return
	}
	fmt.Fprintf(w, "\n%d attachment file(s) belong to archived items, which were not migrated. The server deletes those files\n", n)
	fmt.Fprintln(w, "after the cleanup grace period (PAD_ORPHAN_GC_GRACE, 30 days by default). Copy them first if you need them.")
}

// migrateImportWorkspaceReport imports data, verifies its schedule gates and
// prints the schedules the import refused.
func migrateImportWorkspaceReport(dst *store.Store, data *models.WorkspaceExport, w io.Writer) (*models.Workspace, store.ImportReport, error) {
	ws, rep, err := dst.ImportWorkspaceWithReport(data, "", "", "", store.WithPreservedSlug())
	if err != nil {
		return nil, store.ImportReport{}, err
	}
	if len(data.ScheduleGates) > 0 {
		restored, err := dst.ExportWorkspace(ws.Slug)
		if err != nil {
			return nil, store.ImportReport{}, fmt.Errorf("verify migrated schedule gates: %w", err)
		}
		if err := verifyMigratedGates(data, restored, rep.ItemIDs); err != nil {
			return nil, store.ImportReport{}, err
		}
		fmt.Fprintf(w, "  %d schedule gates verified\n", len(restored.ScheduleGates))
	}
	printImportScheduleDrops(w, rep.DroppedSchedules)
	return ws, rep, nil
}

// verifyMigratedGates compares the captured gate data after remapping source
// item and schedule ids to the destination. Reading the bundle never opens gates.
func verifyMigratedGates(source, restored *models.WorkspaceExport, items map[string]string) error {
	if len(source.ScheduleGates) != len(restored.ScheduleGates) {
		return fmt.Errorf("migrated schedule gate count differs: source %d, destination %d", len(source.ScheduleGates), len(restored.ScheduleGates))
	}
	scheduleItems := map[string]string{}
	for _, sc := range source.Schedules {
		scheduleItems[sc.ID] = sc.ItemID
	}
	destinationSchedules := map[string]string{}
	for _, sc := range restored.Schedules {
		destinationSchedules[sc.ItemID] = sc.ID
	}
	gates := map[[2]string]models.ScheduleGateExport{}
	for _, g := range restored.ScheduleGates {
		g.ID = ""
		gates[[2]string{g.BlockedItemID, g.BlockerItemID}] = g
	}
	for _, g := range source.ScheduleGates {
		g.ID = ""
		g.BlockedItemID, g.BlockerItemID = items[g.BlockedItemID], items[g.BlockerItemID]
		if g.BlockerScheduleID != nil {
			id := destinationSchedules[items[scheduleItems[*g.BlockerScheduleID]]]
			g.BlockerScheduleID = &id
		}
		if got, ok := gates[[2]string{g.BlockedItemID, g.BlockerItemID}]; !ok || !reflect.DeepEqual(g, got) {
			return fmt.Errorf("migrated schedule gate differs from its source")
		}
	}
	return nil
}

// printMigrateDropSummary closes the run, where an operator looks, saying how
// many schedules were not carried and where they still are.
func printMigrateDropSummary(w io.Writer, dropped []migrateDropped, fromPath string) {
	total := 0
	for _, d := range dropped {
		for _, drop := range d.Drops {
			total += dropRecords(drop)
		}
	}
	if total == 0 {
		return
	}
	fmt.Fprintf(w, "\n%d schedule record(s) (schedules, overrides, journal rows or time links) were NOT carried to PostgreSQL. Their rows are still in %s, which is now marked\n", total, fromPath)
	fmt.Fprintf(w, "as migrated, so pad will not open it: read them with sqlite3 %s (tables item_schedules,\n", shellQuote(fromPath))
	fmt.Fprintln(w, "schedule_occurrences, schedule_occurrence_overrides, schedule_changes, schedule_links and schedule_link_overrides), or from a `pad db backup` copy taken before the migration. Per workspace:")
	for _, d := range dropped {
		n := 0
		for _, drop := range d.Drops {
			n += dropRecords(drop)
		}
		fmt.Fprintf(w, "  %s: %d\n", d.Workspace, n)
	}
}

// shellQuote single-quotes s for a POSIX shell, so a printed command pastes as
// one argument whatever s holds (TASK-4104).
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
