// writ is an approver on the command line: it holds a CA key, lists grants,
// and approves them by signing their certificates. It's the phone's stand-in
// until the Android app exists, and a backup approver after.
package main

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/roobscoob/writ/internal/api"
	"github.com/roobscoob/writ/internal/grantcert"
	"golang.org/x/crypto/ssh"
)

const usage = `usage: writ COMMAND

  pair SERVER_URL CODE        register as an approver (makes a CA key if there isn't one)
  ca                          print this approver's CA public key
  ls [-a]                     pending and active grants (-a: all)
  show ID
  approve [-for DUR | -until TIME] [-machines A,B] ID
  deny ID [REASON...]
  revoke ID [REASON...]

State lives in $WRIT_CONFIG_DIR, or the user config directory's writ/.
`

type config struct {
	Server   string `json:"server"`
	Token    string `json:"token"`
	Approver string `json:"approver"`
}

func main() {
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	flag.Parse()
	args := flag.Args()
	if len(args) == 0 {
		flag.Usage()
		os.Exit(2)
	}
	var err error
	switch args[0] {
	case "pair":
		err = pair(args[1:])
	case "ca":
		err = printCA()
	case "ls":
		err = list(args[1:])
	case "show":
		err = show(args[1:])
	case "approve":
		err = approve(args[1:])
	case "deny":
		err = decide(args[1:], "deny")
	case "revoke":
		err = decide(args[1:], "revoke")
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "writ:", err)
		os.Exit(1)
	}
}

func configDir() (string, error) {
	if dir := os.Getenv("WRIT_CONFIG_DIR"); dir != "" {
		return dir, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "writ"), nil
}

// loadOrCreateCA returns the CA signer, making an RSA-4096 key on first use.
func loadOrCreateCA() (ssh.Signer, error) {
	dir, err := configDir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "ca_key")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(os.Stderr, "Generating an RSA-4096 CA key...")
		key, err := rsa.GenerateKey(rand.Reader, 4096)
		if err != nil {
			return nil, err
		}
		block, err := ssh.MarshalPrivateKey(key, "writ CA")
		if err != nil {
			return nil, err
		}
		data = pem.EncodeToMemory(block)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	return ssh.ParsePrivateKey(data)
}

func loadConfig() (config, error) {
	var c config
	dir, err := configDir()
	if err != nil {
		return c, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "approver.json"))
	if errors.Is(err, os.ErrNotExist) {
		return c, errors.New("not paired; run writ pair first")
	}
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(data, &c)
}

func pair(args []string) error {
	if len(args) != 2 {
		return errors.New("usage: writ pair SERVER_URL CODE")
	}
	ca, err := loadOrCreateCA()
	if err != nil {
		return err
	}
	c := config{Server: strings.TrimSuffix(args[0], "/")}
	var resp api.PairResponse
	err = c.call("POST", "/api/pair", api.PairRequest{
		Code:  args[1],
		CAKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(ca.PublicKey()))),
	}, &resp)
	if err != nil {
		return err
	}
	c.Token, c.Approver = resp.Token, resp.Approver
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	dir, _ := configDir()
	if err := os.WriteFile(filepath.Join(dir, "approver.json"), data, 0o600); err != nil {
		return err
	}
	fmt.Printf("Paired as approver %q with CA %s.\n", c.Approver, ssh.FingerprintSHA256(ca.PublicKey()))
	return nil
}

func printCA() error {
	ca, err := loadOrCreateCA()
	if err != nil {
		return err
	}
	fmt.Print(string(ssh.MarshalAuthorizedKey(ca.PublicKey())))
	return nil
}

func list(args []string) error {
	fs := flag.NewFlagSet("ls", flag.ExitOnError)
	all := fs.Bool("a", false, "show all grants, not just pending and active")
	fs.Parse(args)
	c, err := loadConfig()
	if err != nil {
		return err
	}
	path := "/api/grants"
	if *all {
		path += "?state=all"
	}
	var grants []api.Grant
	if err := c.call("GET", path, nil, &grants); err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tSTATE\tAGENT\tMACHINES\tUNTIL\tNAME")
	for _, g := range grants {
		machines, until := g.RequestedMachines, g.RequestedExpiresAt
		if g.ExpiresAt != nil {
			machines, until = g.Machines, *g.ExpiresAt
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", g.ID, g.State, g.Agent, strings.Join(machines, ","),
			until.Local().Format("Jan 2 15:04"), g.Name)
	}
	return w.Flush()
}

func show(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: writ show ID")
	}
	c, err := loadConfig()
	if err != nil {
		return err
	}
	var g api.Grant
	if err := c.call("GET", "/api/grants/"+args[0], nil, &g); err != nil {
		return err
	}
	fmt.Printf("%s  %s\n%s\n\n", g.ID, g.State, g.Name)
	fmt.Printf("Agent:     %s\n", g.Agent)
	fmt.Printf("Asked:     %s, until %s\n", g.CreatedAt.Local().Format(time.DateTime), g.RequestedExpiresAt.Local().Format(time.DateTime))
	fmt.Printf("Machines:  %s\n", strings.Join(g.RequestedMachines, ", "))
	fmt.Printf("Key:       %s\n", g.PublicKeyFingerprint)
	if g.DecidedAt != nil {
		fmt.Printf("Decided:   %s by %s\n", g.DecidedAt.Local().Format(time.DateTime), g.Approver)
	}
	if g.ExpiresAt != nil {
		fmt.Printf("Granted:   %s, until %s\n", strings.Join(g.Machines, ", "), g.ExpiresAt.Local().Format(time.DateTime))
	}
	if g.DenyReason != "" {
		fmt.Printf("Denied:    %s\n", g.DenyReason)
	}
	if g.RevokedAt != nil {
		fmt.Printf("Revoked:   %s by %s: %s\n", g.RevokedAt.Local().Format(time.DateTime), g.RevokedBy, g.RevokeReason)
	}
	fmt.Printf("\n%s\n", g.Reason)
	return nil
}

func approve(args []string) error {
	fs := flag.NewFlagSet("approve", flag.ExitOnError)
	forDur := fs.Duration("for", 0, "grant access for this long from now, instead of until the requested time")
	until := fs.String("until", "", "grant access until this RFC 3339 time, instead of the requested time")
	machinesFlag := fs.String("machines", "", "grant these machines (comma-separated), instead of the requested ones")
	fs.Parse(args)
	if fs.NArg() != 1 {
		return errors.New("usage: writ approve [-for DUR | -until TIME] [-machines A,B] ID")
	}
	c, err := loadConfig()
	if err != nil {
		return err
	}
	ca, err := loadOrCreateCA()
	if err != nil {
		return err
	}
	var g api.Grant
	if err := c.call("GET", "/api/grants/"+fs.Arg(0), nil, &g); err != nil {
		return err
	}
	if g.State != "pending" && g.State != "lapsed" {
		return fmt.Errorf("grant %s is %s", g.ID, g.State)
	}

	now := time.Now()
	expires := g.RequestedExpiresAt
	switch {
	case *forDur != 0 && *until != "":
		return errors.New("give -for or -until, not both")
	case *forDur != 0:
		expires = now.Add(*forDur)
	case *until != "":
		if expires, err = time.Parse(time.RFC3339, *until); err != nil {
			return err
		}
	}
	if !expires.After(now) {
		return fmt.Errorf("the requested expiry %s has passed; give -for or -until", expires.Local().Format(time.DateTime))
	}
	machines := g.RequestedMachines
	if *machinesFlag != "" {
		machines = strings.Split(*machinesFlag, ",")
	}
	if machines, err = grantcert.NormalizeMachines(machines); err != nil {
		return err
	}

	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(g.PublicKey))
	if err != nil {
		return err
	}
	cert := grantcert.New(key, grantcert.Terms{
		GrantID:     g.ID,
		Serial:      uint64(g.Serial),
		Machines:    machines,
		ValidAfter:  now.Add(-grantcert.Backdate),
		ValidBefore: expires,
	})
	if err := grantcert.Sign(cert, ca); err != nil {
		return err
	}
	var out api.Grant
	if err := c.call("POST", "/api/grants/"+g.ID+"/approve", api.ApproveRequest{Certificate: grantcert.Format(cert)}, &out); err != nil {
		return err
	}
	fmt.Printf("Approved %s for %s until %s.\n", out.ID, strings.Join(out.Machines, ", "), out.ExpiresAt.Local().Format(time.DateTime))
	return nil
}

func decide(args []string, verb string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: writ %s ID [REASON...]", verb)
	}
	c, err := loadConfig()
	if err != nil {
		return err
	}
	reason := strings.Join(args[1:], " ")
	var body any = api.DenyRequest{Reason: reason}
	if verb == "revoke" {
		body = api.RevokeRequest{Reason: reason}
	}
	var out api.Grant
	if err := c.call("POST", "/api/grants/"+args[0]+"/"+verb, body, &out); err != nil {
		return err
	}
	fmt.Printf("%s is now %s.\n", out.ID, out.State)
	return nil
}

func (c config) call(method, path string, body, out any) error {
	var r io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, c.Server+path, r)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var e api.Error
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			return fmt.Errorf("%s: %s", resp.Status, e.Error)
		}
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(data)))
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}
