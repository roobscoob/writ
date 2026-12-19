// Package outpost is the SSH server writ runs on every machine an agent can
// reach. It lets in only writ certificates signed by a CA pinned in its own
// config, runs each command as the agent user, and streams the command, its
// input and its output to the writ server as they happen. A session the
// server can't record doesn't run.
package outpost

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/roobscoob/writ/internal/grantcert"
	"golang.org/x/crypto/ssh"
)

type Config struct {
	// Machine is this machine's name in writ.
	Machine string `json:"machine"`
	// Server is the writ server's URL, and Token this outpost's token there.
	Server string `json:"server"`
	Token  string `json:"token"`
	// Listen is where to accept SSH connections, e.g. the tailnet address and
	// port 2222. Address is the host name agents should connect to.
	Listen  string `json:"listen"`
	Address string `json:"address"`
	// HostKeyFile holds the SSH host key, made (RSA-4096) on first start.
	HostKeyFile string `json:"host_key_file"`
	// TrustedCAs are the approver CA keys whose certificates this outpost
	// accepts, in authorized_keys form. They're pinned here, never fetched
	// from the server, so the server alone can't grant access.
	TrustedCAs []string `json:"trusted_cas"`
	// User is the local account commands run as.
	User string `json:"user"`
	// Shell runs a command: the command is appended as the last argument.
	// On Windows commands run in Windows PowerShell and Shell is ignored.
	Shell []string `json:"shell,omitempty"`
	// Path is PATH for commands (not Windows).
	Path string `json:"path,omitempty"`
	// PasswordFile holds User's password, for logging it on (Windows only).
	PasswordFile string `json:"password_file,omitempty"`
	// ScriptDir holds each command's script while it runs (Windows only).
	// User must be able to read it and not write it.
	ScriptDir string `json:"script_dir,omitempty"`
}

func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var c Config
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if c.User == "" {
		c.User = grantcert.Principal
	}
	if c.Listen == "" {
		c.Listen = ":2222"
	}
	if len(c.Shell) == 0 {
		c.Shell = []string{"/bin/sh", "-c"}
	}
	if c.Path == "" {
		c.Path = "/run/wrappers/bin:/run/current-system/sw/bin:/usr/local/bin:/usr/bin:/bin"
	}
	if c.HostKeyFile == "" {
		c.HostKeyFile = filepath.Join(filepath.Dir(path), "host_key")
	}
	if err := grantcert.CheckMachineName(c.Machine); err != nil {
		return nil, err
	}
	if u, err := url.Parse(c.Server); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("server must be an http(s) URL, got %q", c.Server)
	}
	c.Server = strings.TrimSuffix(c.Server, "/")
	if c.Token == "" || c.Address == "" {
		return nil, errors.New("token and address are required")
	}
	if len(c.TrustedCAs) == 0 {
		return nil, errors.New("trusted_cas is empty: nothing could ever log in")
	}
	if _, err := c.cas(); err != nil {
		return nil, err
	}
	if runtime.GOOS == "windows" {
		if c.PasswordFile == "" {
			return nil, errors.New("password_file is required on Windows")
		}
		if c.ScriptDir == "" {
			c.ScriptDir = `C:\ProgramData\writ-run`
		}
	}
	return &c, nil
}

func (c *Config) cas() ([]ssh.PublicKey, error) {
	var out []ssh.PublicKey
	for _, line := range c.TrustedCAs {
		key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line))
		if err != nil {
			return nil, fmt.Errorf("trusted_cas: %w", err)
		}
		if err := grantcert.CheckKey(key); err != nil {
			return nil, fmt.Errorf("trusted_cas: %w", err)
		}
		out = append(out, key)
	}
	return out, nil
}

// LoadOrCreateHostKey reads the host key, making an RSA-4096 one if there's
// none. It signs only with rsa-sha2-512.
func LoadOrCreateHostKey(path string) (ssh.Signer, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key, err := rsa.GenerateKey(rand.Reader, 4096)
		if err != nil {
			return nil, err
		}
		block, err := ssh.MarshalPrivateKey(key, "writ outpost host key")
		if err != nil {
			return nil, err
		}
		data = pem.EncodeToMemory(block)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	signer, err := ssh.ParsePrivateKey(data)
	if err != nil {
		return nil, err
	}
	if signer.PublicKey().Type() != ssh.KeyAlgoRSA {
		return signer, nil
	}
	return ssh.NewSignerWithAlgorithms(signer.(ssh.AlgorithmSigner), []string{ssh.KeyAlgoRSASHA512})
}
