package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/fatih/color"
	"github.com/spf13/cobra"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/config"
)

// `pad auth 2fa setup|disable` (TASK-403). The server routes have existed
// since PR #77; these are the CLI doors onto them. The TOTP secret is shown
// once, in setup's own instructions, and nowhere else: it never reaches an
// error message, a log line or the credentials file.

// maxTOTPVerifyAttempts bounds setup's retry on a code that did not match
// (a typo, or a code that rolled over while it was typed).
const maxTOTPVerifyAttempts = 3

func twoFactorCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "2fa",
		Short: "Manage two-factor authentication for your account",
		RunE:  unknownSubcommandRun,
	}
	cmd.AddCommand(twoFactorSetupCmd(), twoFactorDisableCmd())
	return cmd
}

func twoFactorSetupCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "setup",
		Short:   "Turn on two-factor authentication (authenticator app)",
		Example: `  pad auth 2fa setup`,
		Long: `Turn on two-factor authentication.

Pad shows an otpauth:// URI and its secret for your authenticator app, asks
for a code from the app, and then prints your recovery codes. The recovery
codes are shown once: store them somewhere safe.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if formatFlag == "json" {
				return fmt.Errorf("pad auth 2fa setup asks for a code from your authenticator app and has no --format json output; run it without --format json")
			}
			client, _ := getClient()
			return runTwoFactorSetup(client, bufio.NewReader(os.Stdin), cmd.OutOrStdout())
		},
	}
}

func twoFactorDisableCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "disable",
		Short:   "Turn off two-factor authentication",
		Example: `  pad auth 2fa disable`,
		Long: `Turn off two-factor authentication.

An account with a password confirms with the password and a code from the
authenticator app or a recovery code. If you have neither code, type 'lost':
Pad emails you a code, or, on a server that sends no email, asks whether to
go on with the password alone. An account without a password (signed up with
GitHub, Google or Apple) confirms with a code from the authenticator app or a
recovery code. Turning 2FA off signs out your other sessions; this one is
kept.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if formatFlag == "json" {
				return fmt.Errorf("pad auth 2fa disable asks for your password and a code and has no --format json output; run it without --format json")
			}
			client, cfg := getClient()
			return runTwoFactorDisable(client, bufio.NewReader(os.Stdin), cmd.OutOrStdout(), func(token string) error {
				return replaceSessionToken(cfg, token)
			})
		},
	}
}

// interactiveSessionHint rewrites the server's refusal for an API token into
// what to do about it.
func interactiveSessionHint(err error) error {
	var apiErr *cli.APIError
	if errors.As(err, &apiErr) && apiErr.Code == "forbidden" && strings.Contains(apiErr.Message, "API token") {
		return fmt.Errorf("2FA can only be changed from a signed-in session, not an API token: run '%s' (and unset PAD_TOKEN if it is set)", cli.LoginCommand())
	}
	return err
}

func runTwoFactorSetup(client *cli.Client, in *bufio.Reader, out io.Writer) error {
	sec, err := client.GetAccountSecurity()
	if err != nil {
		return err
	}
	if sec.TOTPEnabled {
		return fmt.Errorf("2FA is already on; to set it up again, run 'pad auth 2fa disable' first")
	}

	// Verify identity only when the server asks: a server from before the
	// enrolment gate has no step-up endpoint and enrols without one.
	setup, err := client.TOTPSetup()
	var stepUpErr *cli.APIError
	if errors.As(err, &stepUpErr) && stepUpErr.Code == "step_up_required" {
		if err := totpEnrolStepUp(client, in, out); err != nil {
			return err
		}
		setup, err = client.TOTPSetup()
	}
	if err != nil {
		return totpEnrolError(err)
	}

	fmt.Fprintln(out, "Add Pad to your authenticator app. Open this URI on a device that has the app,")
	fmt.Fprintln(out, "or paste it into the app:")
	fmt.Fprintf(out, "\n  %s\n\n", setup.URL)
	fmt.Fprintln(out, "Or enter the secret by hand:")
	fmt.Fprintf(out, "\n  %s\n\n", setup.Secret)

	renewed := false
	var verified *cli.TOTPVerifyResponse
	for attempt := 1; ; attempt++ {
		fmt.Fprint(out, "Code from the app: ")
		line, _ := in.ReadString('\n')
		code := strings.TrimSpace(line)
		if code == "" {
			return fmt.Errorf("no code entered; 2FA is still off (run 'pad auth 2fa setup' again)")
		}
		verified, err = client.TOTPVerify(setup.Secret, code)
		var stepUpErr *cli.APIError
		if !renewed && errors.As(err, &stepUpErr) && stepUpErr.Code == "step_up_required" {
			renewed = true
			if err := totpEnrolStepUp(client, in, out); err != nil {
				return err
			}
			verified, err = client.TOTPVerify(setup.Secret, code)
		}
		if err == nil {
			break
		}
		var apiErr *cli.APIError
		if errors.As(err, &apiErr) && apiErr.Code == "invalid_code" && attempt < maxTOTPVerifyAttempts {
			fmt.Fprintln(out, "That code didn't match. Enter the code the app shows now.")
			continue
		}
		if errors.As(err, &apiErr) && apiErr.Code == "invalid_code" {
			return fmt.Errorf("the code didn't match %d times; 2FA is still off. Check the device's clock, then run 'pad auth 2fa setup' again", maxTOTPVerifyAttempts)
		}
		return totpEnrolError(err)
	}

	green := color.New(color.FgGreen).SprintFunc()
	fmt.Fprintf(out, "\n%s 2FA is on.\n\n", green("✓"))
	fmt.Fprintln(out, "Recovery codes. Each one signs you in once if you lose the authenticator.")
	fmt.Fprintln(out, "They are shown only now: store them somewhere safe.")
	fmt.Fprintln(out)
	for _, c := range verified.RecoveryCodes {
		fmt.Fprintf(out, "  %s\n", c)
	}
	fmt.Fprintln(out)
	return nil
}

func totpEnrolError(err error) error {
	var apiErr *cli.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case "reauth_required":
			// A browser-approved CLI session keeps the browser session's
			// sign-in time, so a fresh 'pad auth login' alone never satisfies
			// this: the browser has to sign in afresh first.
			return fmt.Errorf("no verification method is available for this account: sign out of Pad in the browser and sign in again, then run '%s' and '%s' and '%s' within 10 minutes",
				cli.AuthCommand("logout"), cli.LoginCommand(), cli.AuthCommand("2fa setup"))
		case "session_required":
			return fmt.Errorf("2FA can only be changed from a signed-in session, not an API token: run '%s' (and unset PAD_TOKEN if it is set)", cli.LoginCommand())
		}
	}
	return interactiveSessionHint(err)
}

// totpEnrolStepUp runs only after the server answered step_up_required, so it
// always asks: the server's refusal outranks an active_until read against this
// machine's clock. An account with no factor proceeds (the server's
// recent-sign-in exception decides), and setup sends an emailed code without
// checking for a terminal, as it always has.
func totpEnrolStepUp(client *cli.Client, in *bufio.Reader, out io.Writer) error {
	err := runStepUp(client, in, out, true, "2FA is still off")
	if errors.Is(err, errStepUpUnavailable) {
		return nil
	}
	if err != nil {
		return totpEnrolError(err)
	}
	return nil
}

// runTwoFactorDisable asks for the proof the account takes: its password and a
// code, or, for an account with no password (#1879), a code alone. A code is a
// current one from the app or a recovery code. saveToken stores the replacement
// session the server issues.
func runTwoFactorDisable(client *cli.Client, in *bufio.Reader, out io.Writer, saveToken func(string) error) error {
	sec, err := client.GetAccountSecurity()
	if err != nil {
		return err
	}
	if !sec.TOTPEnabled {
		return fmt.Errorf("2FA is not on for this account")
	}

	var proof cli.TOTPDisableProof
	if sec.PasswordSet == nil || *sec.PasswordSet {
		fmt.Fprint(out, "Password: ")
		proof.Password, err = readPasswordFrom(in)
		if err != nil {
			return fmt.Errorf("read password: %w", err)
		}
		fmt.Fprintln(out)
		if proof.Password == "" {
			return fmt.Errorf("no password entered; 2FA is still on")
		}
		fmt.Fprint(out, "Code from your authenticator app, or a recovery code (type 'lost' if you have neither): ")
		entered := readStepUpLine(in)
		if strings.EqualFold(entered, "lost") {
			err = proveLostCodes(client, in, out, &proof)
		} else {
			err = proveWithCode(entered, &proof)
		}
		if err != nil {
			return err
		}
	} else {
		fmt.Fprintln(out, "This account has no password. Confirm with a code from your authenticator app,")
		fmt.Fprintln(out, "or one of your recovery codes.")
		fmt.Fprint(out, "Code or recovery code: ")
		if err := proveWithCode(readStepUpLine(in), &proof); err != nil {
			return err
		}
	}

	resp, err := client.TOTPDisable(proof)
	if err != nil {
		var apiErr *cli.APIError
		if errors.As(err, &apiErr) {
			switch apiErr.Code {
			case "invalid_password":
				return fmt.Errorf("incorrect password; 2FA is still on")
			case "invalid_code":
				return fmt.Errorf("that code didn't work; 2FA is still on")
			}
		}
		return interactiveSessionHint(err)
	}

	green := color.New(color.FgGreen).SprintFunc()
	fmt.Fprintf(out, "%s 2FA is off. Your other sessions were signed out.\n", green("✓"))
	// The old session is already revoked, so a reply without a replacement,
	// or a failed save of one, leaves this CLI signed out. That is a failure
	// for any script that runs next, not a hint it can read past on exit 0
	// (BUG-3882).
	if resp.Token == "" {
		fmt.Fprintf(out, "Run '%s' to sign this CLI in again.\n", cli.LoginCommand())
		return fmt.Errorf("2FA is off, but this CLI is now signed out: the server sent no new session; run '%s'", cli.LoginCommand())
	}
	if err := saveToken(resp.Token); err != nil {
		fmt.Fprintf(out, "This CLI's session was replaced, and saving the new one failed (%v).\nRun '%s' to sign in again.\n", err, cli.LoginCommand())
		return fmt.Errorf("2FA is off, but this CLI is now signed out: saving its new session failed (%w); run '%s'", err, cli.LoginCommand())
	}
	return nil
}

// proveWithCode sorts what was typed the way login does: six digits is a code
// from the app, anything else a recovery code.
func proveWithCode(entered string, proof *cli.TOTPDisableProof) error {
	switch {
	case entered == "":
		return fmt.Errorf("no code entered; 2FA is still on")
	case len(entered) == 6 && isAllDigits(entered):
		proof.Code = entered
	default:
		proof.RecoveryCode = entered
	}
	return nil
}

// proveLostCodes stands in for a code the user no longer has: a code by email,
// or, when the server sends none, the user's word that the codes are lost.
func proveLostCodes(client *cli.Client, in *bufio.Reader, out io.Writer, proof *cli.TOTPDisableProof) error {
	err := client.TOTPDisableSendEmail()
	if err == nil {
		fmt.Fprintln(out, "We emailed you a code. It works for 10 minutes.")
		fmt.Fprint(out, "Email code: ")
		if proof.EmailCode = readStepUpLine(in); proof.EmailCode == "" {
			return fmt.Errorf("no code entered; 2FA is still on")
		}
		return nil
	}
	// 404: a server from before this route, which takes the password alone.
	var apiErr *cli.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "email_not_configured" && apiErr.Status != http.StatusNotFound {
		return totpEnrolError(err)
	}
	if apiErr.Code == "email_not_configured" {
		fmt.Fprintln(out, "This server sends no email.")
	}
	fmt.Fprint(out, "Turn 2FA off with your password alone? [y/N] ")
	switch strings.ToLower(readStepUpLine(in)) {
	case "y", "yes":
		proof.LostCodes = true
		return nil
	}
	return fmt.Errorf("2FA is still on")
}

// replaceSessionToken swaps the active profile's saved session for the one the
// server issued when it rotated sessions. A PAD_TOKEN session lives in the
// environment, which the CLI cannot rewrite, so that case is reported instead.
func replaceSessionToken(cfg *config.Config, token string) error {
	if cli.EnvTokenFor(cfg.BaseURL()) != "" {
		return fmt.Errorf("this session came from PAD_TOKEN, which the CLI cannot update")
	}
	// Under the credentials lock, so a concurrent login to another server
	// keeps its entry (BUG-3649).
	return cli.UpdateStore(func(store *cli.CredentialStore) error {
		creds := store.Get(cfg.BaseURL())
		if creds == nil {
			return fmt.Errorf("no saved credentials for %s", cfg.BaseURL())
		}
		creds.Token = token
		store.Set(cfg.BaseURL(), creds)
		return nil
	})
}
