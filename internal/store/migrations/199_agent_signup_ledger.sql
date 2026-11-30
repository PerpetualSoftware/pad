-- The ledger records one row per agent signup for the signup throttles.
-- A claim or account delete does not remove it; rows are pruned after
-- agentSignupLedgerRetention. It holds the network prefix and time only,
-- no user id.
CREATE TABLE agent_signup_ledger (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    signup_net TEXT NOT NULL,
    created_at TEXT NOT NULL
);
CREATE INDEX idx_agent_signup_ledger_net_created ON agent_signup_ledger(signup_net, created_at);
CREATE INDEX idx_agent_signup_ledger_created ON agent_signup_ledger(created_at);

INSERT INTO agent_signup_ledger (signup_net, created_at) SELECT signup_net, created_at FROM agent_signups;
