package email

import (
	"context"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// SendInvitation sends a workspace invitation email.
// If unsubscribeURL is non-empty, an unsubscribe link is included in the footer.
func (s *Sender) SendInvitation(ctx context.Context, to, inviterName, workspaceName, joinURL, unsubscribeURL string) error {
	subject := fmt.Sprintf("%s invited you to %s on Pad", inviterName, workspaceName)
	cloudMode := s.CloudMode()

	unsubHTML := ""
	unsubPlain := ""
	if unsubscribeURL != "" {
		unsubHTML = fmt.Sprintf(` <a href="%s" style="color: #999; text-decoration: underline;">Unsubscribe</a> from future emails.`, unsubscribeURL)
		unsubPlain = fmt.Sprintf("\nUnsubscribe from future emails: %s", unsubscribeURL)
	}

	body := fmt.Sprintf(`  <p style="font-size: 16px; line-height: 1.5;">
    <strong>%s</strong> has invited you to join <strong>%s</strong> on Pad.
  </p>
  <p style="margin: 32px 0;">
    <a href="%s" style="display: inline-block; padding: 12px 28px; background: #2563eb; color: #fff; text-decoration: none; border-radius: 6px; font-size: 15px; font-weight: 500;">
      Accept Invitation
    </a>
  </p>
  <p style="font-size: 13px; color: #666; line-height: 1.5;">
    Or copy this link: <a href="%s" style="color: #2563eb;">%s</a>
  </p>
`,
		html.EscapeString(inviterName),
		html.EscapeString(workspaceName),
		joinURL,
		joinURL,
		joinURL,
	)

	footerNoteHTML := fmt.Sprintf(`You received this email because someone invited you to a Pad workspace.
    If you didn't expect this, you can safely ignore it.%s`, unsubHTML)

	htmlBody := buildHTMLShell(body, footerNoteHTML, cloudMode)

	plainBody := buildPlainShell(
		fmt.Sprintf(`%s has invited you to join %s on Pad.

Accept the invitation: %s`, inviterName, workspaceName, joinURL),
		fmt.Sprintf(`You received this email because someone invited you to a Pad workspace.
If you didn't expect this, you can safely ignore it.%s`, unsubPlain),
		cloudMode,
	)

	// Use inviter's name as the sender display name: "Dave via Pad"
	fromName := fmt.Sprintf("%s via Pad", inviterName)
	return s.SendAs(ctx, fromName, to, "", subject, htmlBody, plainBody)
}

// SendWelcome sends a welcome email after registration.
// If unsubscribeURL is non-empty, an unsubscribe link is included in the footer.
func (s *Sender) SendWelcome(ctx context.Context, to, name, unsubscribeURL string) error {
	subject := "Welcome to Pad"
	cloudMode := s.CloudMode()

	unsubHTML := ""
	unsubPlain := ""
	if unsubscribeURL != "" {
		unsubHTML = fmt.Sprintf(` <a href="%s" style="color: #999; text-decoration: underline;">Unsubscribe</a> from future emails.`, unsubscribeURL)
		unsubPlain = fmt.Sprintf("\nUnsubscribe from future emails: %s", unsubscribeURL)
	}

	body := fmt.Sprintf(`  <p style="font-size: 16px; line-height: 1.5;">
    Hi %s, welcome to Pad!
  </p>
  <p style="font-size: 15px; line-height: 1.5; color: #444;">
    Your account has been created. You can now create workspaces, manage projects, and collaborate with your team.
  </p>
  <p style="margin: 32px 0;">
    <a href="%s" style="display: inline-block; padding: 12px 28px; background: #2563eb; color: #fff; text-decoration: none; border-radius: 6px; font-size: 15px; font-weight: 500;">
      Open Pad
    </a>
  </p>
`,
		html.EscapeString(name),
		s.baseURL,
	)

	footerNoteHTML := fmt.Sprintf("You received this because an account was created with this email address.%s", unsubHTML)

	htmlBody := buildHTMLShell(body, footerNoteHTML, cloudMode)

	plainBody := buildPlainShell(
		fmt.Sprintf(`Hi %s, welcome to Pad!

Your account has been created. You can now create workspaces, manage projects, and collaborate with your team.

Open Pad: %s`, name, s.baseURL),
		fmt.Sprintf("You received this because an account was created with this email address.%s", unsubPlain),
		cloudMode,
	)

	return s.Send(ctx, to, name, subject, htmlBody, plainBody)
}

// SendPasswordReset sends a password reset email with a token link.
// This is a placeholder — the password reset flow (IDEA-81) will call this
// once the reset token endpoint exists.
func (s *Sender) SendPasswordReset(ctx context.Context, to, name, resetURL string) error {
	subject := "Reset your Pad password"
	cloudMode := s.CloudMode()

	body := fmt.Sprintf(`  <p style="font-size: 16px; line-height: 1.5;">
    Hi %s, we received a request to reset your password.
  </p>
  <p style="margin: 32px 0;">
    <a href="%s" style="display: inline-block; padding: 12px 28px; background: #2563eb; color: #fff; text-decoration: none; border-radius: 6px; font-size: 15px; font-weight: 500;">
      Reset Password
    </a>
  </p>
  <p style="font-size: 13px; color: #666; line-height: 1.5;">
    This link expires in 1 hour. If you didn't request a password reset, you can safely ignore this email.
  </p>
`,
		html.EscapeString(name),
		resetURL,
	)

	footerNoteHTML := "You received this because a password reset was requested for your Pad account."

	htmlBody := buildHTMLShell(body, footerNoteHTML, cloudMode)

	plainBody := buildPlainShell(
		fmt.Sprintf(`Hi %s, we received a request to reset your password.

Reset your password: %s

This link expires in 1 hour. If you didn't request a password reset, you can safely ignore this email.`, name, resetURL),
		"You received this because a password reset was requested for your Pad account.",
		cloudMode,
	)

	return s.Send(ctx, to, name, subject, htmlBody, plainBody)
}

// SendEmailVerification sends an email-verification link to a newly
// registered user. Mirrors SendPasswordReset (buildHTMLShell/buildPlainShell,
// CloudMode footer) with the copy adapted to verification and the link
// lifetime parameterized to 24 hours (matching verificationTokenTTL).
// PLAN-1933 Wave 2 / TASK-1936.
func (s *Sender) SendEmailVerification(ctx context.Context, to, name, verifyURL string) error {
	subject := "Verify your Pad email address"
	cloudMode := s.CloudMode()

	body := fmt.Sprintf(`  <p style="font-size: 16px; line-height: 1.5;">
    Hi %s, please confirm your email address to finish setting up your Pad account.
  </p>
  <p style="margin: 32px 0;">
    <a href="%s" style="display: inline-block; padding: 12px 28px; background: #2563eb; color: #fff; text-decoration: none; border-radius: 6px; font-size: 15px; font-weight: 500;">
      Verify Email
    </a>
  </p>
  <p style="font-size: 13px; color: #666; line-height: 1.5;">
    This link expires in 24 hours. If you didn't create a Pad account, you can safely ignore this email.
  </p>
`,
		html.EscapeString(name),
		verifyURL,
	)

	footerNoteHTML := "You received this because an email address was used to register a Pad account."

	htmlBody := buildHTMLShell(body, footerNoteHTML, cloudMode)

	plainBody := buildPlainShell(
		fmt.Sprintf(`Hi %s, please confirm your email address to finish setting up your Pad account.

Verify your email: %s

This link expires in 24 hours. If you didn't create a Pad account, you can safely ignore this email.`, name, verifyURL),
		"You received this because an email address was used to register a Pad account.",
		cloudMode,
	)

	return s.Send(ctx, to, name, subject, htmlBody, plainBody)
}

// SendAccountClaimed tells the owner of an address that their sign-in
// claimed a Pad account somebody else had registered with it and never
// verified (TASK-3351), and what the claim removed: the workspaces the
// registrant had joined (the account was taken out of them) and the ones
// the registrant had created (deleted). Either list may be empty.
func (s *Sender) SendAccountClaimed(ctx context.Context, to, name, provider string, stripped, deleted []string) error {
	subject := "You've claimed your Pad account"
	cloudMode := s.CloudMode()

	listHTML := func(names []string) string {
		var b strings.Builder
		b.WriteString(`<ul style="font-size: 15px; line-height: 1.5;">`)
		for _, n := range names {
			b.WriteString("<li>" + html.EscapeString(n) + "</li>")
		}
		b.WriteString("</ul>")
		return b.String()
	}
	listPlain := func(names []string) string {
		var b strings.Builder
		for _, n := range names {
			b.WriteString("  - " + n + "\n")
		}
		return b.String()
	}

	intro := fmt.Sprintf("Hi %s, you signed in with %s using this address. Someone had registered a Pad account with it and never verified it, so you've claimed that account. Every password, session and token it had was reset; only you can sign in to it now.",
		name, provider)

	var bodyHTML, bodyPlain strings.Builder
	bodyHTML.WriteString(`  <p style="font-size: 16px; line-height: 1.5;">` + html.EscapeString(intro) + "</p>\n")
	bodyPlain.WriteString(intro + "\n\n")
	if len(deleted) > 0 {
		line := "Workspaces created by whoever registered the address were deleted:"
		bodyHTML.WriteString(`  <p style="font-size: 15px; line-height: 1.5;">` + line + "</p>\n  " + listHTML(deleted) + "\n")
		bodyPlain.WriteString(line + "\n" + listPlain(deleted) + "\n")
	}
	if len(stripped) > 0 {
		line := "The account was removed from workspaces it had joined:"
		bodyHTML.WriteString(`  <p style="font-size: 15px; line-height: 1.5;">` + line + "</p>\n  " + listHTML(stripped) + "\n")
		bodyPlain.WriteString(line + "\n" + listPlain(stripped) + "\n")
	}
	closing := "If this wasn't you, reset the password of this email account and contact support@getpad.dev."
	bodyHTML.WriteString(`  <p style="font-size: 13px; color: #666; line-height: 1.5;">` + closing + "</p>\n")
	bodyPlain.WriteString(closing)

	footer := "You received this because your address was used to sign in to Pad."
	htmlBody := buildHTMLShell(bodyHTML.String(), footer, cloudMode)
	plainBody := buildPlainShell(bodyPlain.String(), footer, cloudMode)
	return s.Send(ctx, to, name, subject, htmlBody, plainBody)
}

// SendProviderLinked tells the account's owner that a sign-in provider was
// linked to their account (TASK-4745): which one, when, and what to do if it
// was not them. A link adds a way in, so the owner hears of every one.
func (s *Sender) SendProviderLinked(ctx context.Context, to, name, provider string, at time.Time) error {
	label := providerLabel(provider)
	subject := label + " was linked to your Pad account"
	cloudMode := s.CloudMode()

	intro := fmt.Sprintf("Hi %s, %s was linked to your Pad account on %s. You can now sign in with it.",
		name, label, at.UTC().Format("January 2, 2006 at 15:04 UTC"))
	warning := fmt.Sprintf("If this wasn't you, unlink %s from your account settings and change your password.", label)

	bodyHTML := `  <p style="font-size: 16px; line-height: 1.5;">` + html.EscapeString(intro) + "</p>\n" +
		`  <p style="font-size: 15px; line-height: 1.5;">` + html.EscapeString(warning) + "</p>\n"
	bodyPlain := intro + "\n\n" + warning

	footer := "You received this because a sign-in method was added to your Pad account."
	htmlBody := buildHTMLShell(bodyHTML, footer, cloudMode)
	plainBody := buildPlainShell(bodyPlain, footer, cloudMode)
	return s.Send(ctx, to, name, subject, htmlBody, plainBody)
}

// SendPasskeyAdded tells the account's owner that a passkey was added. It does
// not repeat the passkey's name, which whoever added it chose.
func (s *Sender) SendPasskeyAdded(ctx context.Context, to, name string, at time.Time) error {
	subject := "A passkey was added to your Pad account"
	cloudMode := s.CloudMode()

	intro := fmt.Sprintf("Hi %s, a passkey was added to your Pad account on %s. You can use it instead of a code when you sign in.",
		name, at.UTC().Format("January 2, 2006 at 15:04 UTC"))
	warning := "If this wasn't you, remove it in your account settings and change your password."

	bodyHTML := `  <p style="font-size: 16px; line-height: 1.5;">` + html.EscapeString(intro) + "</p>\n" +
		`  <p style="font-size: 15px; line-height: 1.5;">` + html.EscapeString(warning) + "</p>\n"
	bodyPlain := intro + "\n\n" + warning

	footer := "You received this because a passkey was added to your Pad account."
	htmlBody := buildHTMLShell(bodyHTML, footer, cloudMode)
	plainBody := buildPlainShell(bodyPlain, footer, cloudMode)
	return s.Send(ctx, to, name, subject, htmlBody, plainBody)
}

// SendTwoFactorOff tells the account's owner that two-factor authentication was
// turned off.
func (s *Sender) SendTwoFactorOff(ctx context.Context, to, name string, at time.Time) error {
	subject := "Two-factor authentication was turned off"
	cloudMode := s.CloudMode()

	intro := fmt.Sprintf("Hi %s, two-factor authentication was turned off for your Pad account on %s. Signing in now takes only your password or a linked account.",
		name, at.UTC().Format("January 2, 2006 at 15:04 UTC"))
	warning := "If this wasn't you, change your password and turn two-factor authentication on again in your account settings."

	bodyHTML := `  <p style="font-size: 16px; line-height: 1.5;">` + html.EscapeString(intro) + "</p>\n" +
		`  <p style="font-size: 15px; line-height: 1.5;">` + html.EscapeString(warning) + "</p>\n"
	bodyPlain := intro + "\n\n" + warning

	footer := "You received this because two-factor authentication was turned off for your Pad account."
	htmlBody := buildHTMLShell(bodyHTML, footer, cloudMode)
	plainBody := buildPlainShell(bodyPlain, footer, cloudMode)
	return s.Send(ctx, to, name, subject, htmlBody, plainBody)
}

// providerLabel is a provider's display name.
func providerLabel(provider string) string {
	switch provider {
	case "github":
		return "GitHub"
	case "google":
		return "Google"
	case "apple":
		return "Apple"
	case "claude":
		return "Claude"
	}
	return provider
}

// SendPaymentFailed notifies a user that a Stripe invoice attempt failed.
// Called by the sidecar (via POST /api/v1/admin/payment-failed) after it
// handles an invoice.payment_failed webhook. The email links to the
// billing page so the user can update their card before Stripe's next
// dunning attempt. amountDisplay is a pre-formatted human-readable
// string like "$10.00" or empty to omit the amount line; nextRetryDisplay
// is the same for the retry date ("April 30, 2026" or empty).
func (s *Sender) SendPaymentFailed(ctx context.Context, to, name, amountDisplay, nextRetryDisplay, billingURL string) error {
	subject := "Your Pad payment couldn't be processed"
	cloudMode := s.CloudMode()

	// Build optional lines conditionally so we don't ship empty paragraphs
	// when the webhook payload lacks amount or retry info (Stripe normally
	// includes both, but we avoid assuming it).
	amountLineHTML := ""
	amountLinePlain := ""
	if amountDisplay != "" {
		amountLineHTML = fmt.Sprintf(
			`<p style="font-size: 15px; line-height: 1.5; margin: 0 0 12px;">Amount: <strong>%s</strong></p>`,
			html.EscapeString(amountDisplay),
		)
		amountLinePlain = fmt.Sprintf("Amount: %s\n", amountDisplay)
	}

	retryLineHTML := ""
	retryLinePlain := ""
	if nextRetryDisplay != "" {
		retryLineHTML = fmt.Sprintf(
			`<p style="font-size: 15px; line-height: 1.5; margin: 0 0 24px;">Stripe will retry on <strong>%s</strong>. To avoid an interruption, update your card before then.</p>`,
			html.EscapeString(nextRetryDisplay),
		)
		retryLinePlain = fmt.Sprintf("Stripe will retry on %s. To avoid an interruption, update your card before then.\n\n", nextRetryDisplay)
	} else {
		retryLineHTML = `<p style="font-size: 15px; line-height: 1.5; margin: 0 0 24px;">Stripe will retry automatically over the next few days. To avoid an interruption, update your card before then.</p>`
		retryLinePlain = "Stripe will retry automatically over the next few days. To avoid an interruption, update your card before then.\n\n"
	}

	body := fmt.Sprintf(`  <p style="font-size: 16px; line-height: 1.5; margin: 0 0 16px;">
    Hi %s,
  </p>
  <p style="font-size: 16px; line-height: 1.5; margin: 0 0 16px;">
    We tried to charge your card for your Pad Pro subscription but the payment didn't go through.
  </p>
  %s
  %s
  <p style="margin: 32px 0;">
    <a href="%s" style="display: inline-block; padding: 12px 28px; background: #2563eb; color: #fff; text-decoration: none; border-radius: 6px; font-size: 15px; font-weight: 500;">
      Update payment method
    </a>
  </p>
  <p style="font-size: 15px; line-height: 1.5; margin: 0 0 24px;">
    On the billing page, choose Manage Billing to update your card.
  </p>
  <p style="font-size: 13px; color: #666; line-height: 1.5;">
    If you meant to cancel, you can ignore this email — the subscription will cancel automatically after Stripe's retries are exhausted.
  </p>
`,
		html.EscapeString(name),
		amountLineHTML,
		retryLineHTML,
		html.EscapeString(billingURL),
	)

	footerNoteHTML := "You received this because your Pad account has a Pro subscription with a failed payment. Replies go to support@getpad.dev."

	htmlBody := buildHTMLShell(body, footerNoteHTML, cloudMode)

	plainBody := buildPlainShell(
		fmt.Sprintf(`Hi %s,

We tried to charge your card for your Pad Pro subscription but the payment didn't go through.

%s%sUpdate your payment method: %s
On the billing page, choose Manage Billing to update your card.

If you meant to cancel, you can ignore this email — the subscription will cancel automatically after Stripe's retries are exhausted.`,
			name,
			amountLinePlain,
			retryLinePlain,
			billingURL,
		),
		"You received this because your Pad account has a Pro subscription with a failed payment. Replies go to support@getpad.dev.",
		cloudMode,
	)

	return s.Send(ctx, to, name, subject, htmlBody, plainBody)
}

// SendTest sends a test email to verify the email configuration.
func (s *Sender) SendTest(ctx context.Context, to string) error {
	subject := "Pad — Test Email"
	cloudMode := s.CloudMode()

	body := `  <p style="font-size: 16px; line-height: 1.5;">
    This is a test email from your Pad instance. If you're reading this, email delivery is working correctly!
  </p>
`

	footerNoteHTML := "Sent from Pad platform settings."

	htmlBody := buildHTMLShell(body, footerNoteHTML, cloudMode)

	plainBody := buildPlainShell(
		"This is a test email from your Pad instance. If you're reading this, email delivery is working correctly!",
		"Sent from Pad platform settings.",
		cloudMode,
	)

	return s.Send(ctx, to, "", subject, htmlBody, plainBody)
}

// SendStepUpCode sends a single-use code for an API key access change.
func (s *Sender) SendStepUpCode(ctx context.Context, to, code string) error {
	body := fmt.Sprintf(`<p>Use this code to verify an API key access change:</p><p style="font-size: 24px; font-weight: bold;">%s</p><p>This code expires in 10 minutes and can be used once.</p>`, html.EscapeString(code))
	note := "If you did not request this code, do not share it."
	cloud := s.CloudMode()
	return s.Send(ctx, to, "", "Verify your API key access change", buildHTMLShell(body, note, cloud), buildPlainShell(fmt.Sprintf("Your verification code is: %s\n\nThis code expires in 10 minutes and can be used once.", code), note, cloud))
}

// SendTwoFactorOffCode sends a single-use code that turns two-factor
// authentication off, for an owner who lost their codes.
func (s *Sender) SendTwoFactorOffCode(ctx context.Context, to, code string) error {
	use := "Use this code to turn off two-factor authentication for your Pad account:"
	expiry := "It expires in 10 minutes and works once."
	warning := "If you didn't ask for this, somebody is signed in to your account. Don't share the code, and change your password."
	body := fmt.Sprintf(`<p>%s</p><p style="font-size: 24px; font-weight: bold;">%s</p><p>%s</p><p>%s</p>`,
		html.EscapeString(use), html.EscapeString(code), html.EscapeString(expiry), html.EscapeString(warning))
	footer := "You received this because a code to turn off two-factor authentication was requested for your Pad account."
	cloud := s.CloudMode()
	return s.Send(ctx, to, "", "Code to turn off two-factor authentication", buildHTMLShell(body, footer, cloud),
		buildPlainShell(use+"\n\n"+code+"\n\n"+expiry+"\n\n"+warning, footer, cloud))
}

// APIKeyRevokedSource describes where an exposed key was reported.
type APIKeyRevokedSource struct {
	GitHub   bool
	FoundURL string
}

var padKeyInURL = regexp.MustCompile(`pad_[0-9a-f]{64}`)

func (source APIKeyRevokedSource) location() string {
	raw := source.FoundURL
	if !source.GitHub || raw == "" || len(raw) > 2048 || padKeyInURL.MatchString(raw) {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Host != "github.com" && u.Host != "gist.github.com") {
		return ""
	}
	return "Found at: " + raw
}

// SendAPIKeyRevoked names the key by name and prefix only. Omitting the
// source preserves the original exposure report notice.
func (s *Sender) SendAPIKeyRevoked(ctx context.Context, to, name, keyName, keyPrefix string, at time.Time, sources ...APIKeyRevokedSource) error {
	subject := "A Pad API key was revoked"
	cloudMode := s.CloudMode()

	when := at.UTC().Format("January 2, 2006 at 15:04 UTC")
	greeting := "Hi,"
	if name != "" {
		greeting = "Hi " + name + ","
	}
	var source APIKeyRevokedSource
	if len(sources) > 0 {
		source = sources[0]
	}
	reason := "it was reported as exposed"
	if source.GitHub {
		reason = "GitHub secret scanning found it in a public location"
	}
	intro := fmt.Sprintf("your Pad API key \"%s\" (%s…) was revoked on %s because %s. It no longer works.",
		keyName, keyPrefix, when, reason)
	advice := "Create a new key to replace it wherever it was used, and remove the leaked copy from where it was found, such as a repository, log or paste."

	bodyHTML := `  <p style="font-size: 16px; line-height: 1.5;">` + html.EscapeString(greeting+" "+intro) + "</p>\n"
	bodyPlain := greeting + " " + intro
	if location := source.location(); location != "" {
		bodyHTML += `  <p style="font-size: 15px; line-height: 1.5;">` + html.EscapeString(location) + "</p>\n"
		bodyPlain += "\n\n" + location
	}
	bodyHTML += `  <p style="font-size: 15px; line-height: 1.5;">` + html.EscapeString(advice) + "</p>\n"
	bodyPlain += "\n\n" + advice

	footer := "You received this because an API key on your Pad account was revoked."
	htmlBody := buildHTMLShell(bodyHTML, footer, cloudMode)
	plainBody := buildPlainShell(bodyPlain, footer, cloudMode)
	return s.Send(ctx, to, name, subject, htmlBody, plainBody)
}
