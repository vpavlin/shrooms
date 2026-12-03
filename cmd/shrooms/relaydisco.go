package main

import (
	"context"
	"log/slog"
	"net/netip"
	"path/filepath"
	"sync"
	"time"

	"github.com/vpavlin/shrooms/internal/relaydisco"
	"github.com/vpavlin/shrooms/internal/state"
)

// Looking up public blind relays (ADR-090), for the meshes that want one.
//
// The session is the daemon's own Logos Core session (ADR-089), started the
// first time a mesh wants a lookup and kept after: starting it costs a minute
// and the DHT warms up while it runs. Lookups for a relay are a background
// search: most of them fail today (logos-libp2p-module#136), so one runs a
// minute while any mesh wants a relay, and what is found goes to every mesh
// that wants one.

// lookupEvery is the pace while a mesh wants a relay.
const lookupEvery = time.Minute

// relayLookups is what status shows of the search.
type relayLookups struct {
	mu        sync.Mutex
	Tried     int       `json:"tried"`
	Found     int       `json:"found"` // lookups that returned at least one relay
	LastTry   time.Time `json:"last_try,omitzero"`
	LastFound time.Time `json:"last_found,omitzero"`
	Started   time.Time `json:"session_started,omitzero"`
	LastError string    `json:"last_error,omitempty"`
}

var lookups relayLookups

func (l *relayLookups) snapshot() *relayLookups {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.Started.IsZero() && l.Tried == 0 && l.LastError == "" {
		return nil
	}
	return &relayLookups{Tried: l.Tried, Found: l.Found, LastTry: l.LastTry,
		LastFound: l.LastFound, Started: l.Started, LastError: l.LastError}
}

func (l *relayLookups) note(f func(*relayLookups)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f(l)
}

// runRelayDiscovery looks relays up for the meshes that want them, until ctx
// ends. A device not given a session (relay_discovery_logosctl and
// relay_discovery_module) does nothing here, and still uses the relays its
// peers name.
func runRelayDiscovery(ctx context.Context, log *slog.Logger, cfg state.Config, stateDir string, instances []*instance) {
	if cfg.RelayDiscoveryLogosctl == "" || cfg.RelayDiscoveryModule == "" {
		return
	}
	var (
		s    *relaydisco.Session
		done <-chan error
	)
	t := time.NewTicker(lookupEvery)
	defer t.Stop()
	for {
		now := time.Now()
		var want []*instance
		for _, in := range instances {
			if in.mesh.WantsRelayLookup(now) {
				want = append(want, in)
			}
		}
		if len(want) > 0 && s == nil {
			var err error
			log.Info("starting a Logos Core session to look up blind relays")
			s, done, err = relaydisco.Start(ctx, relaydisco.Options{
				Logosctl: cfg.RelayDiscoveryLogosctl,
				Module:   cfg.RelayDiscoveryModule,
				Dir:      filepath.Join(stateDir, "relay-discovery"),
			})
			if err != nil {
				log.Warn("could not start the relay discovery session", "err", err)
				lookups.note(func(l *relayLookups) { l.LastError = err.Error() })
				s = nil
			} else {
				lookups.note(func(l *relayLookups) { l.Started, l.LastError = time.Now(), "" })
				if err := s.RegisterInterest(ctx); err != nil {
					log.Debug("could not register interest in relays", "err", err)
				}
			}
		}
		if len(want) > 0 && s != nil {
			found := lookupRelays(ctx, log, s)
			for _, in := range want {
				in.mesh.SetFoundRelays(found)
			}
		}
		select {
		case <-ctx.Done():
			return
		case err := <-done:
			log.Warn("the relay discovery session stopped; starting it again when wanted", "err", err)
			lookups.note(func(l *relayLookups) { l.LastError = "session stopped" })
			s, done = nil, nil
		case <-t.C:
		}
	}
}

// lookupRelays runs one lookup and returns the open relays it found, by their
// UDP endpoint. Anything else in a record (a TCP address, a relay asking for a
// token, a version this build does not know) is skipped: the record is a
// stranger's.
func lookupRelays(ctx context.Context, log *slog.Logger, s *relaydisco.Session) []netip.AddrPort {
	start := time.Now()
	recs, err := s.Lookup(ctx)
	var out []netip.AddrPort
	for _, r := range recs {
		d, derr := relaydisco.DecodeData(r.Data)
		if derr != nil || !d.Open {
			continue
		}
		for _, a := range r.Addrs {
			if ap, perr := relaydisco.ParseUDPMultiaddr(a); perr == nil {
				out = append(out, ap)
			}
		}
	}
	lookups.note(func(l *relayLookups) {
		l.Tried++
		l.LastTry = start
		if len(out) > 0 {
			l.Found++
			l.LastFound = start
		}
	})
	log.Info("relay lookup", "found", out, "took", time.Since(start).Round(100*time.Millisecond), "err", err)
	return out
}
