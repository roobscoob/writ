// Package api holds the JSON shapes of the approver API: what the phone and
// the writ CLI send to the server and get back.
package api

import "time"

// Grant is a grant as an approver sees it.
type Grant struct {
	ID     string `json:"id"`
	Serial int64  `json:"serial"`
	Agent  string `json:"agent"`
	State  string `json:"state"` // pending, lapsed, active, expired, denied, revoked

	Name                 string    `json:"name"`
	Reason               string    `json:"reason"`
	PublicKey            string    `json:"public_key"`
	PublicKeyFingerprint string    `json:"public_key_fingerprint"`
	RequestedMachines    []string  `json:"requested_machines"`
	RequestedExpiresAt   time.Time `json:"requested_expires_at"`
	CreatedAt            time.Time `json:"created_at"`

	DecidedAt  *time.Time `json:"decided_at,omitempty"`
	Approver   string     `json:"approver,omitempty"`
	DenyReason string     `json:"deny_reason,omitempty"`

	Certificate string     `json:"certificate,omitempty"`
	Machines    []string   `json:"machines,omitempty"`
	ValidAfter  *time.Time `json:"valid_after,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	// ExtendableUntil is how far the agent may extend ExpiresAt on its own.
	ExtendableUntil *time.Time `json:"extendable_until,omitempty"`

	RevokedAt    *time.Time `json:"revoked_at,omitempty"`
	RevokedBy    string     `json:"revoked_by,omitempty"`
	RevokeReason string     `json:"revoke_reason,omitempty"`
}

type Machine struct {
	Name        string     `json:"name"`
	Description string     `json:"description,omitempty"`
	Address     string     `json:"address"`
	Port        int        `json:"port"`
	HostKey     string     `json:"host_key,omitempty"`
	LastSeenAt  *time.Time `json:"last_seen_at,omitempty"`
}

// PairRequest registers a device as an approver.
type PairRequest struct {
	Code      string `json:"code"`
	CAKey     string `json:"ca_key"` // authorized_keys form
	PushToken string `json:"push_token,omitempty"`
}

type PairResponse struct {
	Token    string `json:"token"`
	Approver string `json:"approver"`
}

// ApproveRequest carries the certificate the approver built from the grant
// and signed. The terms it was signed with are the terms granted.
type ApproveRequest struct {
	Certificate string `json:"certificate"`
	// LeaseUntil is when access ends, if sooner than the certificate's
	// expiry: the agent can then extend it up to that expiry on its own,
	// and the approver is notified.
	LeaseUntil *time.Time `json:"lease_until,omitempty"`
}

type DenyRequest struct {
	Reason string `json:"reason"`
}

type RevokeRequest struct {
	Reason string `json:"reason"`
}

type PushTokenRequest struct {
	Token string `json:"token"`
}

type Error struct {
	Error string `json:"error"`
}

// Session is one SSH session channel on an outpost: one exec'd command (or
// sftp), its output and how it ended. Approvers read them with
//
//	GET /api/grants/{id}/sessions          -> []Session, oldest first
//	GET /api/sessions/{id}                 -> Session
//	GET /api/sessions/{id}/events?after=N&wait=S -> Events
//
// where events returns those with seq > after, waiting up to S seconds (max
// 60) for new ones if there are none and the session is still open.
type Session struct {
	ID         string     `json:"id"`
	GrantID    string     `json:"grant_id"`
	Machine    string     `json:"machine"`
	ClientAddr string     `json:"client_addr"`
	Command    string     `json:"command,omitempty"`   // the exec request
	Subsystem  string     `json:"subsystem,omitempty"` // "sftp"
	StartedAt  time.Time  `json:"started_at"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
	ExitStatus *int       `json:"exit_status,omitempty"`
	EndReason  string     `json:"end_reason,omitempty"` // why the outpost ended it, if it did
}

// Event is a piece of a session, in order. Kinds:
//
//	stdin, stdout, stderr: bytes as they passed
//	note: something the outpost observed, as UTF-8 text (refused requests, revocation)
type Event struct {
	Seq  int64     `json:"seq"`
	Time time.Time `json:"time"`
	Kind string    `json:"kind"`
	Data []byte    `json:"data"` // base64 in JSON
}

type Events struct {
	Events []Event `json:"events"`
	Ended  bool    `json:"ended"`
}

// The outpost API, authenticated with the machine's outpost token.
//
//	PUT  /api/outpost/machine                 OutpostHello -> 204 (also a heartbeat)
//	POST /api/outpost/sessions                OpenSession -> OpenedSession, or 403
//	POST /api/outpost/sessions/{id}/events    EventBatch -> EventAck
//	POST /api/outpost/sessions/{id}/end       EndSession -> 204

type OutpostHello struct {
	Address string `json:"address"` // what agents should connect to
	Port    int    `json:"port"`
	HostKey string `json:"host_key"` // authorized_keys form
	// Listen is the outpost's own listener, ip:port: where the server's relay
	// dials it, since the server can't resolve tailnet names.
	Listen string `json:"listen,omitempty"`
	// Starting is set on the first hello after the outpost starts: any
	// session it had open is over.
	Starting bool `json:"starting,omitempty"`
}

// OpenSession asks to start a session under a certificate the outpost has
// already checked. The server checks again that the grant is active and
// covers this machine, and that certificate is exactly the one approved.
type OpenSession struct {
	Certificate string `json:"certificate"`
	ClientAddr  string `json:"client_addr"`
	Command     string `json:"command,omitempty"`
	Subsystem   string `json:"subsystem,omitempty"`
}

type OpenedSession struct {
	ID string `json:"id"`
}

type EventBatch struct {
	Events []Event `json:"events"`
}

// EventAck tells the outpost whether to go on. Stop is set once the grant is
// revoked or expired; the outpost ends the session.
type EventAck struct {
	Stop   bool   `json:"stop"`
	Reason string `json:"reason,omitempty"`
}

type EndSession struct {
	ExitStatus *int   `json:"exit_status,omitempty"`
	Reason     string `json:"reason,omitempty"`
}
