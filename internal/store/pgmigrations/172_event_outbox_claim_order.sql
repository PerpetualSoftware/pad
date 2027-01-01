-- The outbox claim takes pending events by attempts, then age, so retries wait
-- behind new events (BUG-5603). Without this index the claim reads the size of
-- every pending payload before it can sort, which detoasts each one.
CREATE INDEX IF NOT EXISTS idx_event_outbox_claim_order
    ON event_outbox(attempts, occurred_at, id)
    WHERE dispatched_at IS NULL;
