package grantcert

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"flag"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// The certificate is built in three places: here, in the Android app and in
// the Mac app. testdata/vectors.json is what all three must agree on, byte for
// byte: each builds "tbs" (the part that's signed) from the inputs, and
// "certificate" from that and "signature".
//
// go test ./internal/grantcert -run TestVectors -update makes new ones.
var update = flag.Bool("update", false, "rewrite testdata/vectors.json")

const vectorsPath = "testdata/vectors.json"

type vector struct {
	Name        string   `json:"name"`
	AgentKey    string   `json:"agent_key"`
	CAKey       string   `json:"ca_key"`
	GrantID     string   `json:"grant_id"`
	Serial      uint64   `json:"serial"`
	Machines    []string `json:"machines"` // as chosen: unsorted, maybe repeated
	ValidAfter  int64    `json:"valid_after"`
	ValidBefore int64    `json:"valid_before"`
	Nonce       []byte   `json:"nonce"`
	TBS         []byte   `json:"tbs"`
	Signature   []byte   `json:"signature"` // raw PKCS#1 v1.5 with SHA-512
	Certificate string   `json:"certificate"`
}

func TestVectors(t *testing.T) {
	if *update {
		writeVectors(t)
	}
	data, err := os.ReadFile(vectorsPath)
	if err != nil {
		t.Fatal(err)
	}
	var vectors []vector
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors) == 0 {
		t.Fatal("no vectors")
	}
	for _, v := range vectors {
		t.Run(v.Name, func(t *testing.T) {
			machines, err := NormalizeMachines(v.Machines)
			if err != nil {
				t.Fatal(err)
			}
			key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(v.AgentKey))
			if err != nil {
				t.Fatal(err)
			}
			ca, _, _, _, err := ssh.ParseAuthorizedKey([]byte(v.CAKey))
			if err != nil {
				t.Fatal(err)
			}
			cert := New(key, Terms{
				GrantID: v.GrantID, Serial: v.Serial, Machines: machines,
				ValidAfter: time.Unix(v.ValidAfter, 0), ValidBefore: time.Unix(v.ValidBefore, 0),
			})
			cert.Nonce, cert.SignatureKey = v.Nonce, ca
			if got := tbs(cert); !bytes.Equal(got, v.TBS) {
				t.Errorf("tbs is\n%x, want\n%x", got, v.TBS)
			}
			cert.Signature = &ssh.Signature{Format: ssh.KeyAlgoRSASHA512, Blob: v.Signature}
			if got := Format(cert); got != v.Certificate {
				t.Errorf("certificate is\n%s, want\n%s", got, v.Certificate)
			}
			parsed, err := Parse(v.Certificate)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Check(parsed, time.Unix(v.ValidAfter+1, 0)); err != nil {
				t.Errorf("Check: %v", err)
			}
		})
	}
}

// tbs is what a certificate's signature covers: all of it but the signature,
// which is the last field.
func tbs(cert *ssh.Certificate) []byte {
	c := *cert
	c.Signature = nil
	b := c.Marshal()
	return b[:len(b)-4] // the absent signature is an empty string
}

func writeVectors(t *testing.T) {
	t.Helper()
	caPriv, err := rsa.GenerateKey(rand.Reader, 4096)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := ssh.NewSignerFromKey(caPriv)
	if err != nil {
		t.Fatal(err)
	}
	line := func(k ssh.PublicKey) string { return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k))) }
	ec := func(c elliptic.Curve) ssh.PublicKey {
		k, err := ecdsa.GenerateKey(c, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		p, err := ssh.NewPublicKey(&k.PublicKey)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	rsaPriv, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		t.Fatal(err)
	}
	rsaKey, err := ssh.NewPublicKey(&rsaPriv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name     string
		key      ssh.PublicKey
		serial   uint64
		machines []string
	}{
		{"rsa", rsaKey, 7, []string{"kokuzo"}},
		{"p384, unsorted machines", ec(elliptic.P384()), 1 << 33, []string{"rose-desktop-windows", "kokuzo", "macbook", "kokuzo"}},
		{"p521, all machines", ec(elliptic.P521()), 1, []string{AllMachines}},
	}
	var out []vector
	for _, c := range cases {
		machines, err := NormalizeMachines(c.machines)
		if err != nil {
			t.Fatal(err)
		}
		cert := New(c.key, Terms{
			GrantID: "abcdefghij23", Serial: c.serial, Machines: machines,
			ValidAfter: time.Unix(1798000000, 0), ValidBefore: time.Unix(1798604800, 0),
		})
		if err := Sign(cert, ca); err != nil {
			t.Fatal(err)
		}
		out = append(out, vector{
			Name: c.name, AgentKey: line(c.key), CAKey: line(ca.PublicKey()),
			GrantID: cert.KeyId, Serial: cert.Serial, Machines: c.machines,
			ValidAfter: int64(cert.ValidAfter), ValidBefore: int64(cert.ValidBefore),
			Nonce: cert.Nonce, TBS: tbs(cert), Signature: cert.Signature.Blob, Certificate: Format(cert),
		})
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vectorsPath, append(data, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}
