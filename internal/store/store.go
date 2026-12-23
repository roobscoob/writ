// Package store keeps writ's state in SQLite: agents and approvers and their
// tokens, the machines, and every grant ever requested.
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var (
	ErrNotFound = errors.New("not found")
	// ErrConflict means the row exists but isn't in a state the change
	// applies to, such as approving a grant that was already denied.
	ErrConflict = errors.New("conflict")
)

type Store struct {
	db  *sql.DB
	now func() time.Time
}

// Open opens (creating if need be) the database at path and brings its schema
// up to date.
func Open(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, now: time.Now}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrating %s: %w", path, err)
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	for i := version; i < len(migrations); i++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func hashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

func unix(t time.Time) int64 { return t.Unix() }

func fromUnix(n sql.NullInt64) time.Time {
	if !n.Valid {
		return time.Time{}
	}
	return time.Unix(n.Int64, 0)
}

// --- agents ---

type Agent struct {
	ID        int64
	Name      string
	CreatedAt time.Time
	RevokedAt time.Time
}

// CreateAgent adds an agent and returns the bearer token it calls the MCP
// server with. Only the token's hash is kept.
func (s *Store) CreateAgent(ctx context.Context, name string) (Agent, string, error) {
	token := "writ_agent_" + rand.Text()
	now := s.now()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO agents (name, token_hash, created_at) VALUES (?, ?, ?)`,
		name, hashToken(token), unix(now))
	if err != nil {
		return Agent{}, "", err
	}
	id, _ := res.LastInsertId()
	return Agent{ID: id, Name: name, CreatedAt: now}, token, nil
}

// AgentByToken finds the unrevoked agent a token belongs to.
func (s *Store) AgentByToken(ctx context.Context, token string) (Agent, error) {
	var a Agent
	var created int64
	err := s.db.QueryRowContext(ctx,
		`SELECT id, name, created_at FROM agents WHERE token_hash = ? AND revoked_at IS NULL`,
		hashToken(token)).Scan(&a.ID, &a.Name, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return Agent{}, ErrNotFound
	}
	a.CreatedAt = time.Unix(created, 0)
	return a, err
}

func (s *Store) ListAgents(ctx context.Context) ([]Agent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, created_at, revoked_at FROM agents ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Agent
	for rows.Next() {
		var a Agent
		var created int64
		var revoked sql.NullInt64
		if err := rows.Scan(&a.ID, &a.Name, &created, &revoked); err != nil {
			return nil, err
		}
		a.CreatedAt, a.RevokedAt = time.Unix(created, 0), fromUnix(revoked)
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) RevokeAgent(ctx context.Context, name string) error {
	return s.expectOne(s.db.ExecContext(ctx,
		`UPDATE agents SET revoked_at = ? WHERE name = ? AND revoked_at IS NULL`, unix(s.now()), name))
}

// --- approvers ---

type Approver struct {
	ID        int64
	Name      string
	CAKey     string // authorized_keys form
	PushToken string
	CreatedAt time.Time
	RevokedAt time.Time
}

// approverNameFree returns ErrConflict if an approver called name is paired
// and not revoked.
func approverNameFree(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, name string) error {
	var n int
	if err := q.QueryRowContext(ctx,
		`SELECT count(*) FROM approvers WHERE name = ? AND revoked_at IS NULL`, name).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("%w: approver %q is already paired; revoke it first, or use another name", ErrConflict, name)
	}
	return nil
}

// CreatePairingCode makes a one-time code that lets a device register as the
// approver called name.
func (s *Store) CreatePairingCode(ctx context.Context, name string, ttl time.Duration) (string, error) {
	if err := approverNameFree(ctx, s.db, name); err != nil {
		return "", err
	}
	raw := rand.Text()[:8]
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO pairing_codes (code_hash, name, expires_at) VALUES (?, ?, ?)`,
		hashToken(raw), name, unix(s.now().Add(ttl)))
	if err != nil {
		return "", err
	}
	return raw[:4] + "-" + raw[4:], nil
}

func normalizeCode(code string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(code))
}

// Pair spends a pairing code, registering an approver with caKey, and returns
// the approver and its bearer token. A revoked approver's name can be used
// again: the old one is renamed, since the grants it decided still point to
// it.
func (s *Store) Pair(ctx context.Context, code, caKey, pushToken string) (Approver, string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Approver{}, "", err
	}
	defer tx.Rollback()

	now := s.now()
	var name string
	err = tx.QueryRowContext(ctx,
		`DELETE FROM pairing_codes WHERE code_hash = ? AND expires_at > ? RETURNING name`,
		hashToken(normalizeCode(code)), unix(now)).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return Approver{}, "", ErrNotFound
	}
	if err != nil {
		return Approver{}, "", err
	}
	if err := approverNameFree(ctx, tx, name); err != nil {
		return Approver{}, "", err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE approvers SET name = name || ' (revoked #' || id || ')' WHERE name = ?`, name); err != nil {
		return Approver{}, "", err
	}
	token := "writ_approver_" + rand.Text()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO approvers (name, ca_key, token_hash, push_token, created_at) VALUES (?, ?, ?, ?, ?)`,
		name, caKey, hashToken(token), sql.NullString{String: pushToken, Valid: pushToken != ""}, unix(now))
	if err != nil {
		return Approver{}, "", err
	}
	id, _ := res.LastInsertId()
	if err := tx.Commit(); err != nil {
		return Approver{}, "", err
	}
	return Approver{ID: id, Name: name, CAKey: caKey, PushToken: pushToken, CreatedAt: now}, token, nil
}

const approverColumns = `id, name, ca_key, push_token, created_at, revoked_at`

func scanApprover(row interface{ Scan(...any) error }) (Approver, error) {
	var a Approver
	var push sql.NullString
	var created int64
	var revoked sql.NullInt64
	err := row.Scan(&a.ID, &a.Name, &a.CAKey, &push, &created, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return Approver{}, ErrNotFound
	}
	a.PushToken, a.CreatedAt, a.RevokedAt = push.String, time.Unix(created, 0), fromUnix(revoked)
	return a, err
}

// ApproverByToken finds the unrevoked approver a token belongs to.
func (s *Store) ApproverByToken(ctx context.Context, token string) (Approver, error) {
	return scanApprover(s.db.QueryRowContext(ctx,
		`SELECT `+approverColumns+` FROM approvers WHERE token_hash = ? AND revoked_at IS NULL`, hashToken(token)))
}

func (s *Store) ListApprovers(ctx context.Context) ([]Approver, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+approverColumns+` FROM approvers ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Approver
	for rows.Next() {
		a, err := scanApprover(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) RevokeApprover(ctx context.Context, name string) error {
	return s.expectOne(s.db.ExecContext(ctx,
		`UPDATE approvers SET revoked_at = ? WHERE name = ? AND revoked_at IS NULL`, unix(s.now()), name))
}

func (s *Store) SetPushToken(ctx context.Context, approverID int64, token string) error {
	return s.expectOne(s.db.ExecContext(ctx,
		`UPDATE approvers SET push_token = ? WHERE id = ?`, token, approverID))
}

// --- machines ---

type Machine struct {
	Name     string
	Address  string
	Port     int
	HostKey  string // authorized_keys form; empty until the outpost enrolls
	DialAddr string // host:port the server can reach the outpost at; may be empty
	// Description says what the machine is and what its owner calls it
	// ("my desktop"), so agents can tell which one is meant.
	Description string
	CreatedAt   time.Time
	LastSeenAt  time.Time
}

// Dial is where to connect to the machine's outpost: what it reported, else
// its address and port.
func (m Machine) Dial() string {
	if m.DialAddr != "" {
		return m.DialAddr
	}
	return net.JoinHostPort(m.Address, strconv.Itoa(m.Port))
}

// PutMachine adds a machine or updates its address, port and host key.
func (s *Store) PutMachine(ctx context.Context, m Machine) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO machines (name, address, port, host_key, created_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (name) DO UPDATE SET address = excluded.address, port = excluded.port,
			host_key = coalesce(excluded.host_key, host_key)`,
		m.Name, m.Address, m.Port, sql.NullString{String: m.HostKey, Valid: m.HostKey != ""}, unix(s.now()))
	return err
}

const machineColumns = `name, address, port, host_key, dial_addr, description, created_at, last_seen_at`

func scanMachine(row interface{ Scan(...any) error }) (Machine, error) {
	var m Machine
	var hostKey, dial, desc sql.NullString
	var created int64
	var seen sql.NullInt64
	err := row.Scan(&m.Name, &m.Address, &m.Port, &hostKey, &dial, &desc, &created, &seen)
	if errors.Is(err, sql.ErrNoRows) {
		return Machine{}, ErrNotFound
	}
	m.HostKey, m.DialAddr, m.Description = hostKey.String, dial.String, desc.String
	m.CreatedAt, m.LastSeenAt = time.Unix(created, 0), fromUnix(seen)
	return m, err
}

func (s *Store) ListMachines(ctx context.Context) ([]Machine, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+machineColumns+` FROM machines ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Machine
	for rows.Next() {
		m, err := scanMachine(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) Machine(ctx context.Context, name string) (Machine, error) {
	return scanMachine(s.db.QueryRowContext(ctx, `SELECT `+machineColumns+` FROM machines WHERE name = ?`, name))
}

func (s *Store) SetMachineDescription(ctx context.Context, name, description string) error {
	return s.expectOne(s.db.ExecContext(ctx,
		`UPDATE machines SET description = ? WHERE name = ?`, nullString(strings.TrimSpace(description)), name))
}

func (s *Store) RemoveMachine(ctx context.Context, name string) error {
	return s.expectOne(s.db.ExecContext(ctx, `DELETE FROM machines WHERE name = ?`, name))
}

// --- grants ---

type Status string

const (
	StatusPending  Status = "pending"
	StatusApproved Status = "approved"
	StatusDenied   Status = "denied"
	StatusRevoked  Status = "revoked"
)

// State is a grant's status as of some moment: an approved grant is active
// or expired, a pending one pending or lapsed.
type State string

const (
	StatePending State = "pending"
	StateLapsed  State = "lapsed" // still pending after its requested expiry
	StateActive  State = "active"
	StateExpired State = "expired"
	StateDenied  State = "denied"
	StateRevoked State = "revoked"
)

type Grant struct {
	Serial    int64
	ID        string
	AgentID   int64
	AgentName string

	// What the agent asked for.
	Name               string
	Reason             string
	PublicKey          string // authorized_keys form
	RequestedMachines  []string
	RequestedExpiresAt time.Time
	CreatedAt          time.Time

	Status       Status
	DecidedAt    time.Time
	ApproverID   int64
	ApproverName string
	DenyReason   string

	// What the approver signed. ExpiresAt is when access ends: the lease,
	// which the agent can extend up to CertExpiresAt, the certificate's own
	// expiry.
	Certificate   string
	Machines      []string
	ValidAfter    time.Time
	ExpiresAt     time.Time
	CertExpiresAt time.Time

	RevokedAt     time.Time
	RevokedByName string
	RevokeReason  string
}

func (g Grant) State(now time.Time) State {
	switch g.Status {
	case StatusPending:
		if !now.Before(g.RequestedExpiresAt) {
			return StateLapsed
		}
		return StatePending
	case StatusApproved:
		if !now.Before(g.ExpiresAt) {
			return StateExpired
		}
		return StateActive
	}
	return State(g.Status)
}

type NewGrant struct {
	AgentID   int64
	Name      string
	Reason    string
	PublicKey string
	Machines  []string
	ExpiresAt time.Time
}

func newGrantID() string { return strings.ToLower(rand.Text()[:12]) }

func (s *Store) CreateGrant(ctx context.Context, n NewGrant) (Grant, error) {
	machines, err := json.Marshal(n.Machines)
	if err != nil {
		return Grant{}, err
	}
	id := newGrantID()
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO grants (id, agent_id, name, reason, public_key, requested_machines, requested_expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, n.AgentID, n.Name, n.Reason, n.PublicKey, string(machines), unix(n.ExpiresAt), unix(s.now()))
	if err != nil {
		return Grant{}, err
	}
	return s.Grant(ctx, id)
}

const grantQuery = `
SELECT g.serial, g.id, g.agent_id, a.name, g.name, g.reason, g.public_key,
	g.requested_machines, g.requested_expires_at, g.created_at,
	g.status, g.decided_at, g.approver_id, ap.name, g.deny_reason,
	g.certificate, g.machines, g.valid_after, g.expires_at, g.lease_until,
	g.revoked_at, rb.name, g.revoke_reason
FROM grants g
JOIN agents a ON a.id = g.agent_id
LEFT JOIN approvers ap ON ap.id = g.approver_id
LEFT JOIN approvers rb ON rb.id = g.revoked_by`

func scanGrant(row interface{ Scan(...any) error }) (Grant, error) {
	var g Grant
	var reqMachines string
	var reqExpires, created int64
	var decided, approverID, validAfter, expires, lease, revoked sql.NullInt64
	var approverName, denyReason, cert, machines, revokedBy, revokeReason sql.NullString
	err := row.Scan(&g.Serial, &g.ID, &g.AgentID, &g.AgentName, &g.Name, &g.Reason, &g.PublicKey,
		&reqMachines, &reqExpires, &created,
		&g.Status, &decided, &approverID, &approverName, &denyReason,
		&cert, &machines, &validAfter, &expires, &lease,
		&revoked, &revokedBy, &revokeReason)
	if errors.Is(err, sql.ErrNoRows) {
		return Grant{}, ErrNotFound
	}
	if err != nil {
		return Grant{}, err
	}
	if err := json.Unmarshal([]byte(reqMachines), &g.RequestedMachines); err != nil {
		return Grant{}, err
	}
	if machines.Valid {
		if err := json.Unmarshal([]byte(machines.String), &g.Machines); err != nil {
			return Grant{}, err
		}
	}
	g.RequestedExpiresAt, g.CreatedAt = time.Unix(reqExpires, 0), time.Unix(created, 0)
	g.DecidedAt, g.ApproverID, g.ApproverName, g.DenyReason = fromUnix(decided), approverID.Int64, approverName.String, denyReason.String
	g.Certificate, g.ValidAfter, g.CertExpiresAt = cert.String, fromUnix(validAfter), fromUnix(expires)
	g.ExpiresAt = g.CertExpiresAt
	if lease.Valid {
		g.ExpiresAt = time.Unix(lease.Int64, 0)
	}
	g.RevokedAt, g.RevokedByName, g.RevokeReason = fromUnix(revoked), revokedBy.String, revokeReason.String
	return g, nil
}

func (s *Store) Grant(ctx context.Context, id string) (Grant, error) {
	return scanGrant(s.db.QueryRowContext(ctx, grantQuery+` WHERE g.id = ?`, id))
}

// ListGrants returns the most recent grants, newest first.
func (s *Store) ListGrants(ctx context.Context, limit int) ([]Grant, error) {
	rows, err := s.db.QueryContext(ctx, grantQuery+` ORDER BY g.serial DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Grant
	for rows.Next() {
		g, err := scanGrant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// CountPending counts an agent's requests still waiting on a decision.
func (s *Store) CountPending(ctx context.Context, agentID int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT count(*) FROM grants WHERE agent_id = ? AND status = 'pending' AND requested_expires_at > ?`,
		agentID, unix(s.now())).Scan(&n)
	return n, err
}

type Approval struct {
	ApproverID  int64
	Certificate string
	Machines    []string
	ValidAfter  time.Time
	ExpiresAt   time.Time // the certificate's expiry: the ceiling
	LeaseUntil  time.Time // when access ends; zero means ExpiresAt
}

// ApproveGrant records an approval of a pending grant.
func (s *Store) ApproveGrant(ctx context.Context, id string, a Approval) error {
	machines, err := json.Marshal(a.Machines)
	if err != nil {
		return err
	}
	lease := a.LeaseUntil
	if lease.IsZero() {
		lease = a.ExpiresAt
	}
	return s.changeGrant(ctx, id, StatusPending, `
		UPDATE grants SET status = 'approved', decided_at = ?, approver_id = ?, certificate = ?,
			machines = ?, valid_after = ?, expires_at = ?, lease_until = ?
		WHERE id = ? AND status = 'pending'`,
		unix(s.now()), a.ApproverID, a.Certificate, string(machines), unix(a.ValidAfter), unix(a.ExpiresAt), unix(lease), id)
}

// ErrBeyondCeiling means a lease can't move past its certificate's expiry.
var ErrBeyondCeiling = errors.New("beyond the certificate's expiry")

// ExtendGrant moves an active grant's lease to until, which must be in the
// future and no later than its certificate's expiry, and records the change.
// It returns the old lease.
func (s *Store) ExtendGrant(ctx context.Context, id string, until time.Time, reason string) (time.Time, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return time.Time{}, err
	}
	defer tx.Rollback()
	g, err := scanGrant(tx.QueryRowContext(ctx, grantQuery+` WHERE g.id = ?`, id))
	if err != nil {
		return time.Time{}, err
	}
	now := s.now()
	if st := g.State(now); st != StateActive {
		return time.Time{}, fmt.Errorf("%w: grant %s is %s", ErrConflict, id, st)
	}
	if !until.After(now) {
		return time.Time{}, fmt.Errorf("the new end must be in the future")
	}
	if until.After(g.CertExpiresAt) {
		return time.Time{}, fmt.Errorf("%w (%s)", ErrBeyondCeiling, g.CertExpiresAt.Format(time.RFC3339))
	}
	if _, err := tx.ExecContext(ctx, `UPDATE grants SET lease_until = ? WHERE id = ?`, unix(until), id); err != nil {
		return time.Time{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO grant_changes (grant_id, t, old_until, new_until, reason) VALUES (?, ?, ?, ?, ?)`,
		id, unix(now), unix(g.ExpiresAt), unix(until), reason); err != nil {
		return time.Time{}, err
	}
	return g.ExpiresAt, tx.Commit()
}

// DenyGrant records a denial of a pending grant.
func (s *Store) DenyGrant(ctx context.Context, id string, approverID int64, reason string) error {
	return s.changeGrant(ctx, id, StatusPending, `
		UPDATE grants SET status = 'denied', decided_at = ?, approver_id = ?, deny_reason = ?
		WHERE id = ? AND status = 'pending'`,
		unix(s.now()), approverID, reason, id)
}

// RevokeGrant ends an approved grant early.
func (s *Store) RevokeGrant(ctx context.Context, id string, approverID int64, reason string) error {
	return s.changeGrant(ctx, id, StatusApproved, `
		UPDATE grants SET status = 'revoked', revoked_at = ?, revoked_by = ?, revoke_reason = ?
		WHERE id = ? AND status = 'approved'`,
		unix(s.now()), approverID, reason, id)
}

func (s *Store) changeGrant(ctx context.Context, id string, from Status, query string, args ...any) error {
	err := s.expectOne(s.db.ExecContext(ctx, query, args...))
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	g, gerr := s.Grant(ctx, id)
	if gerr != nil {
		return gerr
	}
	return fmt.Errorf("%w: grant %s is %s, not %s", ErrConflict, id, g.Status, from)
}

func (s *Store) expectOne(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
