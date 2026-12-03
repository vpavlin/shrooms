// shrooms-relay-advertise makes a public blind relay findable through Logos
// Messaging's service discovery (ADR-090).
//
// The relay itself stays as it is: static, stateless, no libp2p. This runs
// beside it, in its own container, with a Logos Core session whose
// libp2p_module registers the relay's UDP endpoint with the discovery DHT under
// /shrooms/blind-relay/1. An operator who doesn't want the relay found doesn't
// run this.
//
// It advertises only a relay that works: it probes the relay from outside, as
// a device would, before advertising and on a timer after, and withdraws the
// advert while the probe fails. A dead relay in the DHT costs every device that
// finds it a probe and a timeout.
//
// It also looks itself up, and reports how often it is found. That is a
// measurement, not a health check: on logos.test today a node finds its own
// record in about one lookup in five, and another host far less often
// (logos-libp2p-module#136), so "not found" says nothing about whether the
// advert is placed. Nor does the module's status, which latches "not
// responding" on healthy nodes (logos-libp2p-module#134). What restarts this is
// the session dying, which a call tells us directly.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/vpavlin/shrooms/internal/relaydisco"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "shrooms-relay-advertise:", err)
		os.Exit(1)
	}
}

type config struct {
	relay        netip.AddrPort // the relay's public UDP endpoint, as devices dial it
	probeAt      string         // where to probe it from here
	relayBin     string         // shrooms-relay, for -probe
	logosctl     string
	session      string
	module       string // libp2p_module .lgx
	libp2pPort   int
	publicIP     netip.Addr
	bootstrap    string // file with the network's Kad bootstrap nodes; empty for logos.test
	statusAddr   string
	probeEvery   time.Duration
	lookupEvery  time.Duration
	startTimeout time.Duration
}

func parse() (config, error) {
	// Environment fallbacks for the same reason as the relay's: compose, Akash
	// and k8s pass configuration as environment.
	fs := flag.NewFlagSet("shrooms-relay-advertise", flag.ExitOnError)
	relay := fs.String("relay", os.Getenv("SHROOMS_RELAY_PUBLIC"),
		"the relay's public UDP endpoint, ip:port, exactly as devices should dial it")
	probeAt := fs.String("probe-at", os.Getenv("SHROOMS_RELAY_PROBE_AT"),
		"where to probe the relay from here (default: the public endpoint)")
	relayBin := fs.String("relay-bin", envOr("SHROOMS_RELAY_BIN", "shrooms-relay"), "the shrooms-relay binary, for its -probe")
	logosctl := fs.String("logosctl", envOr("LOGOSCTL", "logosctl"), "the logosctl binary")
	session := fs.String("session", envOr("LOGOSCTL_CONFIG_DIR", filepath.Join(os.TempDir(), "relay-advertise")),
		"the Logos Core session directory; nothing in it needs to survive a restart")
	module := fs.String("module", os.Getenv("LIBP2P_MODULE_LGX"), "libp2p_module .lgx to install into the session")
	libp2pPort := fs.Int("libp2p-port", envInt("SHROOMS_ADVERTISE_LIBP2P_PORT", 9102),
		"TCP port of the libp2p node; must be reachable from the internet")
	publicIP := fs.String("public-ip", os.Getenv("SHROOMS_ADVERTISE_PUBLIC_IP"),
		"the libp2p node's public IP (default: the relay's)")
	bootstrap := fs.String("bootstrap", os.Getenv("SHROOMS_ADVERTISE_BOOTSTRAP"),
		"JSON file with the network's Kad bootstrap nodes (default: logos.test)")
	statusAddr := fs.String("status", envOr("SHROOMS_ADVERTISE_STATUS", "127.0.0.1:9103"),
		"where to serve GET /status; empty to turn it off")
	probeEvery := fs.Duration("probe-every", 10*time.Minute, "how often to probe the relay")
	lookupEvery := fs.Duration("lookup-every", 5*time.Minute, "how often to look this relay up, for the numbers")
	if err := fs.Parse(os.Args[1:]); err != nil {
		return config{}, err
	}

	c := config{probeAt: *probeAt, relayBin: *relayBin, logosctl: *logosctl, session: *session,
		module: *module, libp2pPort: *libp2pPort, bootstrap: *bootstrap, statusAddr: *statusAddr,
		probeEvery: *probeEvery, lookupEvery: *lookupEvery, startTimeout: 60 * time.Second}
	var err error
	if c.relay, err = netip.ParseAddrPort(*relay); err != nil {
		return c, fmt.Errorf("-relay %q: want the public ip:port devices dial (no names: the record carries an address): %v", *relay, err)
	}
	if !public(c.relay.Addr()) {
		return c, fmt.Errorf("-relay %s is not a public address; only a relay devices can reach from anywhere should advertise", c.relay.Addr())
	}
	if c.probeAt == "" {
		c.probeAt = c.relay.String()
	}
	c.publicIP = c.relay.Addr()
	if *publicIP != "" {
		if c.publicIP, err = netip.ParseAddr(*publicIP); err != nil {
			return c, fmt.Errorf("-public-ip: %v", err)
		}
	}
	if c.module == "" {
		return c, errors.New("-module: the libp2p_module .lgx is required")
	}
	return c, nil
}

func public(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsGlobalUnicast() && !a.IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(a)
}

func run() error {
	c, err := parse()
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st := &status{Relay: c.relay.String(), Service: relaydisco.ServiceID}
	if c.statusAddr != "" {
		if err := serveStatus(c.statusAddr, st, log); err != nil {
			return err
		}
	}

	daemon, err := startSession(ctx, c, log)
	if err != nil {
		return err
	}
	s := &relaydisco.Session{Bin: c.logosctl, Dir: c.session}
	if err := bringUp(ctx, s, c); err != nil {
		return err
	}
	peer, err := s.PeerID(ctx)
	if err != nil {
		return err
	}
	st.set(func(st *status) { st.PeerID = peer })
	log.Info("libp2p up", "peer", peer, "port", c.libp2pPort, "relay", c.relay)

	a := &advertiser{c: c, s: s, st: st, log: log, peer: peer}
	return a.loop(ctx, daemon)
}

// startSession starts the Logos Core daemon for this process alone. The libp2p
// configuration goes in the environment because libp2p_module reads it only
// as it loads: once the module has made its default node, createNode refuses.
func startSession(ctx context.Context, c config, log *slog.Logger) (<-chan error, error) {
	if err := os.MkdirAll(c.session, 0o700); err != nil {
		return nil, err
	}
	cfg, err := libp2pConfig(c)
	if err != nil {
		return nil, err
	}
	cfgPath := filepath.Join(c.session, "libp2p.json")
	if err := os.WriteFile(cfgPath, cfg, 0o600); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, c.logosctl, "-D")
	cmd.Env = append(os.Environ(), "LOGOSCTL_CONFIG_DIR="+c.session, "LIBP2P_MODULE_CONFIG="+cfgPath)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting logosctl: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	deadline := time.Now().Add(c.startTimeout)
	for {
		status := exec.CommandContext(ctx, c.logosctl, "status")
		status.Env = append(os.Environ(), "LOGOSCTL_CONFIG_DIR="+c.session)
		if status.Run() == nil {
			return done, nil
		}
		select {
		case err := <-done:
			return nil, fmt.Errorf("logosctl daemon exited while starting: %v", err)
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
		if time.Now().After(deadline) {
			return nil, errors.New("logosctl daemon did not answer within a minute")
		}
		log.Debug("waiting for the logos core daemon")
	}
}

// bringUp installs and starts libp2p_module with discovery.
func bringUp(ctx context.Context, s *relaydisco.Session, c config) error {
	steps := [][]string{
		{"package", "install", "-y", "--file", c.module},
		{"module", "load", "libp2p_module"},
	}
	for _, args := range steps {
		cmd := exec.CommandContext(ctx, c.logosctl, append([]string{"-j"}, args...)...)
		cmd.Env = append(os.Environ(), "LOGOSCTL_CONFIG_DIR="+c.session)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("logosctl %v: %v: %s", args, err, firstLine(string(out)))
		}
	}
	for _, m := range []string{"start", "discoStart"} {
		if _, err := s.Call(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

type advertiser struct {
	c    config
	s    *relaydisco.Session
	st   *status
	log  *slog.Logger
	peer string

	advertising bool
}

func (a *advertiser) loop(ctx context.Context, daemon <-chan error) error {
	probeT := time.NewTimer(0)
	lookupT := time.NewTimer(a.c.lookupEvery)
	defer probeT.Stop()
	defer lookupT.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-daemon:
			return fmt.Errorf("logos core daemon exited: %v", err)
		case <-probeT.C:
			if err := a.probe(ctx); err != nil {
				return err
			}
			probeT.Reset(a.c.probeEvery)
		case <-lookupT.C:
			if err := a.lookup(ctx); err != nil {
				return err
			}
			lookupT.Reset(a.c.lookupEvery)
		}
	}
}

// probe checks the relay the way a device would and starts or withdraws the
// advert to match. A failed call into the session ends the process, and
// whatever runs it starts a fresh one: a half-configured advert is worse than
// a restart.
func (a *advertiser) probe(ctx context.Context) error {
	pctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, perr := exec.CommandContext(pctx, a.c.relayBin, "-probe", a.c.probeAt).CombinedOutput()
	now := time.Now()
	a.st.set(func(st *status) {
		st.LastProbe = now
		st.RelayOK = perr == nil
		st.ProbeError = ""
		if perr != nil {
			st.ProbeError = lastLine(string(out))
		}
	})
	switch {
	case perr == nil && !a.advertising:
		return a.start(ctx)
	case perr != nil && a.advertising:
		a.log.Warn("relay probe failed; withdrawing the advert", "err", lastLine(string(out)))
		if _, err := a.s.Call(ctx, "discoStopAdvertising", relaydisco.Str(relaydisco.ServiceID)); err != nil {
			return err
		}
		a.advertising = false
		a.st.set(func(st *status) { st.Advertising = false })
	case perr != nil:
		a.log.Warn("relay probe failed; not advertising", "err", lastLine(string(out)))
	}
	return nil
}

func (a *advertiser) start(ctx context.Context) error {
	addr, err := relaydisco.UDPMultiaddr(a.c.relay)
	if err != nil {
		return err
	}
	data := relaydisco.Data{Open: true}.Encode()
	// Unix time as the sequence number: it grows across restarts without
	// keeping state, and a registrar keeps the record with the larger one.
	rec, err := a.s.CreateRecord(ctx, addr, data, uint64(time.Now().Unix()))
	if err != nil {
		return err
	}
	if err := a.s.Advertise(ctx, data, rec); err != nil {
		return err
	}
	a.advertising = true
	now := time.Now()
	a.st.set(func(st *status) { st.Advertising, st.AdvertisingSince = true, now })
	a.log.Info("advertising", "service", relaydisco.ServiceID, "addr", addr)
	return nil
}

func (a *advertiser) lookup(ctx context.Context) error {
	if !a.advertising {
		return nil
	}
	start := time.Now()
	found, err := a.s.Lookup(ctx)
	took := time.Since(start)
	if errors.Is(err, relaydisco.ErrNoDaemon) {
		return err
	}
	self := false
	for _, f := range found {
		if f.PeerID == a.peer {
			self = true
		}
	}
	a.st.set(func(st *status) {
		st.Lookups++
		st.Others = 0
		for _, f := range found {
			if f.PeerID != a.peer {
				st.Others++
			}
		}
		if self {
			st.FoundSelf++
			st.LastFoundSelf = start
		}
	})
	a.log.Info("self lookup", "found_self", self, "relays", len(found), "took", took.Round(100*time.Millisecond), "err", err)
	return nil
}

// status is what GET /status answers: the relay operator's view of whether
// devices can find this relay.
type status struct {
	mu sync.Mutex

	Relay            string    `json:"relay"`
	Service          string    `json:"service"`
	PeerID           string    `json:"peer_id,omitempty"`
	RelayOK          bool      `json:"relay_ok"`
	ProbeError       string    `json:"probe_error,omitempty"`
	LastProbe        time.Time `json:"last_probe,omitzero"`
	Advertising      bool      `json:"advertising"`
	AdvertisingSince time.Time `json:"advertising_since,omitzero"`
	// Lookups and FoundSelf: how often this node finds its own record. One in
	// five is normal on logos.test today; see the package comment.
	Lookups       int       `json:"self_lookups"`
	FoundSelf     int       `json:"self_found"`
	LastFoundSelf time.Time `json:"last_found_self,omitzero"`
	// Others is how many other relays the last lookup returned.
	Others int `json:"other_relays_last_lookup"`
}

func (s *status) set(f func(*status)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

func serveStatus(addr string, st *status, log *slog.Logger) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("status listener: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		st.mu.Lock()
		b, _ := json.MarshalIndent(st, "", "  ")
		st.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(append(b, '\n'))
	})
	go func() {
		if err := http.Serve(ln, mux); err != nil {
			log.Error("status server", "err", err)
		}
	}()
	return nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return n
	}
	return def
}

func firstLine(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			return s[:i]
		}
	}
	return s
}

func lastLine(s string) string {
	for len(s) > 0 && s[len(s)-1] == '\n' {
		s = s[:len(s)-1]
	}
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '\n' {
			return s[i+1:]
		}
	}
	return s
}
