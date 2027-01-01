package webhooks

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/PerpetualSoftware/pad/internal/logging"
	"github.com/PerpetualSoftware/pad/internal/models"
)

// maxWebhookRedirects caps how many HTTP redirects a delivery will follow.
// Every hop is re-validated by checkRedirect, so this is a belt-and-braces
// bound against redirect loops rather than the primary SSRF control.
const maxWebhookRedirects = 5

// errRedirectRejected marks a delivery error that originated in checkRedirect
// (an SSRF-blocked redirect hop or an exceeded redirect chain). http.Client.Do
// surfaces CheckRedirect errors wrapped in a *url.Error, so attemptDeliver uses
// errors.Is to distinguish these PERMANENT rejections from genuinely transient
// network errors — retrying a redirect to an internal target is pointless (and
// undesirable). The wrapping *url.Error implements Unwrap, so errors.Is reaches
// this sentinel.
var errRedirectRejected = errors.New("webhook redirect rejected")

// deliveryTimeout is the total per-delivery HTTP timeout.
const deliveryTimeout = 10 * time.Second

// maxDeliveryAttempts caps how many times a single delivery is attempted
// before giving up. Only transient failures (network errors, timeouts, 5xx)
// consume retries; permanent failures (4xx, SSRF block) stop immediately.
const maxDeliveryAttempts = 3

// defaultRetryBackoff is the base backoff between transient-failure retries;
// the Nth wait is defaultRetryBackoff * N (linear). Overridable via the
// Dispatcher.retryBackoff field (set to 0 in tests to avoid sleeping).
const defaultRetryBackoff = 500 * time.Millisecond

// deliveryResult classifies the outcome of a single delivery attempt so the
// retry loop knows whether to retry (transient), give up (permanent), or
// stop happily (success).
type deliveryResult int

const (
	deliverySuccess deliveryResult = iota
	deliveryTransient
	deliveryPermanent
	// deliverySuppressed: the hook's workspace was soft-deleted after the
	// hook list was read (BUG-3340). Nothing was sent and nothing is owed; it
	// is not the endpoint's failure, so it does not count against the hook.
	deliverySuppressed
	// deliveryDeferred: the workspace's liveness could not be determined (a
	// store error). Nothing was sent, the event is still owed (the outbox
	// keeps it pending), and it is not charged to the endpoint (BUG-3340).
	deliveryDeferred
)

// WebhookStore is the interface the dispatcher needs to fetch webhooks
// and record delivery outcomes.
type WebhookStore interface {
	ListWebhooks(workspaceID string) ([]models.Webhook, error)
	UpdateWebhookFailure(id string, failed bool) error
	// WorkspaceLive reports whether the workspace exists and is not
	// soft-deleted. ListWebhooks already returns nothing for a deleted
	// workspace; this is re-checked before every send, retry and redirect,
	// because a delivery holding a hook list read before the deletion would
	// otherwise keep sending item content after it (BUG-3340).
	WorkspaceLive(workspaceID string) (bool, error)
}

// OwnerDeliveryLedger is optionally implemented by the store: per-endpoint
// delivery state for owner hooks (TASK-3408 U10c recorded only successes;
// TASK-3409 records every outcome). DeliverEvent skips an owner hook whose
// row for the event is terminal, so a retry goes only to endpoints still
// owed: one that accepted the event is not sent it again, and neither is one
// that permanently refused it. A transient outcome is recorded with its
// attempts and last error and stays owed.
type OwnerDeliveryLedger interface {
	OwnerDeliveryStatus(eventID, webhookID string) (string, error)
	RecordOwnerOutcome(eventID, webhookID, status, lastError string, attempts int) error
	// RecordOwnerDropped marks the event dropped for an endpoint that stopped
	// being owed it (deactivated) and counts the drop on the hook.
	RecordOwnerDropped(eventID, webhookID string) error
}

// Owner delivery statuses, as the ledger stores them (the store's
// webhook_deliveries vocabulary).
const (
	OwnerStatusDelivered = "delivered"
	OwnerStatusPermanent = "permanent"
	OwnerStatusTransient = "transient"
	OwnerStatusDropped   = "dropped"
)

// ownerStatusTerminal: an owner endpoint's part in the event is over.
func ownerStatusTerminal(status string) bool {
	switch status {
	case OwnerStatusDelivered, OwnerStatusPermanent, OwnerStatusDropped:
		return true
	}
	return false
}

// errWorkspaceGone stops a request whose webhook's workspace was deleted while
// it was in flight; errWorkspaceUnknown stops one whose workspace could not be
// checked (BUG-3340). The first is suppressed, the second deferred.
var (
	errWorkspaceGone    = errors.New("webhook workspace was deleted")
	errWorkspaceUnknown = errors.New("webhook workspace liveness unknown")
)

// webhookWorkspaceKey carries the delivering hook's workspace on the request
// context, so checkRedirect can re-check it before following a hop.
type webhookWorkspaceKey struct{}

// WebhookPayload is the JSON body sent to each webhook endpoint.
type WebhookPayload struct {
	// ID is the outbox row id — the CONSUMER DEDUPE KEY. SPEC-3 §Delivery
	// guarantees promises webhooks at-least-once with duplicates possible by
	// design, and tells consumers to dedupe on the event id; before the drain
	// existed, no id reached the wire at all, so that instruction named a
	// field nobody could see.
	//
	// omitempty because one caller legitimately has no event: the
	// "webhook.test" ping a user fires from the CLI is not a kernel event,
	// has no outbox row, and must not invent an id a consumer would dedupe
	// against.
	ID string `json:"id,omitempty"`

	// BatchID correlates deliveries that belong to ONE bulk operation.
	//
	// Present on the folded item.bulk_updated event AND on any member
	// delivered individually — which happens when a drain pass claims members
	// before their header lands (SPEC-3 v1.6 makes "one wire event per batch"
	// the normal case rather than an invariant). Without it on BOTH, a
	// consumer receiving singles-then-partial-batch has no way to tell they
	// were one operation, which is the entire reason the field exists (the
	// correlation was claimed in comments and reachable only
	// from the folded half).
	BatchID   string      `json:"batch_id,omitempty"`
	Event     string      `json:"event"`
	Workspace string      `json:"workspace"`
	Timestamp string      `json:"timestamp"`
	Data      interface{} `json:"data"`
}

// Delivery is one canonical event to put on the wire.
//
// A struct rather than four positional strings because three of them are
// strings that would silently transpose, and the one that matters most
// (OccurredAt vs dispatch time) is the one a reader would least suspect.
type Delivery struct {
	WorkspaceID string
	// EventID is the outbox row id, reaching the consumer as the dedupe key.
	EventID string
	// BatchID is the bulk operation this event belongs to, empty for the
	// single-item mutations that are almost all of them.
	BatchID string
	// Event is the canonical events/1 name. The webhook wire name IS the
	// canonical name — no mapping, unlike SSE's snake_case surface.
	Event string
	// OccurredAt is the EVENT'S OWN timestamp, not dispatch time. SPEC-3
	// §Bindings pins time-relative predicates to it precisely so a delayed
	// drain cannot change how a predicate evaluates; stamping time.Now() here
	// would make every consumer's notion of when the mutation happened depend
	// on how backed up the queue was.
	OccurredAt string
	// Payload is the stored outbox payload, embedded VERBATIM under "data".
	// json.RawMessage rather than []byte: []byte would base64-encode the
	// snapshot into a string, which is valid JSON and completely unusable.
	Payload json.RawMessage
}

// DeliveryOutcome is what the drain acks on.
//
// Counts rather than a single status because one event fans out to N
// endpoints, and the answers can differ: an endpoint that 404s permanently and
// one that times out transiently are the same "not delivered" to a boolean and
// opposite decisions to a retry loop.
type DeliveryOutcome struct {
	// Matched is how many active webhooks selected this event. ZERO IS A
	// SUCCESS, not a failure — a workspace with no webhooks has nothing owed
	// to it, and treating it as undelivered would leave every event in every
	// webhook-less workspace pending until the retention bound deleted it.
	Matched   int
	Succeeded int
	// Permanent counts endpoints that rejected the delivery in a way no retry
	// fixes (4xx, SSRF block, malformed URL). They do NOT hold the event
	// pending: re-delivering to an endpoint that will reject it again buys
	// nothing and costs the whole workspace's queue its progress.
	Permanent int
	// Transient counts endpoints whose retries were exhausted (network error,
	// timeout, 5xx). These DO hold the event pending — the durable retry is
	// the drain's, and it is the reason the outbox exists.
	Transient int
	LastError string
}

// Retryable reports whether any endpoint's failure is worth another drain
// pass. It is the ack decision, stated once here rather than re-derived by
// every caller from the counts.
func (o DeliveryOutcome) Retryable() bool { return o.Transient > 0 }

// Dispatcher sends webhook HTTP POST notifications for workspace events.
type Dispatcher struct {
	store  WebhookStore
	client *http.Client
	// spawn runs a delivery goroutine. When nil, deliveries run on a plain
	// `go f()`. The server injects Server.goAsync here (via SetSpawn) so
	// in-flight deliveries are tracked on s.bg and awaited by Server.Stop()
	// — closing the BUG-842 shutdown race where a detached delivery writes
	// to an already-closed store — and inherit goAsync's panic recovery.
	spawn func(func())
	// retryBackoff is the base wait between transient-failure retries.
	// Defaults to defaultRetryBackoff; tests set it to 0.
	retryBackoff time.Duration
	SkipSSRF     bool // Skip SSRF validation (for tests only)
	// ctx bounds every backoff wait and app attempt; the server cancels it
	// when it stops, so a pending retry ends at once instead of sleeping
	// through shutdown (TASK-3408 U10b). Background when unset.
	ctx context.Context
	// wait is the backoff wait: false when ctx ended first. A field so a
	// test can record the schedule without sleeping.
	wait func(ctx context.Context, d time.Duration) bool
	// now is the signing clock (signature v2's t=).
	now func() time.Time
}

// SetRetryBackoff sets the base retry backoff (tests set 0 to not wait).
func (d *Dispatcher) SetRetryBackoff(b time.Duration) { d.retryBackoff = b }

// SetContext sets the context that bounds backoff waits and app attempts.
func (d *Dispatcher) SetContext(ctx context.Context) { d.ctx = ctx }

func (d *Dispatcher) context() context.Context {
	if d.ctx != nil {
		return d.ctx
	}
	return context.Background()
}

// timerWait waits dur or until ctx ends, whichever is first, and reports
// whether the full wait elapsed. It replaces time.Sleep in the retry loop.
func timerWait(ctx context.Context, dur time.Duration) bool {
	t := time.NewTimer(dur)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// SetSpawn injects the goroutine spawner used for deliveries. Passing the
// server's tracked-goroutine helper (Server.goAsync) makes Server.Stop()
// wait for in-flight deliveries. A nil spawn (the default) falls back to a
// plain goroutine, keeping standalone Dispatcher usage working.
func (d *Dispatcher) SetSpawn(spawn func(func())) {
	d.spawn = spawn
}

// run executes fn on the injected spawner, or a plain goroutine if none is set.
func (d *Dispatcher) run(fn func()) {
	if d.spawn != nil {
		d.spawn(fn)
		return
	}
	go fn()
}

// NewDispatcher creates a Dispatcher with the given store.
//
// The delivery client enforces the SSRF guard at connect time, not just at
// parse time: its dialer's Control callback re-checks the ACTUAL resolved IP
// before the socket connects (closing the DNS-rebind TOCTOU where a hostname
// validates as public then resolves to an internal IP), and CheckRedirect
// re-runs ValidateWebhookURL on every hop so a 302 can't bounce the request
// to an internal target. Proxy is intentionally nil — honoring HTTP(S)_PROXY
// would connect to the proxy host and skip our dialer's IP check entirely.
func NewDispatcher(store WebhookStore) *Dispatcher {
	d := &Dispatcher{store: store, retryBackoff: defaultRetryBackoff, wait: timerWait, now: time.Now}

	dialer := &net.Dialer{
		Timeout:   deliveryTimeout,
		KeepAlive: 30 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			if d.SkipSSRF {
				return nil
			}
			return screenDialAddr(address)
		},
	}
	d.client = &http.Client{
		Timeout: deliveryTimeout,
		Transport: &http.Transport{
			Proxy:                 nil, // never route through an env proxy — see NewDispatcher docstring
			DialContext:           dialer.DialContext,
			MaxIdleConns:          100,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		},
		CheckRedirect: d.checkRedirect,
	}
	return d
}

// checkRedirect re-validates every redirect hop against the SSRF guard and
// caps the redirect chain length. Without it, an allowed public endpoint
// could 302 the delivery to an internal address.
func (d *Dispatcher) checkRedirect(req *http.Request, via []*http.Request) error {
	if wsID, _ := req.Context().Value(webhookWorkspaceKey{}).(string); wsID != "" {
		live, err := d.store.WorkspaceLive(wsID)
		if err != nil {
			return errWorkspaceUnknown
		}
		if !live {
			return errWorkspaceGone
		}
	}
	if len(via) >= maxWebhookRedirects {
		return fmt.Errorf("%w: stopped after %d redirects", errRedirectRejected, maxWebhookRedirects)
	}
	// The event must arrive as sent (BUG-3662). net/http turns a 301, 302 or
	// 303 after a POST into a bodyless GET and keeps the headers, so the
	// receiver got a GET carrying a signature for a body it never saw, and a
	// 2xx to it was recorded as delivered. 307 and 308 keep the method and
	// the body, and are followed.
	if len(via) > 0 {
		orig := via[0]
		if req.Method != orig.Method || (orig.GetBody != nil && req.GetBody == nil) {
			return fmt.Errorf("%w: a %s redirect to %s would resend the event as a bodyless %s",
				errRedirectRejected, redirectStatus(req), req.URL.Redacted(), req.Method)
		}
	}
	if d.SkipSSRF {
		return nil
	}
	// The lookup is bound to the attempt (BUG-3661); a failed one is the
	// resolver's, not the policy's, and stays retryable: it is returned
	// without errRedirectRejected, so the delivery is transient.
	ctx, cancel := context.WithTimeout(req.Context(), deliveryTimeout)
	defer cancel()
	if err := ValidateWebhookURLContext(ctx, req.URL.String()); err != nil {
		if IsResolveError(err) {
			return fmt.Errorf("redirect to %s: %w", req.URL.Redacted(), err)
		}
		return fmt.Errorf("%w: redirect to %s blocked: %v", errRedirectRejected, req.URL.Redacted(), err)
	}
	return nil
}

// redirectStatus names the status that produced a redirect hop, for logs.
func redirectStatus(req *http.Request) string {
	if req.Response != nil {
		return strconv.Itoa(req.Response.StatusCode)
	}
	return "redirect"
}

// screenDialAddr rejects a dial to a private/reserved IP. The dialer calls
// this with the resolved connection address (ip:port), so it validates the
// exact target the socket is about to connect to — this is the dial-time
// check that defeats DNS rebinding.
func screenDialAddr(address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("%w: %q is not a resolved IP", errDialBlocked, address)
	}
	if isPrivateIP(ip) {
		return fmt.Errorf("%w: private or reserved IP %s", errDialBlocked, ip)
	}
	return nil
}

// errDialBlocked marks screenDialAddr's refusal. It is the policy's, like a
// blocked URL, so a delivery that hits it is permanent, not a network error
// to retry (BUG-3661): before, any Do error that was not a
// rejected redirect counted as transient, this one included.
var errDialBlocked = errors.New("webhook dial blocked")

// Dispatch sends the event payload to all matching active webhooks for the
// workspace. Each delivery runs in its own goroutine so the caller is never
// blocked, and NOTHING IS REPORTED BACK — by design, for the one caller that
// remains: the "webhook.test" ping, which is a user pressing a button and
// reading the result on the webhook row, not a kernel event with an outbox
// row to ack.
//
// Canonical events do not come through here. They go through DeliverEvent,
// because a drain cannot mark a row dispatched on the strength of having
// SPAWNED some goroutines.
func (d *Dispatcher) Dispatch(workspaceID, event string, data interface{}) {
	hooks, err := d.store.ListWebhooks(workspaceID)
	if err != nil {
		slog.Error("failed to list webhooks", "workspace", workspaceID, "error", err)
		return
	}

	body, err := json.Marshal(WebhookPayload{
		Event:     event,
		Workspace: workspaceID,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Data:      data,
	})
	if err != nil {
		slog.Error("failed to marshal webhook payload", "error", err)
		return
	}

	for _, hook := range hooks {
		if !hook.Active {
			continue
		}
		if !matchesEvent(hook.Events, event) {
			continue
		}
		d.run(func() { d.deliver(hook, body) })
	}
}

// DeliverEvent puts one canonical event on the wire SYNCHRONOUSLY and reports
// what happened to each matching endpoint.
//
// This exists because acking is only honest if the ack follows the delivery.
// Dispatch returns once its goroutines are spawned, so a drain built on it
// would stamp rows dispatched while the HTTP requests were still in flight —
// and a crash in that window loses exactly the events the outbox was built to
// make unlosable. Blocking is the point, and the caller is a background drain
// that has nothing better to do.
//
// The returned error is reserved for failures that are the SERVER's, not an
// endpoint's — listing webhooks, marshalling the envelope. Those must not ack:
// nothing was attempted, so the event is still owed. Per-endpoint failures
// come back in the outcome instead, where the retry decision can see the
// difference between "rejected us" and "did not answer".
func (d *Dispatcher) DeliverEvent(dv Delivery) (DeliveryOutcome, error) {
	var out DeliveryOutcome

	hooks, err := d.store.ListWebhooks(dv.WorkspaceID)
	if err != nil {
		return out, fmt.Errorf("list webhooks: %w", err)
	}

	body, err := json.Marshal(WebhookPayload{
		ID:        dv.EventID,
		BatchID:   dv.BatchID,
		Event:     dv.Event,
		Workspace: dv.WorkspaceID,
		Timestamp: dv.OccurredAt,
		Data:      dv.Payload,
	})
	if err != nil {
		return out, fmt.Errorf("marshal webhook payload: %w", err)
	}

	ledger, _ := d.store.(OwnerDeliveryLedger)
	for _, hook := range hooks {
		if !hook.Active {
			// A deactivated endpoint (by its owner, or automatically after
			// consecutive failures) is no longer owed the event. If an
			// earlier pass left it owed, that is a drop: recorded and
			// counted, so the loss is visible rather than silent (TASK-3409).
			// Nothing is recorded for a hook that never had a row.
			if ledger != nil && dv.EventID != "" && matchesEvent(hook.Events, dv.Event) {
				st, err := ledger.OwnerDeliveryStatus(dv.EventID, hook.ID)
				if err != nil {
					return out, fmt.Errorf("owner delivery ledger: %w", err)
				}
				if st != "" && !ownerStatusTerminal(st) {
					if err := ledger.RecordOwnerDropped(dv.EventID, hook.ID); err != nil {
						return out, fmt.Errorf("owner delivery ledger: %w", err)
					}
				}
			}
			continue
		}
		if !matchesEvent(hook.Events, dv.Event) {
			continue
		}
		out.Matched++
		if ledger != nil && dv.EventID != "" {
			st, err := ledger.OwnerDeliveryStatus(dv.EventID, hook.ID)
			if err != nil {
				return out, fmt.Errorf("owner delivery ledger: %w", err)
			}
			if ownerStatusTerminal(st) {
				// Decided on an earlier pass (TASK-3409): not sent again.
				if st == OwnerStatusDelivered {
					out.Succeeded++
				} else {
					out.Permanent++
				}
				continue
			}
		}
		res, attempts := d.deliverCounted(hook, body)
		if ledger != nil && dv.EventID != "" {
			if status, lastErr, ok := ownerOutcomeStatus(res); ok {
				if err := ledger.RecordOwnerOutcome(dv.EventID, hook.ID, status, lastErr, attempts); err != nil {
					// Not fatal: the cost is one possible re-send on the
					// next pass, the behaviour before the ledger existed.
					slog.Error("owner delivery ledger: record failed", "webhook_id", hook.ID, "error", err)
				}
			}
		}
		switch res {
		case deliverySuppressed:
			// The workspace was deleted mid-delivery: this hook no longer
			// selects the event, and nothing is owed to it.
			out.Matched--
		case deliveryDeferred:
			// Liveness unknown: still owed, so the outbox must not ack.
			out.Transient++
			out.LastError = "workspace liveness unknown for " + hook.ID
		case deliverySuccess:
			out.Succeeded++
		case deliveryPermanent:
			out.Permanent++
			out.LastError = "permanent delivery failure to " + hook.ID
		default:
			out.Transient++
			out.LastError = "transient delivery failure to " + hook.ID
		}
	}
	return out, nil
}

// deliver sends a webhook, retrying transient failures up to
// maxDeliveryAttempts with linear backoff, records the final outcome once via
// the store, and RETURNS that outcome. The async Dispatch path discards the
// return; DeliverEvent tallies it, which is the whole of requirement 2. Permanent failures (4xx, SSRF block, malformed URL)
// stop immediately without consuming retries.
func (d *Dispatcher) deliver(hook models.Webhook, body []byte) deliveryResult {
	result, _ := d.deliverCounted(hook, body)
	return result
}

// ownerOutcomeStatus maps a delivery result to the ledger status recorded for
// an owner endpoint, and false when nothing is recorded (a suppressed or
// deferred delivery was not the endpoint's doing).
func ownerOutcomeStatus(res deliveryResult) (status, lastErr string, ok bool) {
	switch res {
	case deliverySuccess:
		return OwnerStatusDelivered, "", true
	case deliveryPermanent:
		return OwnerStatusPermanent, "permanent delivery failure", true
	case deliveryTransient:
		return OwnerStatusTransient, "transient delivery failure", true
	}
	return "", "", false
}

// deliverCounted is deliver, also reporting how many requests it made.
func (d *Dispatcher) deliverCounted(hook models.Webhook, body []byte) (deliveryResult, int) {
	result := deliveryPermanent
	attempts := 0
	for attempt := 1; attempt <= maxDeliveryAttempts; attempt++ {
		result = d.attemptDeliver(hook, body)
		if result == deliverySuppressed || result == deliveryDeferred {
			return result, attempts // not the endpoint's doing; record nothing
		}
		attempts++
		if result != deliveryTransient {
			break // success or permanent failure — no point retrying
		}
		if attempt < maxDeliveryAttempts {
			if backoff := d.retryBackoff * time.Duration(attempt); backoff > 0 && !d.wait(d.context(), backoff) {
				// Stopping: the event stays owed (transient), and no
				// further attempt is made.
				break
			}
		}
	}
	d.store.UpdateWebhookFailure(hook.ID, result != deliverySuccess)
	return result, attempts
}

// attemptDeliver performs a single HTTP POST to the webhook URL and
// classifies the outcome. It does NOT record the result — deliver owns the
// single terminal store write so the retry loop doesn't churn the store.
func (d *Dispatcher) attemptDeliver(hook models.Webhook, body []byte) deliveryResult {
	// Re-check the workspace before every attempt, retries included: the
	// hook list may predate a deletion (BUG-3340). A lookup error defers the
	// delivery: nothing is sent, the event stays owed, and the endpoint is
	// not charged with a failure it did not cause.
	live, err := d.store.WorkspaceLive(hook.WorkspaceID)
	if err != nil {
		slog.Error("webhook workspace liveness check failed", "webhook_id", hook.ID, "error", err)
		return deliveryDeferred
	}
	if !live {
		return deliverySuppressed
	}

	// Defense in depth: re-validate URL before making the request. An
	// SSRF block is permanent — retrying won't make the target public. A
	// failed lookup is not a block (BUG-3661): a DNS timeout or SERVFAIL
	// used to end the endpoint's part in the event for good. It is
	// transient, and the lookup is bound to the attempt's timeout.
	// One deadline covers the whole attempt, the lookup above included:
	// the lookup used to get its own deliveryTimeout before the
	// request got another.
	attemptCtx, attemptCancel := context.WithTimeout(context.Background(), deliveryTimeout)
	defer attemptCancel()
	if !d.SkipSSRF {
		err := ValidateWebhookURLContext(attemptCtx, hook.URL)
		if err != nil && IsResolveError(err) {
			slog.Warn("webhook hostname did not resolve; will retry", "webhook_id", hook.ID, "error_type", logging.ErrorType(err))
			return deliveryTransient
		}
		if err != nil {
			slog.Warn("blocked webhook delivery", "webhook_id", hook.ID, "error_type", logging.ErrorType(err))
			return deliveryPermanent
		}
	}

	// The check above runs once per attempt, but net/http can send more
	// than once inside a single Do: it re-dials and replays the body after a
	// reused connection fails with nothing written, and a deletion can land
	// during dial or TLS setup. GotConn fires for every connection the
	// request is about to be written on, after any TLS handshake and before
	// the request is written, so re-checking there, closing the connection
	// and cancelling closes those windows. A request already being written
	// at the instant of a deletion cannot be recalled; that is the
	// irreducible window.
	ctx, cancel := context.WithCancel(context.WithValue(attemptCtx, webhookWorkspaceKey{}, hook.WorkspaceID))
	defer cancel()
	var connGone, connUnknown atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			live, err := d.store.WorkspaceLive(hook.WorkspaceID)
			if err == nil && live {
				return
			}
			if err != nil {
				connUnknown.Store(true)
			} else {
				connGone.Store(true)
			}
			// Cancelling alone is not a write barrier: HTTP/1 queues the
			// request before it checks the context, so its writer can still
			// send the whole request. Closing the connection is:
			// no byte can be written to it. The cancel then stops any
			// transport-internal retry on a fresh connection.
			if info.Conn != nil {
				_ = info.Conn.Close()
			}
			cancel()
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hook.URL, bytes.NewReader(body))
	if err != nil {
		// A malformed URL/method won't fix itself on retry.
		slog.Error("failed to create webhook request", "webhook_id", hook.ID, "error_type", logging.ErrorType(err))
		return deliveryPermanent
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Pad-Webhook/1.0")

	if hook.Secret != "" {
		sig := computeHMAC(body, []byte(hook.Secret))
		req.Header.Set("X-Pad-Signature", sig)
	}

	resp, err := d.client.Do(req)
	// The connection check decides the outcome whether or not Do errored:
	// net/http can still return an already-buffered response after the close
	// and cancel, and that must not count as a delivery.
	if connGone.Load() || connUnknown.Load() {
		if resp != nil {
			resp.Body.Close()
		}
		if connGone.Load() {
			return deliverySuppressed
		}
		slog.Error("webhook workspace liveness unknown mid-delivery", "webhook_id", hook.ID, "error_type", logging.ErrorType(err))
		return deliveryDeferred
	}
	if err != nil {
		// A blocked/looping redirect is permanent — the SSRF guard won't
		// relent on retry, so don't waste attempts on it.
		if errors.Is(err, errWorkspaceGone) {
			return deliverySuppressed
		}
		if errors.Is(err, errWorkspaceUnknown) {
			slog.Error("webhook workspace liveness unknown at a redirect", "webhook_id", hook.ID, "error_type", logging.ErrorType(err))
			return deliveryDeferred
		}
		if errors.Is(err, errRedirectRejected) {
			slog.Warn("blocked webhook redirect", "webhook_id", hook.ID, "error_type", logging.ErrorType(err))
			return deliveryPermanent
		}
		if errors.Is(err, errDialBlocked) {
			slog.Warn("blocked webhook dial", "webhook_id", hook.ID, "error_type", logging.ErrorType(err))
			return deliveryPermanent
		}
		// Network error / timeout — transient, worth retrying.
		slog.Error("webhook delivery failed", "webhook_id", hook.ID, "error_type", logging.ErrorType(err))
		return deliveryTransient
	}
	resp.Body.Close()

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return deliverySuccess
	case RetryableStatus(resp.StatusCode):
		// Server error, or the receiver asked us to come back later —
		// transient, worth retrying.
		slog.Warn("webhook retryable response", "status", resp.StatusCode, "webhook_id", hook.ID)
		return deliveryTransient
	default:
		// 4xx and any other non-2xx (3xx with no followable Location, 1xx)
		// — permanent; retrying won't change an unacceptable request.
		slog.Warn("webhook non-2xx response", "status", resp.StatusCode, "webhook_id", hook.ID)
		return deliveryPermanent
	}
}

// RetryableStatus reports whether a receiver's HTTP status means "try again
// later" rather than "this request is unacceptable": any 5xx, and the three
// 4xx codes that say so (TASK-3409): 408 Request Timeout,
// 425 Too Early and 429 Too Many Requests. Every other non-2xx is permanent.
// Before this, all of 4xx was permanent, which an event-level retry mostly
// hid; once a permanent outcome ends an endpoint's part in an event, a
// receiver that rate-limits us would lose the event for good. Shared by the
// owner and app delivery paths so the two cannot disagree. Retry-After is
// not honoured; the existing backoff schedule applies.
func RetryableStatus(code int) bool {
	switch {
	case code >= 500 && code < 600:
		return true
	case code == 408, code == 425, code == 429:
		return true
	}
	return false
}

// matchesEvent checks whether a webhook's event filter includes the given
// event name, or the wildcard "*". The filter is a JSON array. SQLite rows
// written before the create endpoint normalized its input can also hold the
// comma-separated list as it was sent, so that form is read too (BUG-5591).
// A malformed array or a filter that names nothing matches no event.
func matchesEvent(filter, event string) bool {
	var eventList []string
	if err := json.Unmarshal([]byte(filter), &eventList); err != nil {
		if strings.HasPrefix(strings.TrimSpace(filter), "[") {
			return false
		}
		eventList = strings.Split(filter, ",")
	}
	for _, e := range eventList {
		if e = strings.TrimSpace(e); e == "" {
			continue
		}
		if e == "*" || e == event {
			return true
		}
	}
	return false
}

// computeHMAC returns the hex-encoded HMAC-SHA256 of the body using the secret.
func computeHMAC(body, secret []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}
