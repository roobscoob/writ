package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// --- outposts ---

// NewOutpostToken gives a machine a new outpost token, replacing any old one.
func (s *Store) NewOutpostToken(ctx context.Context, machine string) (string, error) {
	token := "writ_outpost_" + rand.Text()
	err := s.expectOne(s.db.ExecContext(ctx,
		`UPDATE machines SET token_hash = ? WHERE name = ?`, hashToken(token), machine))
	return token, err
}

// MachineByToken finds the machine an outpost token belongs to.
func (s *Store) MachineByToken(ctx context.Context, token string) (Machine, error) {
	return scanMachine(s.db.QueryRowContext(ctx,
		`SELECT `+machineColumns+` FROM machines WHERE token_hash = ?`, hashToken(token)))
}

// OutpostHello records what an outpost says about itself, and that it's up.
// dialAddr is where the outpost is listening; empty keeps the old one.
func (s *Store) OutpostHello(ctx context.Context, machine, address string, port int, hostKey, dialAddr string) error {
	return s.expectOne(s.db.ExecContext(ctx, `
		UPDATE machines SET address = ?, port = ?, host_key = ?, last_seen_at = ?,
			dial_addr = coalesce(?, dial_addr)
		WHERE name = ?`,
		address, port, hostKey, unix(s.now()), nullString(dialAddr), machine))
}

// --- settings ---

// RelayKey returns the key relay tickets are signed with, making it on first
// use.
func (s *Store) RelayKey(ctx context.Context) ([]byte, error) {
	fresh := make([]byte, 32)
	if _, err := rand.Read(fresh); err != nil {
		return nil, err
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO settings (key, value) VALUES ('relay_key', ?) ON CONFLICT (key) DO NOTHING`, fresh); err != nil {
		return nil, err
	}
	var key []byte
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'relay_key'`).Scan(&key)
	return key, err
}

// --- sessions ---

type Session struct {
	ID         string
	GrantID    string
	Machine    string
	ClientAddr string
	Command    string
	Subsystem  string
	StartedAt  time.Time
	EndedAt    time.Time
	ExitStatus *int
	EndReason  string
}

type Event struct {
	Seq  int64
	Time time.Time
	Kind string
	Data []byte
}

func ms(t time.Time) int64 { return t.UnixMilli() }

func fromMS(n sql.NullInt64) time.Time {
	if !n.Valid {
		return time.Time{}
	}
	return time.UnixMilli(n.Int64)
}

func nullString(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

func (s *Store) CreateSession(ctx context.Context, sess Session) (Session, error) {
	sess.ID = newGrantID()
	sess.StartedAt = s.now()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO sessions (id, grant_id, machine, client_addr, command, subsystem, started_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		sess.ID, sess.GrantID, sess.Machine, sess.ClientAddr, nullString(sess.Command), nullString(sess.Subsystem), ms(sess.StartedAt))
	return sess, err
}

const sessionColumns = `id, grant_id, machine, client_addr, command, subsystem, started_at, ended_at, exit_status, end_reason`

func scanSession(row interface{ Scan(...any) error }) (Session, error) {
	var sess Session
	var command, subsystem, reason sql.NullString
	var started int64
	var ended, exit sql.NullInt64
	err := row.Scan(&sess.ID, &sess.GrantID, &sess.Machine, &sess.ClientAddr, &command, &subsystem,
		&started, &ended, &exit, &reason)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, err
	}
	sess.Command, sess.Subsystem, sess.EndReason = command.String, subsystem.String, reason.String
	sess.StartedAt, sess.EndedAt = time.UnixMilli(started), fromMS(ended)
	if exit.Valid {
		n := int(exit.Int64)
		sess.ExitStatus = &n
	}
	return sess, nil
}

func (s *Store) Session(ctx context.Context, id string) (Session, error) {
	return scanSession(s.db.QueryRowContext(ctx, `SELECT `+sessionColumns+` FROM sessions WHERE id = ?`, id))
}

// ListSessions returns a grant's sessions, oldest first.
func (s *Store) ListSessions(ctx context.Context, grantID string) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+sessionColumns+` FROM sessions WHERE grant_id = ? ORDER BY started_at`, grantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

// SessionInfo is a session with who ran it under what.
type SessionInfo struct {
	Session
	AgentName string
	GrantName string
}

// RecentSessions returns sessions newest first, across every agent: those
// started before before (if set), on machine (if set), by agent (if set).
func (s *Store) RecentSessions(ctx context.Context, machine, agent string, before time.Time, limit int) ([]SessionInfo, error) {
	q := `SELECT s.id, s.grant_id, s.machine, s.client_addr, s.command, s.subsystem, s.started_at, s.ended_at,
			s.exit_status, s.end_reason, a.name, g.name
		FROM sessions s JOIN grants g ON g.id = s.grant_id JOIN agents a ON a.id = g.agent_id
		WHERE (? = '' OR s.machine = ?) AND (? = '' OR a.name = ?) AND (? = 0 OR s.started_at < ?)
		ORDER BY s.started_at DESC LIMIT ?`
	var b int64
	if !before.IsZero() {
		b = ms(before)
	}
	rows, err := s.db.QueryContext(ctx, q, machine, machine, agent, agent, b, b, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionInfo
	for rows.Next() {
		var si SessionInfo
		var command, subsystem, reason sql.NullString
		var started int64
		var ended, exit sql.NullInt64
		if err := rows.Scan(&si.ID, &si.GrantID, &si.Machine, &si.ClientAddr, &command, &subsystem,
			&started, &ended, &exit, &reason, &si.AgentName, &si.GrantName); err != nil {
			return nil, err
		}
		si.Command, si.Subsystem, si.EndReason = command.String, subsystem.String, reason.String
		si.StartedAt, si.EndedAt = time.UnixMilli(started), fromMS(ended)
		if exit.Valid {
			n := int(exit.Int64)
			si.ExitStatus = &n
		}
		out = append(out, si)
	}
	return out, rows.Err()
}

// AppendEvents adds events to an open session. Ones already recorded (a
// retried batch) are skipped.
func (s *Store) AppendEvents(ctx context.Context, sessionID string, events []Event) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var ended sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT ended_at FROM sessions WHERE id = ?`, sessionID).Scan(&ended); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if ended.Valid {
		return ErrConflict
	}
	stmt, err := tx.PrepareContext(ctx,
		`INSERT OR IGNORE INTO events (session_id, seq, t, kind, data) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, e := range events {
		if _, err := stmt.ExecContext(ctx, sessionID, e.Seq, ms(e.Time), e.Kind, e.Data); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Events returns up to limit of a session's events with seq after after.
func (s *Store) Events(ctx context.Context, sessionID string, after int64, limit int) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT seq, t, kind, data FROM events WHERE session_id = ? AND seq > ? ORDER BY seq LIMIT ?`,
		sessionID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var t int64
		if err := rows.Scan(&e.Seq, &t, &e.Kind, &e.Data); err != nil {
			return nil, err
		}
		e.Time = time.UnixMilli(t)
		out = append(out, e)
	}
	return out, rows.Err()
}

// EndSession closes a session. Ending one already ended changes nothing.
func (s *Store) EndSession(ctx context.Context, id string, exitStatus *int, reason string) error {
	var exit sql.NullInt64
	if exitStatus != nil {
		exit = sql.NullInt64{Int64: int64(*exitStatus), Valid: true}
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE sessions SET ended_at = ?, exit_status = ?, end_reason = ? WHERE id = ? AND ended_at IS NULL`,
		ms(s.now()), exit, nullString(strings.TrimSpace(reason)), id)
	return err
}

// EndOpenSessions closes every session a machine still has open: what its
// outpost was running when it restarted.
func (s *Store) EndOpenSessions(ctx context.Context, machine, reason string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE sessions SET ended_at = ?, end_reason = ? WHERE machine = ? AND ended_at IS NULL`,
		ms(s.now()), reason, machine)
	return err
}
