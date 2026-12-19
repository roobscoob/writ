package store

// migrations run in order; the database's user_version counts how many have
// been applied. Append, never edit.
var migrations = []string{
	`
CREATE TABLE agents (
	id         INTEGER PRIMARY KEY,
	name       TEXT    NOT NULL UNIQUE,
	token_hash BLOB    NOT NULL UNIQUE,
	created_at INTEGER NOT NULL,
	revoked_at INTEGER
);

-- An approver is a device that holds a CA key: the phone, or the writ CLI.
CREATE TABLE approvers (
	id         INTEGER PRIMARY KEY,
	name       TEXT    NOT NULL UNIQUE,
	ca_key     TEXT    NOT NULL,
	token_hash BLOB    NOT NULL UNIQUE,
	push_token TEXT,
	created_at INTEGER NOT NULL,
	revoked_at INTEGER
);

CREATE TABLE pairing_codes (
	code_hash  BLOB    PRIMARY KEY,
	name       TEXT    NOT NULL,
	expires_at INTEGER NOT NULL
);

CREATE TABLE machines (
	name         TEXT    PRIMARY KEY,
	address      TEXT    NOT NULL,
	port         INTEGER NOT NULL,
	host_key     TEXT,
	created_at   INTEGER NOT NULL,
	last_seen_at INTEGER
);

-- A grant starts as an agent's request. status is what was decided:
-- pending, approved, denied or revoked. Whether an approved grant has expired
-- is worked out from expires_at, not stored.
CREATE TABLE grants (
	serial               INTEGER PRIMARY KEY AUTOINCREMENT,
	id                   TEXT    NOT NULL UNIQUE,
	agent_id             INTEGER NOT NULL REFERENCES agents(id),
	name                 TEXT    NOT NULL,
	reason               TEXT    NOT NULL,
	public_key           TEXT    NOT NULL,
	requested_machines   TEXT    NOT NULL, -- JSON array
	requested_expires_at INTEGER NOT NULL,
	created_at           INTEGER NOT NULL,
	status               TEXT    NOT NULL DEFAULT 'pending',
	decided_at           INTEGER,
	approver_id          INTEGER REFERENCES approvers(id),
	deny_reason          TEXT,
	certificate          TEXT,
	machines             TEXT,             -- JSON array, as signed
	valid_after          INTEGER,
	expires_at           INTEGER,          -- as signed
	revoked_at           INTEGER,
	revoked_by           INTEGER REFERENCES approvers(id),
	revoke_reason        TEXT
);
CREATE INDEX grants_agent ON grants(agent_id, status);
`,
	`
-- Each machine's outpost authenticates with its own token.
ALTER TABLE machines ADD COLUMN token_hash BLOB;
CREATE UNIQUE INDEX machines_token ON machines(token_hash);

-- A session is one SSH session channel on an outpost. Times are unix
-- milliseconds.
CREATE TABLE sessions (
	id          TEXT    PRIMARY KEY,
	grant_id    TEXT    NOT NULL REFERENCES grants(id),
	machine     TEXT    NOT NULL,
	client_addr TEXT    NOT NULL,
	command     TEXT,
	subsystem   TEXT,
	started_at  INTEGER NOT NULL,
	ended_at    INTEGER,
	exit_status INTEGER,
	end_reason  TEXT
);
CREATE INDEX sessions_grant ON sessions(grant_id, started_at);

-- What passed through a session, in order. Rows are only ever added; a
-- retried batch is ignored by its (session, seq).
CREATE TABLE events (
	session_id TEXT    NOT NULL REFERENCES sessions(id),
	seq        INTEGER NOT NULL,
	t          INTEGER NOT NULL,
	kind       TEXT    NOT NULL,
	data       BLOB    NOT NULL,
	PRIMARY KEY (session_id, seq)
) WITHOUT ROWID;
`,
}
