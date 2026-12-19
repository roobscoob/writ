// writ-server serves the MCP endpoint and the approver API, and administers
// the database it keeps them in.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/roobscoob/writ/internal/grantcert"
	"github.com/roobscoob/writ/internal/server"
	"github.com/roobscoob/writ/internal/store"
	"golang.org/x/crypto/ssh"
)

const usage = `usage: writ-server [-db PATH] COMMAND

  serve [-listen ADDR] [-max-duration DUR] [-fcm-service-account FILE]
        [-public-listen ADDR -public-url URL] [-dl-dir DIR]
  agent add [-url SERVER_URL] NAME    print a new agent's MCP token
  agent list
  agent revoke NAME
  approver pair NAME                  print a one-time code for a device to pair with
  approver list
  approver revoke NAME
  machine add [-port N] [-host-key LINE] NAME ADDRESS   print the machine's outpost token
  machine token NAME                  replace the machine's outpost token
  machine describe NAME TEXT...       say what it is and what you call it, for agents
  machine list
  machine rm NAME

The database defaults to $WRIT_DB, or writ.db.
`

func main() {
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	dbPath := flag.String("db", envOr("WRIT_DB", "writ.db"), "database path")
	flag.Parse()
	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	st, err := store.Open(*dbPath)
	if err != nil {
		fatal(err)
	}
	defer st.Close()

	args := flag.Args()
	ctx := context.Background()
	switch strings.Join(args[:min(2, len(args))], " ") {
	case "agent add":
		err = agentAdd(ctx, st, args[2:])
	case "agent list":
		err = agentList(ctx, st)
	case "agent revoke":
		err = withName(args[2:], func(name string) error { return st.RevokeAgent(ctx, name) })
	case "approver pair":
		err = withName(args[2:], func(name string) error { return approverPair(ctx, st, name) })
	case "approver list":
		err = approverList(ctx, st)
	case "approver revoke":
		err = withName(args[2:], func(name string) error { return st.RevokeApprover(ctx, name) })
	case "machine add":
		err = machineAdd(ctx, st, args[2:])
	case "machine describe":
		if len(args) < 4 {
			err = errors.New("usage: machine describe NAME TEXT...")
		} else {
			err = st.SetMachineDescription(ctx, args[2], strings.Join(args[3:], " "))
		}
	case "machine token":
		err = withName(args[2:], func(name string) error { return printOutpostToken(ctx, st, name) })
	case "machine list":
		err = machineList(ctx, st)
	case "machine rm":
		err = withName(args[2:], func(name string) error { return st.RemoveMachine(ctx, name) })
	default:
		if args[0] == "serve" {
			err = serve(st, args[1:])
		} else {
			flag.Usage()
			os.Exit(2)
		}
	}
	if err != nil {
		fatal(err)
	}
}

func serve(st *store.Store, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:8080", "address to listen on (everything: for the tailnet)")
	maxDuration := fs.Duration("max-duration", 7*24*time.Hour, "longest access an agent may ask for")
	fcmKey := fs.String("fcm-service-account", os.Getenv("WRIT_FCM_SERVICE_ACCOUNT"), "Firebase service account key (JSON) for push notifications")
	publicListen := fs.String("public-listen", os.Getenv("WRIT_PUBLIC_LISTEN"),
		"address for the public side: /mcp, the SSH relay and downloads only (off if empty)")
	publicURL := fs.String("public-url", os.Getenv("WRIT_PUBLIC_URL"), "the public side's URL, e.g. https://writ-mcp.hall.ly")
	dlDir := fs.String("dl-dir", os.Getenv("WRIT_DL_DIR"), "directory with the static ssh and ssh-keygen to serve at /dl/")
	fs.Parse(args)
	if (*publicListen == "") != (*publicURL == "") {
		return errors.New("give -public-listen and -public-url together")
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	opts := server.Options{MaxDuration: *maxDuration, Logger: logger, PublicURL: *publicURL, DLDir: *dlDir}
	if *fcmKey != "" {
		data, err := os.ReadFile(*fcmKey)
		if err != nil {
			return err
		}
		fcm, err := server.NewFCM(context.Background(), data, st, logger)
		if err != nil {
			return fmt.Errorf("FCM: %w", err)
		}
		opts.Notifier = server.WithPush(logger, fcm)
		logger.Info("push notifications on")
	}
	srv := server.New(st, opts)
	servers := []*http.Server{{Addr: *listen, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}}
	if *publicListen != "" {
		servers = append(servers, &http.Server{Addr: *publicListen, Handler: srv.PublicHandler(), ReadHeaderTimeout: 10 * time.Second})
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errs := make(chan error, len(servers))
	for _, hs := range servers {
		logger.Info("listening", "addr", hs.Addr, "public", hs.Addr == *publicListen)
		go func() {
			if err := hs.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				errs <- err
			}
		}()
	}
	var err error
	select {
	case <-ctx.Done():
	case err = <-errs:
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, hs := range servers {
		hs.Shutdown(shutdown)
	}
	return err
}

func agentAdd(ctx context.Context, st *store.Store, args []string) error {
	fs := flag.NewFlagSet("agent add", flag.ExitOnError)
	url := fs.String("url", "<server-url>", "the server's URL, for the printed setup command")
	fs.Parse(args)
	if fs.NArg() != 1 {
		return errors.New("usage: agent add [-url SERVER_URL] NAME")
	}
	a, token, err := st.CreateAgent(ctx, fs.Arg(0))
	if err != nil {
		return err
	}
	fmt.Printf("Agent %q added. Its token is shown only once:\n\n  %s\n\n", a.Name, token)
	fmt.Printf("For Claude Code:\n\n  claude mcp add --transport http writ %s/mcp --header \"Authorization: Bearer %s\"\n",
		strings.TrimSuffix(*url, "/"), token)
	return nil
}

func agentList(ctx context.Context, st *store.Store) error {
	agents, err := st.ListAgents(ctx)
	if err != nil {
		return err
	}
	w := table("NAME", "CREATED", "REVOKED")
	for _, a := range agents {
		fmt.Fprintf(w, "%s\t%s\t%s\n", a.Name, day(a.CreatedAt), day(a.RevokedAt))
	}
	return w.Flush()
}

func approverPair(ctx context.Context, st *store.Store, name string) error {
	code, err := st.CreatePairingCode(ctx, name, 10*time.Minute)
	if err != nil {
		return err
	}
	fmt.Printf("Pairing code for approver %q, good for 10 minutes:\n\n  %s\n\n", name, code)
	fmt.Println("From the writ CLI: writ pair <server-url> " + code)
	return nil
}

func approverList(ctx context.Context, st *store.Store) error {
	approvers, err := st.ListApprovers(ctx)
	if err != nil {
		return err
	}
	w := table("NAME", "CA KEY", "PUSH", "CREATED", "REVOKED")
	for _, a := range approvers {
		fingerprint := "?"
		if key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(a.CAKey)); err == nil {
			fingerprint = key.Type() + " " + ssh.FingerprintSHA256(key)
		}
		push := "no"
		if a.PushToken != "" {
			push = "yes"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", a.Name, fingerprint, push, day(a.CreatedAt), day(a.RevokedAt))
	}
	return w.Flush()
}

func machineAdd(ctx context.Context, st *store.Store, args []string) error {
	fs := flag.NewFlagSet("machine add", flag.ExitOnError)
	port := fs.Int("port", 2222, "the outpost's SSH port")
	hostKey := fs.String("host-key", "", "the outpost's host key, in authorized_keys form")
	fs.Parse(args)
	if fs.NArg() != 2 {
		return errors.New("usage: machine add [-port N] [-host-key LINE] NAME ADDRESS")
	}
	name, address := fs.Arg(0), fs.Arg(1)
	if err := grantcert.CheckMachineName(name); err != nil {
		return err
	}
	if *hostKey != "" {
		key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(*hostKey))
		if err != nil {
			return fmt.Errorf("host key: %w", err)
		}
		*hostKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	}
	if err := st.PutMachine(ctx, store.Machine{Name: name, Address: address, Port: *port, HostKey: *hostKey}); err != nil {
		return err
	}
	return printOutpostToken(ctx, st, name)
}

func printOutpostToken(ctx context.Context, st *store.Store, name string) error {
	token, err := st.NewOutpostToken(ctx, name)
	if err != nil {
		return err
	}
	fmt.Printf("Outpost token for %q, shown only once (put it in the outpost's config):\n\n  %s\n", name, token)
	return nil
}

func machineList(ctx context.Context, st *store.Store) error {
	machines, err := st.ListMachines(ctx)
	if err != nil {
		return err
	}
	w := table("NAME", "ADDRESS", "PORT", "HOST KEY", "LAST SEEN", "DESCRIPTION")
	for _, m := range machines {
		hostKey := "-"
		if key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(m.HostKey)); err == nil {
			hostKey = key.Type() + " " + ssh.FingerprintSHA256(key)
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\t%s\n", m.Name, m.Address, m.Port, hostKey, day(m.LastSeenAt), m.Description)
	}
	return w.Flush()
}

func withName(args []string, f func(string) error) error {
	if len(args) != 1 {
		return errors.New("expected one NAME")
	}
	return f(args[0])
}

func table(headers ...string) *tabwriter.Writer {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, strings.Join(headers, "\t"))
	return w
}

func day(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Local().Format("2006-01-02 15:04")
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "writ-server:", err)
	os.Exit(1)
}
