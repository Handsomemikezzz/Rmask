// Command rmask runs Rmask's local masking service.
//
//	rmask serve [flags]   run the service until interrupted
//	rmask env [--listen]  print the environment for LLM clients
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"rmask/local"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

const usage = `usage:
  rmask serve [--listen ADDR] [--data-dir DIR] [--anthropic-upstream URL] [--openai-upstream URL]
              [--audit FILE|-] [--deny-restore-tool NAME]... [--reject-unscanned-media] [--allow-non-loopback]
  rmask env [--listen ADDR]
`

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "serve":
		return serve(args[1:], stdout, stderr)
	case "env":
		return env(args[1:], stdout, stderr)
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return 0
	}
	fmt.Fprint(stderr, usage)
	return 2
}

type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(v string) error { *l = append(*l, v); return nil }

// defaultDataDir is <user config dir>/rmask-local (on macOS
// ~/Library/Application Support/rmask-local), separate from the app's data.
func defaultDataDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "rmask-local"), nil
}

func serve(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	listen := fs.String("listen", local.DefaultListen, "listen address (loopback only unless --allow-non-loopback)")
	dataDir := fs.String("data-dir", "", "data directory (default <user config dir>/rmask-local)")
	anthropic := fs.String("anthropic-upstream", local.DefaultAnthropicUpstream, "Anthropic API origin, without /v1")
	openai := fs.String("openai-upstream", local.DefaultOpenAIUpstream, "OpenAI API origin, without /v1")
	auditPath := fs.String("audit", "", "append audit lines (no values) to FILE, or - for stdout")
	var deny list
	fs.Var(&deny, "deny-restore-tool", "never restore the arguments of this tool (repeatable)")
	rejectMedia := fs.Bool("reject-unscanned-media", false, "refuse requests with images or documents that cannot be scanned")
	anyIP := fs.Bool("allow-non-loopback", false, "allow listening beyond loopback: anyone who reaches the port can use it")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 2
	}
	logger := slog.New(slog.NewTextHandler(stderr, nil))
	if *dataDir == "" {
		dir, err := defaultDataDir()
		if err != nil {
			fmt.Fprintln(stderr, "rmask: cannot find the user configuration directory; use --data-dir")
			return 1
		}
		*dataDir = dir
	}
	var auditOut io.Writer
	switch *auditPath {
	case "":
	case "-":
		auditOut = stdout
	default:
		f, err := os.OpenFile(*auditPath, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
		if err != nil {
			fmt.Fprintln(stderr, "rmask: cannot open the audit file")
			return 1
		}
		defer f.Close()
		auditOut = f
	}
	svc, err := local.New(local.Options{DataDir: *dataDir, Listen: *listen, AllowNonLoopback: *anyIP,
		AnthropicUpstream: *anthropic, OpenAIUpstream: *openai, KeyProvider: local.FileKeyProvider(filepath.Join(*dataDir, local.KeyFile)),
		RestoreDenyTools: deny, RejectUnscannedMedia: *rejectMedia, Audit: auditOut, Logger: logger})
	if err != nil {
		fmt.Fprintln(stderr, "rmask:", message(err))
		return 1
	}
	if *anyIP {
		logger.Warn("listening beyond loopback: anyone who can reach this port can send requests and receive restored values")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := svc.Start(); err != nil {
		_ = svc.Shutdown(context.Background())
		fmt.Fprintln(stderr, "rmask: cannot listen on", *listen)
		return 1
	}
	fmt.Fprintf(stderr, "rmask: serving on http://%s (data: %s)\n", svc.Addr(), *dataDir)
	printEnv(stderr, svc.Addr())
	if err := svc.Serve(ctx); err != nil {
		fmt.Fprintln(stderr, "rmask: shutdown failed:", message(err))
		return 1
	}
	return 0
}

// message is a fixed text for known errors; others are reported without
// detail, since a path or OS message is all they could add.
func message(err error) string {
	for _, known := range []error{local.ErrOptions, local.ErrNonLoopback, local.ErrPolicy, local.ErrLocked, local.ErrKeyMaterial,
		local.ErrKeyMissing, local.ErrStore} {
		if errors.Is(err, known) {
			return strings.TrimPrefix(known.Error(), "local: ")
		}
	}
	return "the data directory could not be opened"
}

func env(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("env", flag.ContinueOnError)
	fs.SetOutput(stderr)
	listen := fs.String("listen", local.DefaultListen, "the address rmask serve listens on")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 2
	}
	if _, _, err := net.SplitHostPort(*listen); err != nil {
		fmt.Fprintln(stderr, "rmask: invalid listen address")
		return 2
	}
	printEnv(stdout, *listen)
	return 0
}

func printEnv(w io.Writer, listen string) {
	fmt.Fprintf(w, "export ANTHROPIC_BASE_URL=http://%s\n", listen)
	fmt.Fprintf(w, "export OPENAI_BASE_URL=http://%s/v1\n", listen)
}
