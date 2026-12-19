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
	var m Machine
	var hostKey sql.NullString
	var created int64
	var seen sql.NullInt64
	err := s.db.QueryRowContext(ctx,
		`SELECT name, address, port, host_key, created_at, last_seen_at FROM machines WHERE token_hash = ?`,
		hashToken(token)).Scan(&m.Name, &m.Address, &m.Port, &hostKey, &created, &seen)
	if errors.Is(err, sql.ErrNoRows) {
		return Machine{}, ErrNotFound
	}
	m.HostKey, m.CreatedAt, m.LastSeenAt = hostKey.String, time.Unix(created, 0), fromUnix(seen)
	return m, err
}

// OutpostHello records what an outpost says about itself, and that it's up.
func (s *Store) OutpostHello(ctx context.Context, machine, address string, port int, hostKey string) error {
	return s.expectOne(s.db.ExecContext(ctx,
		`UPDATE machines SET address = ?, port = ?, host_key = ?, last_seen_at = ? WHERE name = ?`,
		address, port, hostKey, unix(s.now()), machine))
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
