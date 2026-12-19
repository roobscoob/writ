// Package grantcert defines what a writ certificate says and how it's
// checked. An approver (the phone, or the writ CLI) builds one from a grant
// and signs it with its own CA key; the server checks it before recording the
// approval, and the outposts check it again at login. The server never holds
// a CA key, so it can't grant access on its own.
//
// The Android app builds the same certificate, so a change here is a change
// there too.
package grantcert

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	// Principal is the only login a writ certificate grants: the agent user
	// on every machine.
	Principal = "agent"

	// MachinesOption is the critical option naming the machines the
	// certificate is good on, comma-separated, or AllMachines. It's critical
	// so that a stock sshd that somehow trusted the CA would refuse the
	// certificate rather than ignore the restriction.
	MachinesOption = "machines@writ"

	// AllMachines grants every machine, including ones enrolled later.
	AllMachines = "*"

	// Backdate absorbs clock skew between the approver and the outposts.
	Backdate = 5 * time.Minute
)

var machineName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// CheckMachineName reports whether name can name a machine.
func CheckMachineName(name string) error {
	if name == AllMachines || !machineName.MatchString(name) {
		return fmt.Errorf("machine name %q must be lowercase letters, digits and dashes", name)
	}
	return nil
}

// NormalizeMachines checks a machine list and returns it sorted and
// deduplicated. AllMachines must stand alone.
func NormalizeMachines(machines []string) ([]string, error) {
	if len(machines) == 0 {
		return nil, fmt.Errorf("no machines given")
	}
	if slices.Contains(machines, AllMachines) {
		if len(machines) != 1 {
			return nil, fmt.Errorf("%q must be the only machine when given", AllMachines)
		}
		return []string{AllMachines}, nil
	}
	for _, m := range machines {
		if err := CheckMachineName(m); err != nil {
			return nil, err
		}
	}
	out := slices.Clone(machines)
	slices.Sort(out)
	return slices.Compact(out), nil
}

// Terms are what a certificate grants.
type Terms struct {
	GrantID     string
	Serial      uint64
	Machines    []string
	ValidAfter  time.Time
	ValidBefore time.Time
}

// Allows reports whether the terms cover machine.
func (t Terms) Allows(machine string) bool {
	return slices.Contains(t.Machines, AllMachines) || slices.Contains(t.Machines, machine)
}

// New builds the unsigned certificate for key under terms. It carries no
// extensions, so no PTY, port forwarding, agent forwarding or user rc.
func New(key ssh.PublicKey, t Terms) *ssh.Certificate {
	return &ssh.Certificate{
		Key:             key,
		Serial:          t.Serial,
		CertType:        ssh.UserCert,
		KeyId:           t.GrantID,
		ValidPrincipals: []string{Principal},
		ValidAfter:      uint64(t.ValidAfter.Unix()),
		ValidBefore:     uint64(t.ValidBefore.Unix()),
		Permissions: ssh.Permissions{
			CriticalOptions: map[string]string{MachinesOption: strings.Join(t.Machines, ",")},
		},
	}
}

// Sign signs cert with ca, using SHA-512 for RSA.
func Sign(cert *ssh.Certificate, ca ssh.Signer) error {
	if err := CheckKey(ca.PublicKey()); err != nil {
		return fmt.Errorf("CA key: %w", err)
	}
	if ca.PublicKey().Type() == ssh.KeyAlgoRSA {
		as, ok := ca.(ssh.AlgorithmSigner)
		if !ok {
			return fmt.Errorf("CA signer can't choose a signature algorithm")
		}
		var err error
		ca, err = ssh.NewSignerWithAlgorithms(as, []string{ssh.KeyAlgoRSASHA512})
		if err != nil {
			return err
		}
	}
	return cert.SignCert(rand.Reader, ca)
}

// Parse reads a certificate in authorized_keys form.
func Parse(line string) (*ssh.Certificate, error) {
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		return nil, fmt.Errorf("parsing certificate: %w", err)
	}
	cert, ok := key.(*ssh.Certificate)
	if !ok {
		return nil, fmt.Errorf("not a certificate: %s", key.Type())
	}
	return cert, nil
}

// Format writes a certificate in authorized_keys form, commented with its
// grant ID.
func Format(cert *ssh.Certificate) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(cert))) + " writ:" + cert.KeyId
}

// Check verifies that cert is a well-formed writ certificate, validly signed
// by an allowed CA key and current at now, and returns its terms. It doesn't
// decide whether that CA is trusted: compare cert.SignatureKey with SameKey.
func Check(cert *ssh.Certificate, now time.Time) (Terms, error) {
	if cert.CertType != ssh.UserCert {
		return Terms{}, fmt.Errorf("not a user certificate")
	}
	if !slices.Equal(cert.ValidPrincipals, []string{Principal}) {
		return Terms{}, fmt.Errorf("principals must be exactly [%q], got %q", Principal, cert.ValidPrincipals)
	}
	if len(cert.Extensions) != 0 {
		return Terms{}, fmt.Errorf("certificate carries extensions; writ grants none")
	}
	if len(cert.CriticalOptions) != 1 {
		return Terms{}, fmt.Errorf("certificate must carry exactly the %s critical option", MachinesOption)
	}
	raw, ok := cert.CriticalOptions[MachinesOption]
	if !ok {
		return Terms{}, fmt.Errorf("certificate is missing the %s critical option", MachinesOption)
	}
	machines, err := NormalizeMachines(strings.Split(raw, ","))
	if err != nil {
		return Terms{}, fmt.Errorf("%s: %w", MachinesOption, err)
	}
	if strings.Join(machines, ",") != raw {
		return Terms{}, fmt.Errorf("%s must be sorted and deduplicated", MachinesOption)
	}
	if cert.KeyId == "" {
		return Terms{}, fmt.Errorf("certificate has no key ID")
	}
	if err := CheckKey(cert.Key); err != nil {
		return Terms{}, fmt.Errorf("certified key: %w", err)
	}
	if err := CheckKey(cert.SignatureKey); err != nil {
		return Terms{}, fmt.Errorf("CA key: %w", err)
	}
	if err := checkSignatureFormat(cert.Signature); err != nil {
		return Terms{}, err
	}
	checker := ssh.CertChecker{
		SupportedCriticalOptions: []string{MachinesOption},
		Clock:                    func() time.Time { return now },
	}
	if err := checker.CheckCert(Principal, cert); err != nil {
		return Terms{}, err
	}
	return Terms{
		GrantID:     cert.KeyId,
		Serial:      cert.Serial,
		Machines:    machines,
		ValidAfter:  time.Unix(int64(cert.ValidAfter), 0),
		ValidBefore: time.Unix(int64(cert.ValidBefore), 0),
	}, nil
}

// SameKey reports whether two public keys are the same key.
func SameKey(a, b ssh.PublicKey) bool {
	return bytes.Equal(a.Marshal(), b.Marshal())
}
