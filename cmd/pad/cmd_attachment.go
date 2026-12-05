package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/PerpetualSoftware/pad/internal/attachments"
	goMime "mime"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/PerpetualSoftware/pad/internal/cli"
)

// attachmentCmd is the root for `pad attachment ...` operations.
func attachmentCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "attachment",
		Short: "Upload, download, view, list, delete, and restore item attachments",
		RunE:  unknownSubcommandRun,
		Long: `Upload, download, view, list, delete, and restore attachments (images, files) on items.

Attachments belong to a workspace and may optionally reference an item.
Pass "-" as the item argument to upload without associating with any item.
An unattached image does not render on share pages even when an item embeds
it, because a share serves only attachments its items own. Prefer uploading
to the item; "pad attachment attach" fixes one after the fact.

For agents: ALWAYS use these CLI commands to read attachments — never read
directly from ~/.pad/attachments/. The CLI goes through the authenticated
REST API, which works on local SQLite, Pad Cloud, and remote/Postgres
deployments and respects workspace ACLs.`,
		Example: `  pad attachment list                                # all workspace attachments
  pad attachment list --item TASK-5                  # attachments on a specific item
  pad attachment list --category image --limit 20    # filter + paginate
  pad attachment show <attachment-id>                # metadata only (HEAD)
  pad attachment view <attachment-id>                # save to temp file, print path
  pad attachment view <attachment-id> -o ./pic.png   # save to a chosen path
  pad attachment upload TASK-5 ./screenshot.png      # upload + attach to item
  pad attachment attach <attachment-id> TASK-5       # attach an unattached upload
  pad attachment download <attachment-id> ./pic.png  # download to explicit path
  pad attachment delete <attachment-id> [<id>...]    # delete after confirming (-y to skip)
  pad attachment restore <attachment-id> [<id>...]   # undo a delete within the restore window`,
	}

	cmd.AddCommand(
		attachmentUploadCmd(),
		attachmentAttachCmd(),
		attachmentDownloadCmd(),
		attachmentViewCmd(),
		attachmentShowCmd(),
		attachmentListCmd(),
		attachmentDeleteCmd(),
		attachmentRestoreCmd(),
	)
	return cmd
}

func attachmentUploadCmd() *cobra.Command {
	var filenameFlag string

	cmd := &cobra.Command{
		Use:   "upload <item-ref-or-dash> <path>",
		Short: "Upload a file as an item attachment",
		Long: `Upload a file. The first argument is the parent item (issue ref or slug).
Use "-" to upload without associating with any item. Prefer the item: an
unattached image does not render on share pages even when an item embeds it,
because a share serves only attachments its items own. To fix one afterwards,
run "pad attachment attach <attachment-id> <item-ref>".`,
		Example: `  pad attachment upload TASK-5 ./screenshot.png
  pad attachment upload - ./standalone.pdf
  pad attachment upload TASK-5 ./design.pdf --filename "Design v2.pdf"`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			itemArg := args[0]
			path := args[1]

			// "-" means "no parent item".
			itemRef := ""
			if itemArg != "" && itemArg != "-" {
				// Resolve via GetItem so the user can pass either a ref
				// like TASK-5 or a slug — and we fail fast with a useful
				// error if the item doesn't exist.
				it, err := client.GetItem(ws, itemArg)
				if err != nil {
					return fmt.Errorf("resolve item %q: %w", itemArg, err)
				}
				itemRef = it.ID
			}

			f, err := os.Open(path)
			if err != nil {
				return fmt.Errorf("open %s: %w", path, err)
			}
			defer f.Close()

			filename := filenameFlag
			if filename == "" {
				filename = filepath.Base(path)
			}

			result, err := client.UploadAttachment(ws, itemRef, filename, f)
			if err != nil {
				return err
			}

			if formatFlag == "json" {
				return cli.PrintJSON(result)
			}

			fmt.Printf("Uploaded %s (%s, %d bytes)\n", result.ID, result.MIME, result.Size)
			fmt.Printf("URL: %s\n", result.URL)
			if result.Width != nil && result.Height != nil {
				fmt.Printf("Dimensions: %d × %d\n", *result.Width, *result.Height)
			}
			fmt.Printf("Render mode: %s (category: %s)\n", result.RenderMode, result.Category)
			return nil
		},
	}

	cmd.Flags().StringVar(&filenameFlag, "filename", "", "override the stored filename (defaults to basename of path)")
	return cmd
}

// errAttachmentAttachUnsupported is returned before sending when the server
// does not advertise attachment_attach (TASK-2247). An older build has no such
// route, and its bare 404 would read as "attachment not found".
var errAttachmentAttachUnsupported = errors.New("this server does not support attaching an existing attachment " +
	"(it does not advertise attachment_attach); upgrade the server")

func attachmentAttachCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "attach <attachment-id> <item-ref>",
		Short: "Attach an unattached attachment to an item",
		Long: `Attach an attachment that was uploaded without an item ("upload -") to an item.

Share pages serve only attachments the shared item owns, so an unattached image
an item embeds renders as a placeholder there until it is attached to that item.

Only an unattached attachment can be attached; one that already belongs to an
item is refused, never moved. You must be able to edit the item, and you must
have uploaded the attachment or be a workspace owner.`,
		Example: `  pad attachment attach 3f2a9c1e-... TASK-5`,
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()
			if !client.ServerSupportsAttachmentAttach() {
				return errAttachmentAttachUnsupported
			}
			result, err := client.AttachAttachment(ws, args[0], args[1])
			if err != nil {
				return err
			}
			if formatFlag == "json" {
				return cli.PrintJSON(result)
			}
			fmt.Printf("Attached %s to %s\n", result.ID, args[1])
			return nil
		},
	}
}

// attachmentDeleteTarget is one id `attachment delete` resolved via HEAD.
type attachmentDeleteTarget struct {
	id       string
	filename string
	size     int64
}

func (t attachmentDeleteTarget) label() string {
	if t.filename == "" {
		return t.id
	}
	return fmt.Sprintf("%s (%s)", t.filename, humanSize(t.size))
}

// attachmentBatchError is the error of a command that acted on several
// attachment ids. With one id it is that id's own error, wrapped in an
// attachmentRefusalError that still unwraps to it, so an APIError keeps its code
// for the root's structured marker; with more it is a count, the per-id errors
// having gone to stderr already.
func attachmentBatchError(failed, total int, lastErr error, verb string) error {
	if failed == 0 {
		return nil
	}
	if total == 1 {
		return &attachmentRefusalError{err: lastErr}
	}
	return fmt.Errorf("%d of %d attachments failed to %s", failed, total, verb)
}

// attachmentRefusalError is the error of a single-id attachment show, delete or restore.
// The root error writer marks its not_found and plan_limit_exceeded
// refusals, which it leaves unmarked for every other command, so the stdio MCP
// transport reports the codes the remote one does.
type attachmentRefusalError struct{ err error }

func (e *attachmentRefusalError) Error() string { return e.err.Error() }
func (e *attachmentRefusalError) Unwrap() error { return e.err }

// attachmentRefusal returns the APIError of a single-id attachment
// show, delete or restore that answered 404 not_found or 403 plan_limit_exceeded.
func attachmentRefusal(err error) (*cli.APIError, bool) {
	var refusal *attachmentRefusalError
	if !errors.As(err, &refusal) {
		return nil, false
	}
	var apiErr *cli.APIError
	if !errors.As(refusal.err, &apiErr) {
		return nil, false
	}
	if (apiErr.Status == http.StatusNotFound && apiErr.Code == "not_found") || apiErr.AsPlanLimit() != nil {
		return apiErr, true
	}
	return nil, false
}

func attachmentDeleteCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "delete <attachment-id> [<attachment-id>...]",
		Short: "Delete one or more attachments",
		Long: `Delete attachments by id.

Each attachment is looked up first (HEAD) so the filename and size are shown
before anything is removed. Asks for confirmation unless --yes is given. With
--yes an id the lookup cannot find is still sent: the lookup refuses an
attachment whose item is archived, and delete accepts it.

A deleted attachment can be brought back with "pad attachment restore" until
the restore window closes: the server's orphan GC grace period (30 days by
default) less 15 minutes.

Every id is attempted: one that fails (not found, not permitted) is reported
on stderr and does not stop the rest, and the command exits non-zero if any
id failed. The server decides who may delete an attachment, per attachment;
an unknown id and one from another workspace both read as not found.`,
		Example: `  pad attachment delete 3f2a9c1e-...
  pad attachment delete 3f2a9c1e-... 8b1d77aa-... --yes`,
		Aliases: []string{"rm"},
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()
			errOut := cmd.ErrOrStderr()

			type result struct {
				ID       string `json:"id"`
				Filename string `json:"filename,omitempty"`
				Size     int64  `json:"size,omitempty"`
				Deleted  bool   `json:"deleted"`
				Error    string `json:"error,omitempty"`
			}
			var results []result
			failed := 0
			var lastErr error
			fail := func(id string, err error) {
				failed++
				lastErr = err
				results = append(results, result{ID: id, Error: err.Error()})
				if formatFlag != "json" {
					fmt.Fprintf(errOut, "%s: %v\n", id, err)
				}
			}

			var targets []attachmentDeleteTarget
			seen := map[string]bool{}
			for _, id := range args {
				if seen[id] {
					continue
				}
				seen[id] = true
				meta, err := client.HeadAttachment(ws, id, "")
				if err != nil {
					if yes {
						targets = append(targets, attachmentDeleteTarget{id: id})
						continue
					}
					fail(id, cli.AttachmentNotFound(err, id, ws))
					continue
				}
				name := parseAttachmentFilename(meta.ContentDisposition)
				if name == "" {
					name = id
				}
				targets = append(targets, attachmentDeleteTarget{id: id, filename: name, size: meta.Size})
			}

			if len(targets) > 0 && !yes {
				for _, t := range targets {
					fmt.Fprintf(errOut, "  %s  %s\n", t.id, t.label())
				}
				noun := "attachment"
				if len(targets) != 1 {
					noun = "attachments"
				}
				fmt.Fprintf(errOut, "Delete %d %s? [y/N] ", len(targets), noun)
				line, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
				if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
					fmt.Fprintln(errOut, "Cancelled.")
					targets = nil
				}
			}

			for _, t := range targets {
				if err := client.DeleteAttachment(ws, t.id); err != nil {
					fail(t.id, err)
					continue
				}
				results = append(results, result{ID: t.id, Filename: t.filename, Size: t.size, Deleted: true})
				if formatFlag != "json" {
					fmt.Printf("Deleted %s [%s]\n", t.label(), t.id)
				}
			}

			if formatFlag == "json" {
				if err := cli.PrintJSON(results); err != nil {
					return err
				}
			}
			return attachmentBatchError(failed, len(seen), lastErr, "delete")
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "delete without asking")
	return cmd
}

// errAttachmentRestoreUnsupported is returned before sending when the server
// does not advertise attachment_restore (TASK-4937). An older build has no
// such route, and its bare 404 would read as "attachment not found".
var errAttachmentRestoreUnsupported = errors.New("this server does not support restoring a deleted attachment " +
	"(it does not advertise attachment_restore); upgrade the server")

func attachmentRestoreCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "restore <attachment-id> [<attachment-id>...]",
		Short: "Restore deleted attachments",
		Long: `Undo "pad attachment delete" for one or more attachments, with their thumbnails.

A delete can be undone until the restore window closes: the server's orphan
GC grace period (30 days by default) less 15 minutes. Past it the restore is
refused as expired, even if the bytes have not been reclaimed yet. An
attachment that is not deleted is left as it is. Restoring counts toward the
workspace's storage limit again and is refused when it no longer fits.

Every id is attempted: one that fails (not found, expired, not permitted) is
reported on stderr and does not stop the rest, and the command exits non-zero
if any id failed. Whoever may delete an attachment may restore it.`,
		Example: `  pad attachment restore 3f2a9c1e-...
  pad attachment restore 3f2a9c1e-... 8b1d77aa-... --format json`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()
			errOut := cmd.ErrOrStderr()
			if !client.ServerSupportsAttachmentRestore() {
				return errAttachmentRestoreUnsupported
			}

			type result struct {
				ID       string `json:"id"`
				Filename string `json:"filename,omitempty"`
				Size     int64  `json:"size,omitempty"`
				Restored bool   `json:"restored"`
				Error    string `json:"error,omitempty"`
			}
			var results []result
			failed := 0
			var lastErr error
			seen := map[string]bool{}
			for _, id := range args {
				if seen[id] {
					continue
				}
				seen[id] = true
				att, err := client.RestoreAttachment(ws, id)
				if err != nil {
					failed++
					lastErr = err
					results = append(results, result{ID: id, Error: err.Error()})
					if formatFlag != "json" {
						fmt.Fprintf(errOut, "%s: %v\n", id, err)
					}
					continue
				}
				results = append(results, result{ID: att.ID, Filename: att.Filename, Size: att.SizeBytes, Restored: true})
				if formatFlag != "json" {
					fmt.Printf("Restored %s (%s) [%s]\n", att.Filename, humanSize(att.SizeBytes), att.ID)
				}
			}

			if formatFlag == "json" {
				if err := cli.PrintJSON(results); err != nil {
					return err
				}
			}
			return attachmentBatchError(failed, len(seen), lastErr, "restore")
		},
	}
}

func attachmentDownloadCmd() *cobra.Command {
	var variantFlag string

	cmd := &cobra.Command{
		Use:   "download <attachment-id> <out-path>",
		Short: "Download an attachment by ID",
		Long: `Download the bytes of an attachment by its UUID. Pass "-" as the out
path to stream to stdout (useful for piping into image viewers etc.).`,
		Example: `  pad attachment download <id> ./screenshot.png
  pad attachment download <id> --variant thumb-sm ./thumb.png
  pad attachment download <id> -  | open -f -a Preview`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			id := args[0]
			outPath := args[1]

			// Stdout case: we can't roll back partial output, so any
			// failure mid-stream is just visible as a short payload.
			if outPath == "-" {
				mime, n, err := client.DownloadAttachment(ws, id, variantFlag, os.Stdout)
				if err != nil {
					return err
				}
				fmt.Fprintf(os.Stderr, "wrote %d bytes (%s)\n", n, mime)
				return nil
			}

			// File case: write to a sibling temp file first and rename
			// on success. Shared helper keeps `download` and
			// `view -o <path>` on the same crash-safe code path.
			mime, n, err := downloadAttachmentToPath(client, ws, id, variantFlag, outPath)
			if err != nil {
				return err
			}
			fmt.Printf("Saved %d bytes (%s) to %s\n", n, mime, outPath)
			return nil
		},
	}

	cmd.Flags().StringVar(&variantFlag, "variant", "", "request a derived variant (thumb-sm | thumb-md)")
	return cmd
}

// downloadAttachmentToPath streams the attachment into a sibling temp
// file and atomically renames it onto outPath on success. Shared by
// `attachment download` and `attachment view -o <path>` so both get
// the same crash-safe behavior (a bad ID, auth failure, or partial
// download never truncates an existing destination).
func downloadAttachmentToPath(client *cli.Client, ws, id, variant, outPath string) (mime string, n int64, err error) {
	dir := filepath.Dir(outPath)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(outPath)+".*.tmp")
	if err != nil {
		return "", 0, fmt.Errorf("create download temp in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		tmp.Close()
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	mime, n, err = client.DownloadAttachment(ws, id, variant, tmp)
	if err != nil {
		return "", 0, err
	}
	if err := tmp.Sync(); err != nil {
		return "", 0, fmt.Errorf("sync temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", 0, fmt.Errorf("close temp: %w", err)
	}
	// os.Rename atomically replaces an existing destination on every
	// supported platform (POSIX rename(2); Windows MoveFileEx with
	// MOVEFILE_REPLACE_EXISTING since Go 1.5).
	if err := os.Rename(tmpPath, outPath); err != nil {
		return "", 0, fmt.Errorf("rename %s -> %s: %w", tmpPath, outPath, err)
	}
	committed = true
	return mime, n, nil
}

// parseAttachmentFilename pulls the filename parameter out of a
// Content-Disposition header. Returns "" when the header is absent
// or unparseable so the caller can fall back to a synthetic name.
// Always passes the result through filepath.Base to defuse a
// hostile "../etc/passwd"-style filename — defense in depth even
// though the server already sanitizes on upload.
func parseAttachmentFilename(disposition string) string {
	if disposition == "" {
		return ""
	}
	_, params, err := goMime.ParseMediaType(disposition)
	if err != nil {
		return ""
	}
	name := params["filename"]
	if name == "" {
		return ""
	}
	return filepath.Base(name)
}

// safeLocalFilename reduces a SERVER-SUPPLIED filename to something safe to
// join onto a local directory.
//
// The name in Content-Disposition originates with whoever uploaded the file.
// Treating it as a path component is how `..` turns into a write outside the
// temp directory this command just created: filepath.Ext("..") is ".", which
// is non-empty, so even an extension check waves it through, and
// filepath.Join(dir, "..") is dir's PARENT.
//
// The server has its own guard, and it is being tightened for this case. This
// one is independent on purpose: a client that builds a local path out of a
// remote string should not be relying on the remote end to have sanitised it,
// and this CLI talks to whatever instance it is pointed at.
//
// Returns "" when nothing usable survives, which the caller already handles by
// falling back to the attachment id.
func safeLocalFilename(name string) string {
	return safeLocalFilenameFor(hostOS, name)
}

// hostOS is the OS whose filesystem rules safeLocalFilename applies. A
// variable rather than a direct runtime.GOOS read so a test can drive the
// production wrapper under each OS; a wrapper hard-coding either answer is
// then caught on any build host.
var hostOS = runtime.GOOS

// safeLocalFilenameFor is safeLocalFilename for a named OS, so the Windows
// branch is testable on any build host.
//
// ON WINDOWS ONLY, the name also goes through attachments.WindowsPathComponent
// (BUG-3186): reserved characters would be refused, and a colon would write
// the bytes into an NTFS alternate data stream. On Linux and macOS the name is
// kept as given ("Meeting: notes.pdf" is legal there), because each saver
// applies its own filesystem's rules, as browsers do.
//
// KNOWN EDGE, ACCEPTED (BUG-3186): a Linux or macOS CLI writing
// onto an NTFS mount (WSL /mnt/c, a USB drive) keeps the colon. The CLI cannot
// see the target filesystem's rules from the OS name. This is not a bug to
// rediscover.
func safeLocalFilenameFor(goos, name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	switch name {
	case "", ".", "..", string(filepath.Separator):
		return ""
	}
	// Base() has already stripped directories; anything still carrying a
	// separator is a name the local filesystem would read as a path.
	if strings.ContainsAny(name, `/\`) {
		return ""
	}
	// A name that is only dots ("...", "....") is not a path component worth
	// keeping and confuses extension handling.
	if strings.Trim(name, ".") == "" {
		return ""
	}
	// A TRAILING dot survives every check above, and filepath.Ext("photo.")
	// is "." — non-empty — so the caller's MIME-extension fallback never
	// fires and the temp file dispatches on no extension; Windows cannot
	// store the name at all. Strip the dots instead of refusing: "photo." is
	// an ordinary name wearing one. Cannot empty the
	// name — the dots-only case returned above.
	name = strings.TrimRight(name, ".")
	if goos == "windows" {
		name = attachments.WindowsPathComponent(name)
	}
	return name
}

// extensionForMIME delegates to the server package's mapping instead of
// keeping a second table here.
//
// It used to keep its own, and the copy had drifted: it knew images and video
// but not gzip, tar, XML, YAML, TOML, HTML, JavaScript or several document
// types the server has always allowed. So `pad attachment view` produced an
// extensionless temp file for those, defeating its own contract of handing a
// path to something that opens files by extension.
//
// Two tables for one relationship is the defect; the delegation is the fix.
func extensionForMIME(mimeType string) string {
	return attachments.ExtensionForMIME(mimeType)
}

func attachmentViewCmd() *cobra.Command {
	var outFlag string
	var variantFlag string

	cmd := &cobra.Command{
		Use:   "view <attachment-id>",
		Short: "Fetch an attachment to a file and print its path",
		Long: `Fetch an attachment by UUID through the authenticated REST API
and save it to disk. Prints the absolute path of the saved file on
stdout — designed for agents to use as $(pad attachment view <id>).

With no -o flag, the file lands in a fresh OS temp directory. The
filename starts from the attachment's Content-Disposition header,
reduced to a safe local path component (whitespace trimmed, path
separators and dot-only or trailing-dot forms removed — stricter
than what the server stores, because this name is written to YOUR
filesystem); when the result has no extension, the canonical
extension for the attachment's MIME type is appended so viewers
that dispatch on extension still open it. An unusable name falls
back to the attachment id, reduced the same way.

With -o <path>, the file is written to that path using the same
atomic temp-then-rename strategy as 'pad attachment download'.

This is the recommended way for AI agents (Claude Code, Cursor, etc.)
to view attachments referenced in item content as
![alt](pad-attachment:<uuid>). It works for every Pad install
(local SQLite, Pad Cloud, remote/Postgres) and respects workspace
ACLs. Reading directly from ~/.pad/attachments/ does NOT — never
do that.`,
		Example: `  pad attachment view <id>                         # tmp file, print path
  pad attachment view <id> -o ./screenshot.png     # save to chosen path
  pad attachment view <id> --variant thumb-md      # serve a derived variant
  pad attachment view <id> --format json           # {path,mime,size}`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()
			id := args[0]

			outPath := outFlag
			if outPath == "" {
				// HEAD first so we can name the temp file using the
				// real filename + extension. Cheap (no body) and
				// gives us the size for the JSON output too.
				meta, err := client.HeadAttachment(ws, id, variantFlag)
				if err != nil {
					return err
				}
				name := safeLocalFilename(parseAttachmentFilename(meta.ContentDisposition))
				if name == "" {
					// The id is a CLI argument, but in the documented agent
					// flow it is harvested from item CONTENT (a
					// "pad-attachment:" ref another workspace member wrote),
					// so it gets the same reduction as the server-supplied
					// name before becoming a path component — a raw
					// traversal-shaped id joined onto the temp dir escapes
					// it.
					base := safeLocalFilename(id)
					if base == "" {
						base = "attachment"
					}
					name = base + extensionForMIME(meta.MIME)
				} else if filepath.Ext(name) == "" {
					// A stored name can be extensionless — most often the
					// server's generic "upload" fallback, used when the
					// uploaded filename could not be stored as text
					// (BUG-2803). The old check only covered an ABSENT name,
					// so any non-empty one was taken as authoritative and the
					// MIME fallback never ran.
					//
					// That matters because this command's contract is to hand
					// the path to whatever opens files — `open "$IMG"`,
					// `xdg-open`, an image viewer — and those dispatch on the
					// extension. An extensionless temp file silently stops
					// opening as an image.
					name += extensionForMIME(meta.MIME)
				}
				dir, err := os.MkdirTemp("", "pad-attachment-")
				if err != nil {
					return fmt.Errorf("create temp dir: %w", err)
				}
				outPath = filepath.Join(dir, name)
			}

			mime, n, err := downloadAttachmentToPath(client, ws, id, variantFlag, outPath)
			if err != nil {
				return err
			}

			abs, err := filepath.Abs(outPath)
			if err != nil {
				abs = outPath
			}

			if formatFlag == "json" {
				return cli.PrintJSON(map[string]any{
					"path": abs,
					"mime": mime,
					"size": n,
				})
			}
			// Default: just the path on stdout. Anything chatty goes
			// to stderr so $(pad attachment view <id>) substitutes
			// cleanly into a shell pipeline.
			fmt.Println(abs)
			fmt.Fprintf(os.Stderr, "wrote %d bytes (%s)\n", n, mime)
			return nil
		},
	}

	cmd.Flags().StringVarP(&outFlag, "output", "o", "", "save to this path instead of an OS temp file")
	cmd.Flags().StringVar(&variantFlag, "variant", "", "request a derived variant (thumb-sm | thumb-md)")
	return cmd
}

func attachmentShowCmd() *cobra.Command {
	var variantFlag string

	cmd := &cobra.Command{
		Use:   "show <attachment-id>",
		Short: "Show attachment metadata (size, MIME, filename) without downloading",
		Long: `Issue a HEAD request and print the attachment's MIME type,
size, filename, ETag, and Last-Modified — without transferring the
bytes. Useful to confirm an attachment exists, or to size a
download before committing to it.`,
		Example: `  pad attachment show <id>
  pad attachment show <id> --format json
  pad attachment show <id> --variant thumb-sm`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()
			id := args[0]

			meta, err := client.HeadAttachment(ws, id, variantFlag)
			if err != nil {
				return &attachmentRefusalError{err: cli.AttachmentNotFound(err, id, ws)}
			}

			if formatFlag == "json" {
				out := map[string]any{
					"id":   meta.ID,
					"mime": meta.MIME,
					"size": meta.Size,
				}
				if name := parseAttachmentFilename(meta.ContentDisposition); name != "" {
					out["filename"] = name
				}
				if meta.ETag != "" {
					out["etag"] = meta.ETag
				}
				if meta.LastModified != "" {
					out["last_modified"] = meta.LastModified
				}
				return cli.PrintJSON(out)
			}

			fmt.Printf("%-15s %s\n", "ID:", meta.ID)
			fmt.Printf("%-15s %s\n", "MIME:", meta.MIME)
			fmt.Printf("%-15s %s\n", "Size:", humanSize(meta.Size))
			if name := parseAttachmentFilename(meta.ContentDisposition); name != "" {
				fmt.Printf("%-15s %s\n", "Filename:", name)
			}
			if meta.ETag != "" {
				fmt.Printf("%-15s %s\n", "ETag:", meta.ETag)
			}
			if meta.LastModified != "" {
				fmt.Printf("%-15s %s\n", "Last-Modified:", meta.LastModified)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&variantFlag, "variant", "", "request a derived variant (thumb-sm | thumb-md)")
	return cmd
}

var errAttachmentDeletedListUnsupported = errors.New("this server does not support listing deleted attachments " +
	"(it does not advertise attachment_deleted_list); upgrade the server")

func attachmentListCmd() *cobra.Command {
	var (
		itemFlag       string
		categoryFlag   string
		collectionFlag string
		attachedFlag   bool
		unattachedFlag bool
		deletedFlag    bool
		sortFlag       string
		limitFlag      int
		offsetFlag     int
	)

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List attachments in the workspace",
		Long: `List attachments in the current workspace, with optional
filters. Returns the same fields the web UI uses (id, mime, size,
filename, parent item, collection, created_at).
With --deleted, list attachments inside the restore window with their
restore deadline and permission to restore.

The --item flag accepts an item ref (TASK-5) or slug; the CLI
resolves it to a UUID before calling the API.`,
		Example: `  pad attachment list                              # all originals
  pad attachment list --deleted                   # recently deleted, restorable
  pad attachment list --item TASK-5                # one item's attachments
  pad attachment list --category image --limit 20  # images only
  pad attachment list --unattached                 # orphan uploads
  pad attachment list --format json                # parseable output`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if attachedFlag && unattachedFlag {
				return fmt.Errorf("--attached and --unattached are mutually exclusive")
			}
			if itemFlag != "" && unattachedFlag {
				return fmt.Errorf("--item and --unattached are mutually exclusive")
			}

			client, _ := getClient()
			ws := getWorkspace()
			if deletedFlag && !client.ServerSupportsAttachmentDeletedList() {
				return errAttachmentDeletedListUnsupported
			}

			params := cli.AttachmentListParams{
				Category:     categoryFlag,
				CollectionID: collectionFlag,
				Sort:         sortFlag,
				Limit:        limitFlag,
				Offset:       offsetFlag,
			}
			if itemFlag != "" {
				it, err := client.GetItem(ws, itemFlag)
				if err != nil {
					return fmt.Errorf("resolve item %q: %w", itemFlag, err)
				}
				params.ItemID = it.ID
			}
			if attachedFlag {
				params.Item = "attached"
			}
			if unattachedFlag {
				params.Item = "unattached"
			}

			list := client.ListAttachments
			if deletedFlag {
				list = client.ListDeletedAttachments
			}
			resp, err := list(ws, params)
			if err != nil {
				return err
			}

			if formatFlag == "json" {
				return cli.PrintJSON(resp)
			}

			if len(resp.Attachments) == 0 {
				if deletedFlag {
					fmt.Println("No deleted attachments.")
				} else {
					fmt.Println("No attachments.")
				}
				return nil
			}

			markdown := formatFlag == "markdown"
			var mdRows [][]string
			canRestoreAny := false
			headers := []string{"ID", "MIME", "Size", "Filename", "Item", "Created"}
			if deletedFlag {
				headers = []string{"ID", "SIZE", "FILENAME", "ITEM", "DELETED", "RESTORE UNTIL", "RESTORABLE"}
			}

			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			if !markdown {
				if deletedFlag {
					fmt.Fprintln(tw, strings.Join(headers, "\t"))
				} else {
					fmt.Fprintln(tw, "ID\tMIME\tSIZE\tFILENAME\tITEM\tCREATED")
				}
			}
			for _, raw := range resp.Attachments {
				var row struct {
					ID                   string  `json:"id"`
					MimeType             string  `json:"mime_type"`
					SizeBytes            int64   `json:"size_bytes"`
					Filename             string  `json:"filename"`
					ItemTitle            *string `json:"item_title"`
					CollectionSlug       *string `json:"collection_slug"`
					ItemDeleted          bool    `json:"item_deleted"`
					CreatedAt            string  `json:"created_at"`
					DeletedAt            string  `json:"deleted_at"`
					RestoreUntil         string  `json:"restore_until"`
					CanRestore           bool    `json:"can_restore"`
					RestoreBlockedReason string  `json:"restore_blocked_reason"`
				}
				if err := json.Unmarshal(raw, &row); err != nil {
					continue
				}
				item := "—"
				if row.ItemTitle != nil && *row.ItemTitle != "" {
					item = *row.ItemTitle
					if row.ItemDeleted {
						item += " (deleted)"
					}
				}
				short := row.ID
				if len(short) > 8 {
					short = short[:8]
				}
				if deletedFlag {
					deleted, until := row.DeletedAt, row.RestoreUntil
					if t, err := time.Parse(time.RFC3339, deleted); err == nil {
						deleted = cli.FormatInstant(t, "2006-01-02 15:04")
					}
					if t, err := time.Parse(time.RFC3339, until); err == nil {
						until = cli.FormatInstant(t, "2006-01-02 15:04")
					}
					restorable := "no"
					if row.CanRestore {
						restorable = "yes"
						canRestoreAny = true
					} else if row.RestoreBlockedReason != "" {
						restorable += " (" + row.RestoreBlockedReason + ")"
					}
					cells := []string{row.ID, humanSize(row.SizeBytes), row.Filename, item, deleted, until, restorable}
					if markdown {
						mdRows = append(mdRows, cells)
					} else {
						fmt.Fprintln(tw, strings.Join(cells, "\t"))
					}
					continue
				}
				created := row.CreatedAt
				if t, err := time.Parse(time.RFC3339, row.CreatedAt); err == nil {
					created = cli.FormatInstant(t, "2006-01-02 15:04")
				}
				if markdown {
					mdRows = append(mdRows, []string{
						short, row.MimeType, humanSize(row.SizeBytes), row.Filename, item, created,
					})
					continue
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
					short, row.MimeType, humanSize(row.SizeBytes), row.Filename, item, created)
			}

			if markdown {
				cli.RenderMarkdownTable(os.Stdout,
					headers, mdRows)
				// Pagination footer as prose, so it can't be mistaken for a row.
				fmt.Printf("\n_%d of %d (limit %d, offset %d)_\n",
					len(resp.Attachments), resp.Total, resp.Limit, resp.Offset)
				return nil
			}

			tw.Flush()
			fmt.Printf("\n%d of %d (limit %d, offset %d)\n", len(resp.Attachments), resp.Total, resp.Limit, resp.Offset)
			if deletedFlag && canRestoreAny {
				fmt.Println("Restore with: pad attachment restore <id>")
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&itemFlag, "item", "", "filter to attachments on a specific item (ref or slug)")
	cmd.Flags().StringVar(&categoryFlag, "category", "", "filter by MIME category: image|video|audio|document|text|archive|other")
	cmd.Flags().StringVar(&collectionFlag, "collection", "", "filter by collection UUID")
	cmd.Flags().BoolVar(&attachedFlag, "attached", false, "only attachments associated with an item")
	cmd.Flags().BoolVar(&unattachedFlag, "unattached", false, "only orphan attachments (no parent item)")
	cmd.Flags().BoolVar(&deletedFlag, "deleted", false, "list deleted attachments that can still be restored")
	cmd.Flags().StringVar(&sortFlag, "sort", "", "sort: size|size_desc|filename|filename_desc|created_at|created_at_desc (default created_at_desc); deleted_at|deleted_at_desc (deleted only; default with --deleted: deleted_at_desc)")
	cmd.Flags().IntVar(&limitFlag, "limit", 0, "page size (1-200, default 50)")
	cmd.Flags().IntVar(&offsetFlag, "offset", 0, "page offset")
	return cmd
}

// humanSize formats a byte count in a compact human-readable form
// (1.2 MB, 340 KB). Used by attachment list / show; not exported because
// the formatting is opinionated for those tables specifically.
func humanSize(n int64) string {
	const (
		KB = 1024
		MB = KB * 1024
		GB = MB * 1024
	)
	switch {
	case n >= GB:
		return fmt.Sprintf("%.1f GB", float64(n)/float64(GB))
	case n >= MB:
		return fmt.Sprintf("%.1f MB", float64(n)/float64(MB))
	case n >= KB:
		return fmt.Sprintf("%.1f KB", float64(n)/float64(KB))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
