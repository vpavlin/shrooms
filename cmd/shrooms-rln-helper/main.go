// Command shrooms-rln-helper answers the daemon's RLN proofs (rln_helper in its
// config) from rln_module in a logosctl session on the host (ADR-086).
package main

import (
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"

	"github.com/vpavlin/shrooms/internal/rln"
)

// logos.test's relay registry and Delivery's RLN application scope, as
// logos-delivery-module's built-in preset names them (rln_presets.cpp): the
// registry the fleet's nodes attach proofs for.
const (
	logosTestRelayRegistry = "logos:testnet:e72240617cdefc92c4f7ec302bbc0127e74ea426ec5680fcea4ba3058071c834"
	deliveryRLNIdentifier  = "5e269b6a19fce081f5808b13442dcbc3522197638dd38df5a28bc4e55236b977"
)

// shrooms-rln-helper serves the daemon's RLN questions from a logosctl session
// with rln_module (ADR-086, stage 2). It runs on the host, as the user who owns
// the session, because the daemon's container cannot reach that session
// itself. A program of its own, not a `shrooms` subcommand: shrooms links the
// delivery library, which exists only inside the daemon's image, and this has
// to run outside it (CGO_ENABLED=0).
func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("shrooms-rln-helper", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:7390", "address the daemon's rln_helper names; loopback only")
	bin := fs.String("logosctl", "logosctl", "the logosctl binary")
	session := fs.String("session", defaultLogosctlSession(), "the logosctl session where rln_module runs (LOGOSCTL_CONFIG_DIR)")
	registry := fs.String("registry", logosTestRelayRegistry, "RLN registry, CAIP-10")
	identifier := fs.String("identifier", deliveryRLNIdentifier, "RLN application scope, 64 hex")
	upScript := fs.String("up-script", "", "run when the session or rln_module is missing (load, unlock, start), then retry once; at most every 30s")
	verbose := fs.Bool("v", false, "log every request")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: shrooms-rln-helper [flags]\n\n"+
			"Answers the daemon's RLN proofs (rln_helper in its config) through\n"+
			"rln_module in a logosctl session, which must be running, with the\n"+
			"module's keystore unlocked and its registry started.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	// Anyone who can reach it can spend this node's per-epoch quota, so it
	// stays on loopback: the daemon shares the host's network.
	host, _, err := net.SplitHostPort(*listen)
	if err != nil {
		return fmt.Errorf("--listen: %w", err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("--listen %s: the helper only listens on loopback", *listen)
	}
	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	log.Info("rln helper", "listen", ln.Addr(), "session", *session, "registry", *registry)
	return rln.Serve(ln, &rln.Logosctl{
		Bin: *bin, SessionDir: *session, Registry: *registry, Identifier: *identifier,
		UpScript: *upScript,
	}, log)
}

func defaultLogosctlSession() string {
	if d := os.Getenv("LOGOSCTL_CONFIG_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".logosctl")
}
