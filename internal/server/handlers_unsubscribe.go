package server

import (
	"crypto/sha256"
	"encoding/hex"
	"html/template"
	"log/slog"
	"net/http"
	"strings"

	"github.com/PerpetualSoftware/pad/internal/email"
	"github.com/PerpetualSoftware/pad/internal/store"
)

// unsubscribeSecret derives a stable HMAC key from the Maileroo API key.
// This avoids needing a separate secret config — if the API key changes,
// old unsubscribe links stop working, which is an acceptable trade-off.
func (s *Server) unsubscribeSecret() string {
	if s.email == nil {
		return ""
	}
	h := sha256.Sum256([]byte("pad-unsubscribe:" + s.emailAPIKey.Reveal()))
	return hex.EncodeToString(h[:])
}

// handleUnsubscribe processes GET and POST /api/v1/unsubscribe?email=x&token=y
// This endpoint is unauthenticated — anyone with a valid HMAC token can opt out.
//
// GET only shows a page with a button, because mail scanners and link previews
// open every link in a message (BUG-5506). The button POSTs to the same URL,
// and only the POST opts out.
func (s *Server) handleUnsubscribe(w http.ResponseWriter, r *http.Request) {
	emailAddr := strings.TrimSpace(r.URL.Query().Get("email"))
	token := r.URL.Query().Get("token")

	if emailAddr == "" || token == "" {
		renderUnsubPage(w, http.StatusBadRequest, unsubData{
			Title:   "Invalid Link",
			Message: "This unsubscribe link is missing required parameters.",
		})
		return
	}

	secret := s.unsubscribeSecret()
	if secret == "" || !email.ValidateUnsubscribeToken(emailAddr, token, secret) {
		renderUnsubPage(w, http.StatusBadRequest, unsubData{
			Title:   "Invalid Link",
			Message: "This unsubscribe link is invalid or has expired.",
		})
		return
	}

	if r.Method != http.MethodPost {
		renderUnsubPage(w, http.StatusOK, unsubData{
			Title:            "Unsubscribe?",
			Message:          "Press the button and",
			ShowEmailMessage: true,
			ShowConfirm:      true,
			Email:            emailAddr,
		})
		return
	}

	if err := s.store.OptOutEmail(emailAddr); err != nil {
		if store.IsDBRetryable(err) {
			// A page, not JSON: same 503 + Retry-After as every busy answer
			// (TASK-4278), with the retry wording a person can act on.
			slog.Warn("unsubscribe: database busy", "error", err)
			w.Header().Set("Retry-After", "2")
			msg := "The server is busy and nothing was changed. Please try this link again in a moment."
			if store.IsDBOutcomeUnknown(err) {
				// Cut off client-side: the opt-out may have landed. The link
				// is idempotent, so trying it again is still the right step.
				msg = "The server was busy and may not have finished this request. Please try this link again in a moment."
			}
			renderUnsubPage(w, http.StatusServiceUnavailable, unsubData{
				Title:   "Busy",
				Message: msg,
			})
			return
		}
		slog.Error("unsubscribe: opt-out failed", "error", err)
		// 500: page response with fixed text; err is logged above, never shown.
		renderUnsubPage(w, http.StatusInternalServerError, unsubData{
			Title:   "Error",
			Message: "Something went wrong. Please try again later.",
		})
		return
	}

	renderUnsubPage(w, http.StatusOK, unsubData{
		Title: "Unsubscribed",
		// The template autoescapes Email before it reaches the rendered
		// HTML, so even a malicious address like `"><script>alert(1)</script>`
		// is neutered. The <strong> wrapping is applied in the template,
		// not here — never again interpolate user input into a format
		// string that composes HTML.
		Message:          "You've been unsubscribed.",
		ShowEmailMessage: true,
		Email:            emailAddr,
	})
}

type unsubData struct {
	Title            string
	Message          string
	ShowEmailMessage bool
	ShowConfirm      bool
	Email            string
}

// unsubPageTemplate is compiled once at init time. html/template auto-
// escapes any value interpolated with {{.Field}}, so user-controlled
// fields cannot inject markup or scripts into the rendered page.
var unsubPageTemplate = template.Must(template.New("unsub").Parse(`<!DOCTYPE html>
<html>
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} — Pad</title>
</head>
<body style="font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif; color: #1a1a1a; max-width: 480px; margin: 80px auto; padding: 0 20px; text-align: center;">
  <div style="margin-bottom: 24px;">
    <strong style="font-size: 18px;">Pad</strong>
  </div>
  <h1 style="font-size: 22px; font-weight: 600; margin-bottom: 12px;">{{.Title}}</h1>
  <p style="font-size: 15px; line-height: 1.5; color: #444;">
    {{.Message}}{{if .ShowEmailMessage}} <strong style="overflow-wrap: anywhere;">{{.Email}}</strong> will no longer receive non-transactional emails from this Pad instance.{{end}}
  </p>
{{- if .ShowConfirm}}
  <form method="post" style="margin-top: 24px;">
    <button type="submit" style="font: inherit; font-size: 15px; font-weight: 600; color: #fff; background: #1a1a1a; border: 0; border-radius: 6px; padding: 12px 24px; cursor: pointer;">Unsubscribe</button>
  </form>
{{- end}}
</body>
</html>`))

// renderUnsubPage writes the unsubscribe status page with a strict CSP.
// The CSP denies scripts, inline event handlers, iframes, and remote
// resources outright — this page only needs its own inline styles and a
// form that posts back to this server, and
// the HTML-escaped output already covers most XSS. CSP is defense in
// depth for any future regression in the email validation / template.
func renderUnsubPage(w http.ResponseWriter, status int, data unsubData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy",
		"default-src 'none'; style-src 'unsafe-inline'; script-src 'none'; script-src-attr 'none'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if err := unsubPageTemplate.Execute(w, data); err != nil {
		// Response already committed — best we can do is log.
		slog.Error("unsubscribe template render failed", "error", err)
	}
}
