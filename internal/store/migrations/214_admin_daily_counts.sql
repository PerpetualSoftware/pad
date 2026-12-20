-- Daily aggregate counters for admin analytics.
CREATE TABLE IF NOT EXISTS admin_daily_counts (
    day    TEXT NOT NULL,
    metric TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    count  INTEGER NOT NULL,
    PRIMARY KEY (day, metric, reason)
);

CREATE INDEX IF NOT EXISTS idx_users_last_active_at ON users(last_active_at);

-- Backfill historical agent signup lifecycle counts from retained activities.
INSERT INTO admin_daily_counts (day, metric, reason, count)
SELECT SUBSTR(created_at, 1, 10), 'agent_signup', '', COUNT(*)
FROM activities
WHERE action = 'register'
  AND CASE WHEN json_valid(metadata) THEN json_extract(metadata, '$.method') END = 'agent'
GROUP BY SUBSTR(created_at, 1, 10)
ON CONFLICT (day, metric, reason) DO NOTHING;

INSERT INTO admin_daily_counts (day, metric, reason, count)
SELECT SUBSTR(created_at, 1, 10), 'agent_claimed', '', COUNT(*)
FROM activities
WHERE action = 'agent_signup_claimed'
GROUP BY SUBSTR(created_at, 1, 10)
ON CONFLICT (day, metric, reason) DO NOTHING;

INSERT INTO admin_daily_counts (day, metric, reason, count)
SELECT SUBSTR(created_at, 1, 10), 'agent_expired', '', COUNT(*)
FROM activities
WHERE action = 'agent_signup_expired'
GROUP BY SUBSTR(created_at, 1, 10)
ON CONFLICT (day, metric, reason) DO NOTHING;
