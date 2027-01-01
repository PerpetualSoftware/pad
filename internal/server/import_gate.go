package server

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

const (
	// Each process has its own pool. Four imports leave 21 of its 25
	// Postgres connections for ordinary requests. Two per owner keeps
	// one account from taking every import slot.
	maxConcurrentImports         = 4
	maxConcurrentImportsPerOwner = 2
	// Waiting pauses reads from a bundle upload. Stay well under the
	// web client's 60-second stall timeout (IMPORT_STALL_MS in importUpload.ts).
	importSlotWait = 10 * time.Second

	importBusyCode       = "import_busy"
	importBusyRetryAfter = "30"
)

var errImportBusy = errors.New("This server is already running as many workspace imports as it can. Nothing was created; try again in a minute.")

// importGate limits concurrent workspace import transactions, in total and per
// owner (TASK-4431). Waiters are not queued in order: each release wakes them all.
type importGate struct {
	limit, perOwner int
	wait            time.Duration

	mu      sync.Mutex
	running int
	byOwner map[string]int
	changed chan struct{}
}

func newImportGate(limit, perOwner int, wait time.Duration) *importGate {
	return &importGate{
		limit: limit, perOwner: perOwner, wait: wait,
		byOwner: make(map[string]int),
		changed: make(chan struct{}),
	}
}

// acquire waits up to g.wait for a slot and returns errImportBusy when none
// opens or ctx ends first. The returned release is idempotent.
func (g *importGate) acquire(ctx context.Context, ownerID string) (release func(), err error) {
	if g == nil {
		return func() {}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, g.wait)
	defer cancel()
	for {
		g.mu.Lock()
		if ctx.Err() != nil {
			g.mu.Unlock()
			return nil, errImportBusy
		}
		if g.running < g.limit && g.byOwner[ownerID] < g.perOwner {
			g.running++
			g.byOwner[ownerID]++
			g.mu.Unlock()
			return sync.OnceFunc(func() { g.release(ownerID) }), nil
		}
		changed := g.changed
		g.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, errImportBusy
		}
	}
}

func (g *importGate) release(ownerID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.running--
	g.byOwner[ownerID]--
	if g.byOwner[ownerID] == 0 {
		delete(g.byOwner, ownerID)
	}
	close(g.changed)
	g.changed = make(chan struct{})
}

// importWorkspace is the one way this package reaches the store's import, so
// both body shapes of POST /workspaces/import share the gate. The slot covers
// the transaction only, never the upload or the attachment restore.
func (s *Server) importWorkspace(ctx context.Context, data *models.WorkspaceExport, newName string, mint workspaceMintAuth, opts ...store.MintOption) (*models.Workspace, store.ImportReport, error) {
	release, err := s.importGate.acquire(ctx, mint.OwnerID)
	if err != nil {
		return nil, store.ImportReport{}, err
	}
	defer release()

	// Only the wait uses the request context. If the client disconnects
	// after uploading, the transaction must finish so the client can find
	// the result through GET /workspaces/import-status.
	return s.store.ImportWorkspaceWithReport(data, newName, mint.OwnerID, mint.Source, append(opts, s.planLimitMintOpts(mint.OwnerID)...)...)
}
