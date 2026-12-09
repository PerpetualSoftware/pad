-- Migration 161 (Postgres): chat delivery receipts (TASK-4317, DOC-5087 section 2).
-- Postgres counterpart to migrations/206_conversation_message_receipts.sql.
--
-- One row per (message, receiving agent, receiving session): the monitor of an
-- armed session names the seqs it actually printed when it acknowledges, and
-- the server records them here. received_at is server time, when Pad recorded
-- the acknowledgement, never a claim the agent read or acted on the message.
-- receiver_session is the X-Pad-Worker id when it is valid, else the empty
-- string, so sessions without a worker id collapse to one and any count is a
-- lower bound. The first acknowledgement wins (ON CONFLICT DO NOTHING) and a
-- message holds at most 16 rows, enforced by the writer. The FK cascades with
-- the message row, so the conversation and account deletes remove receipts.

CREATE TABLE IF NOT EXISTS conversation_message_receipts (
    conversation_id    TEXT NOT NULL,
    seq                BIGINT NOT NULL CHECK (seq >= 1),
    receiver_agent_key TEXT NOT NULL,
    receiver_session   TEXT NOT NULL DEFAULT '',
    received_at        TEXT NOT NULL,
    PRIMARY KEY (conversation_id, seq, receiver_agent_key, receiver_session),
    FOREIGN KEY (conversation_id, seq) REFERENCES conversation_messages(conversation_id, seq) ON DELETE CASCADE
);
