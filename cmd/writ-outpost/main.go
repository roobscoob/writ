// writ-outpost is writ's SSH server for one machine. See internal/outpost.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/roobscoob/writ/internal/outpost"
	"golang.org/x/crypto/ssh"
)

const usage = `usage: writ-outpost -config PATH [-log FILE] [run | host-key]

  run        serve (the default; also how the Windows service starts it)
  host-key   print the host public key, making it if need be
`

func main() {
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	configPath := flag.String("config", "", "config file")
	logPath := flag.String("log", "", "log to this file instead of stderr")
	flag.Parse()
	if *configPath == "" {
		flag.Usage()
		os.Exit(2)
	}

	var logOut io.Writer = os.Stderr
	if *logPath != "" {
		f, err := os.OpenFile(*logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			fatal(err)
		}
		defer f.Close()
		logOut = f
	}
	log := slog.New(slog.NewTextHandler(logOut, nil))

	cfg, err := outpost.LoadConfig(*configPath)
	if err != nil {
		fatal(err)
	}
	switch flag.Arg(0) {
	case "host-key":
		key, err := outpost.LoadOrCreateHostKey(cfg.HostKeyFile)
		if err != nil {
			fatal(err)
		}
		fmt.Print(string(ssh.MarshalAuthorizedKey(key.PublicKey())))
		return
	case "", "run":
	default:
		flag.Usage()
		os.Exit(2)
	}

	o, err := outpost.New(cfg, log)
	if err != nil {
		fatal(err)
	}
	if handled, err := runAsService(o.Run); handled {
		if err != nil {
			log.Error("service", "err", err)
			os.Exit(1)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := o.Run(ctx); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "writ-outpost:", err)
	os.Exit(1)
}
