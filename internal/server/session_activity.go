package server

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/redis/go-redis/v9"
)

const sessionActivityTTL = 30 * time.Minute

func activityTTL(lease string) time.Duration {
	if lease == "short" {
		return 5 * time.Minute
	}
	return sessionActivityTTL
}

const reorderSlack = 7 * time.Second

// Two reports from one worker can only race while both are in flight, so their
// at values can be separated by at most the report bound plus spawn and
// scheduling slack. Any larger gap must be a clock step.
const reorderWindow = models.SessionActivityReportBound + reorderSlack

// ActivityRecord is the latest unexpired report, timestamped on server receipt.
type ActivityRecord struct {
	Busy  bool      `json:"busy"`
	At    time.Time `json:"at"`
	Lease string    `json:"lease,omitempty"`
}

type sessionActivityKey struct{ userID, workerID string }
type sessionActivity struct {
	ActivityRecord
	ClientAt *sessionActivityTimestamp `json:"client_at,omitempty"`
}

// Separate seconds and nanoseconds remain exact in Lua's numeric type, unlike
// UnixNano. A nil timestamp represents an older client without ordering data.
type sessionActivityTimestamp struct {
	Seconds int64 `json:"seconds"`
	Nanos   int   `json:"nanos"`
}

func activityTimestamp(at *time.Time) *sessionActivityTimestamp {
	if at == nil {
		return nil
	}
	return &sessionActivityTimestamp{Seconds: at.Unix(), Nanos: at.Nanosecond()}
}

func (at *sessionActivityTimestamp) before(other *sessionActivityTimestamp) bool {
	return at.Seconds < other.Seconds || (at.Seconds == other.Seconds && at.Nanos < other.Nanos)
}

func presenceNow(now func() time.Time) time.Time {
	if now != nil {
		return now()
	}
	return time.Now()
}

func (p *MemorySessionPresence) SetActivity(userID, workerID string, busy bool, at time.Time, clientAt *time.Time, lease string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := presenceNow(p.now)
	// Prune on writes too, so workers that never reconnect leave no permanent entry.
	for key, record := range p.activity {
		if !now.Before(record.At.Add(activityTTL(record.Lease))) {
			delete(p.activity, key)
		}
	}
	if p.activity == nil {
		p.activity = make(map[sessionActivityKey]sessionActivity)
	}
	key := sessionActivityKey{userID, workerID}
	timestamp := activityTimestamp(clientAt)
	if previous := p.activity[key].ClientAt; timestamp != nil && previous != nil && timestamp.before(previous) {
		previousAt := time.Unix(previous.Seconds, int64(previous.Nanos))
		if previousAt.Sub(*clientAt) <= reorderWindow {
			return nil
		}
	}
	if !now.Before(at.Add(activityTTL(lease))) {
		delete(p.activity, key)
		return nil
	}
	p.activity[key] = sessionActivity{ActivityRecord: ActivityRecord{Busy: busy, At: at, Lease: lease}, ClientAt: timestamp}
	return nil
}

func (p *MemorySessionPresence) WorkerActivity(userID string, workerIDs []string) (map[string]ActivityRecord, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	records := make(map[string]ActivityRecord, len(workerIDs))
	now := presenceNow(p.now)
	for _, workerID := range workerIDs {
		if workerID == "" {
			continue
		}
		key := sessionActivityKey{userID, workerID}
		record, ok := p.activity[key]
		if !ok {
			continue
		}
		if !now.Before(record.At.Add(activityTTL(record.Lease))) {
			delete(p.activity, key)
			continue
		}
		records[workerID] = record.ActivityRecord
	}
	return records, nil
}

func (p *RedisSessionPresence) activityKey(userID, workerID string) string {
	return p.keys.Name("activity:" + userID + ":" + workerID)
}

// Comparison and expiry changes must share one atomic operation: detached
// reports can reach different server instances in the opposite order.
var sessionActivityWriteScript = redis.NewScript(`
local previous = redis.pcall('GET', KEYS[1])
local incoming = cjson.decode(ARGV[1])
if type(previous) == 'string' and incoming.client_at then
  local ok, record = pcall(cjson.decode, previous)
  if ok and type(record) == 'table' and type(record.client_at) == 'table' then
    local old = record.client_at
    local new = incoming.client_at
    -- Corrupt stored timestamps carry no ordering information.
    if type(old.seconds) == 'number' and type(old.nanos) == 'number'
        and old.seconds % 1 == 0 and old.nanos % 1 == 0
        and old.nanos >= 0 and old.nanos < 1000000000 then
      if old.seconds > new.seconds or (old.seconds == new.seconds and old.nanos > new.nanos) then
        local seconds = old.seconds - new.seconds
        local window = tonumber(ARGV[3])
        if seconds < window or (seconds == window and old.nanos <= new.nanos) then
          return 0
        end
      end
    end
  end
end
if tonumber(ARGV[2]) <= 0 then
  return redis.call('DEL', KEYS[1])
end
redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
return 1
`)

func (p *RedisSessionPresence) SetActivity(userID, workerID string, busy bool, at time.Time, clientAt *time.Time, lease string) error {
	ctx, cancel := context.WithTimeout(context.Background(), p.timeout())
	defer cancel()
	key := p.activityKey(userID, workerID)
	ttl := at.Add(activityTTL(lease)).Sub(presenceNow(p.now))
	payload, err := json.Marshal(sessionActivity{ActivityRecord: ActivityRecord{Busy: busy, At: at, Lease: lease}, ClientAt: activityTimestamp(clientAt)})
	if err != nil {
		return err
	}
	// Separate from session JSON: renewLoop replays the connection's frozen payload.
	return sessionActivityWriteScript.Run(ctx, p.client, []string{key}, payload, ttl.Milliseconds(), int64(reorderWindow/time.Second)).Err()
}

func (p *RedisSessionPresence) WorkerActivity(userID string, workerIDs []string) (map[string]ActivityRecord, error) {
	records := make(map[string]ActivityRecord, len(workerIDs))
	seen := make(map[string]bool, len(workerIDs))
	workers := make([]string, 0, len(workerIDs))
	keys := make([]string, 0, len(workerIDs))
	for _, workerID := range workerIDs {
		if workerID == "" {
			continue
		}
		if seen[workerID] {
			continue
		}
		seen[workerID] = true
		workers = append(workers, workerID)
		keys = append(keys, p.activityKey(userID, workerID))
	}
	if len(keys) == 0 {
		return records, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), p.timeout())
	defer cancel()
	values, err := p.client.MGet(ctx, keys...).Result()
	if err != nil {
		return records, err
	}
	now := presenceNow(p.now)
	var decodeErr error
	for i, value := range values {
		if value == nil {
			continue
		}
		payload, ok := value.(string)
		if !ok {
			if decodeErr == nil {
				decodeErr = fmt.Errorf("session activity: unexpected payload type %T", value)
			}
			continue
		}
		var record sessionActivity
		if err := json.Unmarshal([]byte(payload), &record); err != nil {
			if decodeErr == nil {
				decodeErr = err
			}
			continue
		}
		if now.Before(record.At.Add(activityTTL(record.Lease))) {
			records[workers[i]] = record.ActivityRecord
		}
	}
	return records, decodeErr
}

func busyWorkers(records map[string]ActivityRecord, err error) (map[string]bool, error) {
	busy := make(map[string]bool, len(records))
	for worker, record := range records {
		busy[worker] = record.Busy
	}
	return busy, err
}

func (p *MemorySessionPresence) BusyWorkers(userID string, workers []string) (map[string]bool, error) {
	return busyWorkers(p.WorkerActivity(userID, workers))
}

func (p *RedisSessionPresence) BusyWorkers(userID string, workers []string) (map[string]bool, error) {
	return busyWorkers(p.WorkerActivity(userID, workers))
}
