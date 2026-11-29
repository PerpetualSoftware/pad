package server

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

const startStateTTL = 24 * time.Hour
const maxStartEntries = 10000

type sessionStartKey struct{ user, worker, workspace, offer string }
type sessionStartEntry struct {
	playbook string
	seen     time.Time
}

// startEntry holds the mutex across lookup, TTL refresh and optional write.
// Both run state and per-playbook offer claims share the bounded cache.
func (p *MemorySessionPresence) startEntry(key sessionStartKey, playbook string, write, claim bool) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := presenceNow(p.now)
	e, exists := p.starts[key]
	if exists && !now.Before(e.seen.Add(startStateTTL)) {
		delete(p.starts, key)
		exists = false
	}
	if exists {
		previous := e.playbook
		e.seen = now
		if write && !claim {
			e.playbook = playbook
		}
		p.starts[key] = e
		return previous, false
	}
	if !write {
		return "", false
	}
	if p.starts == nil {
		p.starts = make(map[sessionStartKey]sessionStartEntry)
	}
	if len(p.starts) >= maxStartEntries {
		var oldest sessionStartKey
		var seen time.Time
		for k, v := range p.starts {
			if seen.IsZero() || v.seen.Before(seen) {
				oldest = k
				seen = v.seen
			}
		}
		delete(p.starts, oldest)
	}
	p.starts[key] = sessionStartEntry{playbook: playbook, seen: now}
	return "", true
}
func (p *MemorySessionPresence) StartState(userID, workerID, workspaceID string) (string, error) {
	v, _ := p.startEntry(sessionStartKey{user: userID, worker: workerID, workspace: workspaceID}, "", false, false)
	return v, nil
}
func (p *MemorySessionPresence) MarkStart(userID, workerID, workspaceID, playbookID string) error {
	p.startEntry(sessionStartKey{user: userID, worker: workerID, workspace: workspaceID}, playbookID, true, false)
	return nil
}
func (p *MemorySessionPresence) ClaimStartOffer(userID, workerID, workspaceID, playbookID string) (bool, error) {
	_, ok := p.startEntry(sessionStartKey{user: userID, worker: workerID, workspace: workspaceID, offer: playbookID}, playbookID, true, true)
	return ok, nil
}

func (p *RedisSessionPresence) startKey(userID, workerID, workspaceID string) string {
	return p.keys.Name("start:" + userID + ":" + workerID + ":" + workspaceID)
}
func (p *RedisSessionPresence) StartState(userID, workerID, workspaceID string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), p.timeout())
	defer cancel()
	v, err := p.client.GetEx(ctx, p.startKey(userID, workerID, workspaceID), startStateTTL).Result()
	if errors.Is(err, redis.Nil) {
		return "", nil
	}
	return v, err
}
func (p *RedisSessionPresence) MarkStart(userID, workerID, workspaceID, playbookID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), p.timeout())
	defer cancel()
	return p.client.Set(ctx, p.startKey(userID, workerID, workspaceID), playbookID, startStateTTL).Err()
}

// Refresh a previous claim in the same operation, so an expiry between the
// failed NX and the refresh cannot permit two callers to win.
var claimStartOfferScript = redis.NewScript(`
local first = redis.call('SET', KEYS[1], '1', 'NX', 'EX', ARGV[1])
if first then return 1 end
redis.call('EXPIRE', KEYS[1], ARGV[1])
return 0
`)

func (p *RedisSessionPresence) ClaimStartOffer(userID, workerID, workspaceID, playbookID string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), p.timeout())
	defer cancel()
	n, err := claimStartOfferScript.Run(ctx, p.client, []string{p.startKey(userID, workerID, workspaceID) + ":offer:" + playbookID}, int64(startStateTTL/time.Second)).Int()
	return n == 1, err
}
