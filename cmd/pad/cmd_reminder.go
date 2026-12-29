package main

import (
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/fatih/color"
	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/models"
)

// `pad remind` (alias `pad item remind`) and friends — the CLI half of IDEA-2641 / GitHub #1010.
//
// The verbs mirror the lifecycle rather than inventing a vocabulary: arm
// (`remind`), see (`reminders`), move (`remind --rearm`), acknowledge (`ack`),
// disarm (`unremind`).

// remindCmd is `pad remind`; itemRemindCmd is the same command under `pad item`,
// kept because `pad item remind` is what the MCP stdio door dispatches. Cobra
// cannot parent one command object twice, so each form is built fresh, with its
// own flag state.
func remindCmd() *cobra.Command     { return newRemindCmd(false) }
func itemRemindCmd() *cobra.Command { return newRemindCmd(true) }

const remindAliasNote = "This is an alias of 'pad remind'; the two are the same command.\n\n"

func newRemindCmd(alias bool) *cobra.Command {
	var (
		remindAtFlag  string
		remindRearmID string
		remindSched   scheduleFlags
	)
	cmd := &cobra.Command{
		Use:   "remind [ref]",
		Short: "Create a commitment on an item",
		Example: `  pad remind TASK-5 --remind-at 2026-11-02T09:00:00Z
  pad remind TASK-5 --start 2026-11-09T09:00 --every weekdays
  pad remind TASK-5 --start 2026-11-14T17:00 --deadline hard`,
		Long: `Create a run-once commitment at a specific instant.

The instant is RFC3339 — 2026-08-01T09:00:00Z, or 2026-08-01T09:00:00-04:00,
which is stored as the same moment in UTC — or a bare date. A bare date
(2026-08-01) lands at the start of YOUR day (pad auth day-start; 09:00 when
unset) in your account time zone, and the instant chosen is printed. It needs
an account time zone (pad auth timezone), and an agent-audience commitment
still refuses it.

When the reminder fires it appears in 'pad project next' and 'pad project
ready' until you acknowledge it with 'pad item ack', and it emits an
item.reminder_due webhook event. The poll surface is not optional: an instance
with no webhook configured delivers reminders that way and only that way.

Commitments pause while their item is closed and resume when reopened.
--remind-at reuses an ended simple run-once commitment with no alarm.
Other existing commitments refuse creation; use move or edit to change them.
--remind-at and --rearm preserve past instants and fire on the next eligible tick.
Native --start creation still refuses an already-passed run-once target.

Use --start for wall time, with optional recurrence, deadline or occupied time.
--start is required with these flags and has no Z or offset:

  --start     2026-11-09T09:00, or 2026-11-09 for an all-day date
  --every     daily, weekdays, weekly, biweekly, monthly, monthly-last,
              quarterly, yearly, or an RRULE such as FREQ=WEEKLY;BYDAY=MO
  --deadline  hard | soft (default is a plain check)
  --window    a span from --start: a duration (90m, 2h, 3d) or an end wall
  --anchor    calendar (default) | completion (the next one falls an interval
              after you mark it done; plain interval rules only)
  --audience  human | agent | both (default both)
  --tz        IANA zone the wall is read in; default is your account zone
  --floating  read the wall in the zone of whoever it fires for
  --day-start with a bare --start date: place it at the start of your day
              (fixed when written; not for an agent audience or with --window)

Schedule flags cannot be combined with --remind-at or --rearm. Rules only the
server can judge (a firing floor on HOURLY and MINUTELY, anchor completion with
a BYxxx part) are refused by it, and its message is shown unchanged.

Subcommands: forecast, show, done, skip, snooze, move, renegotiate, link, gate, agenda, edit, rm (see each --help).`,
		// `[ref]` rather than `<ref>` in Use, because cmdhelp derives the
		// machine-readable arg spec from this string and `<ref>` would declare
		// a REQUIRED positional that --rearm does not take.
		// The requirement is conditional, which cmdhelp has no way to express,
		// so the honest declaration is "optional" plus the explicit check
		// below that names the two ways to call it.
		//
		// MaximumNArgs, not ExactArgs: --rearm addresses a REMINDER by id and
		// needs no item ref, so requiring one made the flag unusable. The two modes
		// are checked below rather than merged,
		// because a ref supplied alongside --rearm is ambiguous — it names an
		// item the reminder may not even belong to — and silently ignoring it
		// is how a user learns nothing about the reminder they just moved.
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			if scheduleModeRequested(cmd) {
				f := remindSched
				f.RemindAt, f.Rearm = remindAtFlag, remindRearmID
				return runScheduleCreate(cmd, args, f)
			}

			if remindAtFlag == "" {
				return fmt.Errorf("--remind-at is required (an RFC3339 instant, e.g. 2026-08-01T09:00:00Z)")
			}

			if remindRearmID != "" {
				if len(args) > 0 {
					return fmt.Errorf("--rearm addresses a reminder by id, so it takes no item ref (got %q)", args[0])
				}
				r, err := client.RearmReminder(ws, remindRearmID, remindAtFlag)
				if err != nil {
					return err
				}
				if formatFlag == "json" {
					return cli.PrintJSON(r)
				}
				fmt.Printf("Re-armed commitment alarm %s for %s\n", r.ID, remindAtShown(r))
				return nil
			}

			if len(args) == 0 {
				return fmt.Errorf("an item ref is required (e.g. pad item remind TASK-5 --remind-at 2026-08-01T09:00:00Z), or use --rearm <id> to move an existing reminder")
			}
			item, err := client.GetItem(ws, args[0])
			if err != nil {
				return err
			}
			r, err := client.CreateItemReminder(ws, item.ID, remindAtFlag)
			if err != nil {
				return nameItemInError(err, item)
			}
			if formatFlag == "json" {
				return cli.PrintJSON(r)
			}
			fmt.Printf("Run-once commitment created on %s for %s (id %s)\n", item.Ref, remindAtShown(r), r.ID)
			return nil
		},
	}
	if alias {
		cmd.Long = remindAliasNote + cmd.Long
	}
	cmd.Flags().StringVar(&remindAtFlag, "remind-at", "", "when to fire (RFC3339 instant, e.g. 2026-08-01T09:00:00Z, or a bare date for the start of your day)")
	cmd.Flags().StringVar(&remindRearmID, "rearm", "", "move an existing reminder by id instead of arming a new one")
	bindScheduleFlags(cmd, &remindSched)
	addRemindSubcommands(cmd)
	return cmd
}

// remindAtShown is the instant a create or re-arm answered. One the server
// placed from a bare date is shown in the caller's account zone and marked,
// so the day start used (09:00 when unset) is visible rather than silent.
func remindAtShown(r *models.Reminder) string {
	if r.ResolvedFrom != "day_start" {
		return r.RemindAt
	}
	return placedShown(r.RemindAt)
}

// placedShown shows an instant the server placed from a bare date in the
// caller's account zone, marked " (start of your day)" (TASK-4699, TASK-4723).
func placedShown(raw string) string {
	at := raw
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		if zone := linkAccountZone(); zone != "" {
			if loc, err := time.LoadLocation(zone); err == nil {
				at = t.In(loc).Format(time.RFC3339)
			}
		}
	}
	return at + " (start of your day)"
}

func remindersCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "reminders <ref>",
		Short:   "Show an item's reminders",
		Example: `  pad item reminders TASK-5`,
		Long: `List every reminder on an item — armed, paused, fired, and acknowledged.

Fired reminders are kept rather than deleted: the row is the record that a
reminder existed and went out. An unfired reminder on a closed item shows as
paused (item closed) and will not fire until the item is reopened.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			item, err := client.GetItem(ws, args[0])
			if err != nil {
				return err
			}
			reminders, err := client.ListItemReminders(ws, item.ID)
			if err != nil {
				return err
			}
			if formatFlag == "json" {
				// An empty list is [], never null.
				if reminders == nil {
					reminders = []models.Reminder{}
				}
				return cli.PrintJSON(reminders)
			}
			if len(reminders) == 0 {
				fmt.Printf("No reminders on %s.\n", item.Ref)
				return nil
			}

			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintf(w, "ID\tWHEN\tSTATE\n")
			for _, r := range reminders {
				state := "armed"
				switch {
				case r.FiredAt != nil && r.AckedAt != nil:
					state = "acknowledged"
				case r.FiredAt != nil:
					state = "FIRED — needs ack"
				case r.Paused:
					state = "paused (item closed)"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\n", r.ID, r.RemindAt, state)
			}
			return w.Flush()
		},
	}
}

func ackCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "ack <reminder-id-or-ref>",
		Short: "Acknowledge a fired reminder by id or item ref",
		Example: `  pad item ack 67ec8261-505f-4ddc-8d40-fbb1393bb649
  pad item ack TASK-9`,
		Long: `Acknowledge a reminder that has fired, removing it from 'pad project next'.

Pass a reminder UUID or an item ref. An item ref selects its fired,
unacknowledged run-once commitment alarm. A repeated by-id ack is idempotent.
Acknowledgment silences reminder and ordinary next/ready suggestions while
keeping the commitment outstanding on the agenda; it never completes the item.
Closed items pause firing until reopened. Richer commitments use 'pad remind ack'.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			var r *models.Reminder
			var err error
			if _, parseErr := uuid.Parse(args[0]); parseErr == nil {
				r, err = client.AckReminder(ws, args[0])
			} else {
				r, err = client.AckItemReminder(ws, args[0])
			}
			if err != nil {
				return err
			}
			if formatFlag == "json" {
				return cli.PrintJSON(r)
			}
			color.New(color.Faint).Printf("Acknowledged reminder %s\n", r.ID)
			return nil
		},
	}
}

func unremindCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "unremind <reminder-id>",
		Short:   "Disarm a reminder",
		Example: `  pad item unremind <reminder-id>`,
		Long: `Delete a simple run-once commitment and its alarm by reminder ID.
Richer commitments require 'pad remind rm'. The item and comments remain.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			if err := client.DeleteReminder(ws, args[0]); err != nil {
				return err
			}
			if formatFlag == "json" {
				return cli.PrintJSON(map[string]any{"id": args[0], "deleted": true})
			}
			fmt.Printf("Removed reminder %s\n", args[0])
			return nil
		},
	}
}
