package grantcert

import (
	"crypto/rsa"
	"fmt"

	"golang.org/x/crypto/ssh"
)

// CheckKey refuses key types the NSA's December 2026 advisory (PP-26-4956)
// doesn't approve, even as interim: Ed25519 and P-256 (256-bit curves may be
// weakened classically), RSA under 3072 bits, and DSA. It applies to agent
// keys and CA keys alike. ML-DSA, alone or in OpenSSH's hybrid, is allowed,
// though an agent whose OpenSSH predates 10.6 can't use it.
func CheckKey(key ssh.PublicKey) error {
	switch key.Type() {
	case ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
		ssh.KeyAlgoMLDSA65, ssh.KeyAlgoMLDSA87, ssh.KeyAlgoMLDSA44Ed25519:
		return nil
	case ssh.KeyAlgoRSA:
		ck, ok := key.(ssh.CryptoPublicKey)
		if !ok {
			return fmt.Errorf("can't read RSA key size")
		}
		rk, ok := ck.CryptoPublicKey().(*rsa.PublicKey)
		if !ok {
			return fmt.Errorf("can't read RSA key size")
		}
		if bits := rk.N.BitLen(); bits < 3072 {
			return fmt.Errorf("RSA key is %d bits; need at least 3072", bits)
		}
		return nil
	default:
		return fmt.Errorf("key type %s isn't allowed; use RSA (3072+ bits) or ECDSA P-384/P-521", key.Type())
	}
}

// checkSignatureFormat refuses SHA-1 RSA signatures (plain "ssh-rsa").
func checkSignatureFormat(sig *ssh.Signature) error {
	if sig == nil {
		return fmt.Errorf("certificate is unsigned")
	}
	if sig.Format == ssh.KeyAlgoRSA {
		return fmt.Errorf("certificate is signed with SHA-1 (ssh-rsa); sign with rsa-sha2-512")
	}
	return nil
}
