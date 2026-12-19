package grantcert

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func p384(t *testing.T) ssh.Signer {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func terms(now time.Time) Terms {
	return Terms{
		GrantID:     "abc123",
		Serial:      7,
		Machines:    []string{"kokuzo", "lights-pi"},
		ValidAfter:  now.Add(-Backdate),
		ValidBefore: now.Add(time.Hour),
	}
}

func TestRoundTrip(t *testing.T) {
	now := time.Now()
	ca, agent := p384(t), p384(t)
	cert := New(agent.PublicKey(), terms(now))
	if err := Sign(cert, ca); err != nil {
		t.Fatal(err)
	}
	parsed, err := Parse(Format(cert))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Check(parsed, now)
	if err != nil {
		t.Fatal(err)
	}
	if got.GrantID != "abc123" || got.Serial != 7 || strings.Join(got.Machines, ",") != "kokuzo,lights-pi" {
		t.Errorf("terms = %+v", got)
	}
	if !got.Allows("kokuzo") || got.Allows("router") {
		t.Errorf("Allows wrong for %v", got.Machines)
	}
	if !SameKey(parsed.SignatureKey, ca.PublicKey()) {
		t.Error("signature key isn't the CA")
	}
	if _, err := Check(parsed, now.Add(2*time.Hour)); err == nil {
		t.Error("expired certificate passed")
	}
}

func TestCheckRefuses(t *testing.T) {
	now := time.Now()
	ca, agent := p384(t), p384(t)
	cases := map[string]func(*ssh.Certificate){
		"extra principal": func(c *ssh.Certificate) { c.ValidPrincipals = append(c.ValidPrincipals, "root") },
		"extension":       func(c *ssh.Certificate) { c.Extensions = map[string]string{"permit-pty": ""} },
		"unsorted machines": func(c *ssh.Certificate) {
			c.CriticalOptions[MachinesOption] = "lights-pi,kokuzo"
		},
		"bad machine":   func(c *ssh.Certificate) { c.CriticalOptions[MachinesOption] = "Kokuzo" },
		"no machines":   func(c *ssh.Certificate) { delete(c.CriticalOptions, MachinesOption) },
		"other option":  func(c *ssh.Certificate) { c.CriticalOptions["force-command"] = "sh" },
		"host cert":     func(c *ssh.Certificate) { c.CertType = ssh.HostCert },
		"empty key id":  func(c *ssh.Certificate) { c.KeyId = "" },
		"not yet valid": func(c *ssh.Certificate) { c.ValidAfter = uint64(now.Add(time.Minute).Unix()) },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			cert := New(agent.PublicKey(), terms(now))
			mutate(cert)
			if err := cert.SignCert(rand.Reader, ca); err != nil {
				t.Fatal(err)
			}
			if _, err := Check(cert, now); err == nil {
				t.Error("Check passed")
			}
		})
	}
}

func TestCheckKey(t *testing.T) {
	_, edPriv, _ := ed25519.GenerateKey(rand.Reader)
	ed, _ := ssh.NewSignerFromKey(edPriv)
	if CheckKey(ed.PublicKey()) == nil {
		t.Error("Ed25519 allowed")
	}
	k256, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	s256, _ := ssh.NewSignerFromKey(k256)
	if CheckKey(s256.PublicKey()) == nil {
		t.Error("P-256 allowed")
	}
	if err := CheckKey(p384(t).PublicKey()); err != nil {
		t.Errorf("P-384 refused: %v", err)
	}
}

func TestNormalizeMachines(t *testing.T) {
	got, err := NormalizeMachines([]string{"b", "a", "b"})
	if err != nil || strings.Join(got, ",") != "a,b" {
		t.Errorf("got %v, %v", got, err)
	}
	if _, err := NormalizeMachines([]string{"*", "a"}); err == nil {
		t.Error(`"*" with others passed`)
	}
	if _, err := NormalizeMachines(nil); err == nil {
		t.Error("empty passed")
	}
}
