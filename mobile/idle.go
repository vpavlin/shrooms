package mobile

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/vpavlin/shrooms/internal/state"
)

// An idle phone (ADR-092): the decision, on this side; what idle stops is the
// mesh's (internal/mesh/idle.go).
//
// Idle means the screen has been off for IdleAfter and nothing has used the
// mesh for IdleAfter: no packet between the apps and any mesh, in either
// direction. It ends at once on the first such packet (the mux wakes us), on
// the screen coming on, or on a network change. A person on "Stay connected"
// never goes idle.
//
// Not yet: stopping the delivery node while idle. Restarting it inside a
// session has crashed the library before (see StopForRestart), so that waits
// for its own test on the phone.

// IdleAfter is how long the screen must be off and the mesh unused.
const IdleAfter = 5 * time.Minute

// idleCheck is how often the watcher looks. It only reads two clocks.
const idleCheck = 30 * time.Second

var screen = struct {
	sync.Mutex
	on    bool
	since time.Time
}{on: true, since: time.Now()}

// SetScreenOn tells the mesh whether the screen is on. The screen coming on
// ends idle at once: someone is about to use the phone.
func SetScreenOn(on bool) {
	screen.Lock()
	changed := screen.on != on
	if changed {
		screen.on, screen.since = on, time.Now()
	}
	screen.Unlock()
	if changed && on {
		wake("screen on")
	}
}

// StayConnected reports whether idle is turned off for this device.
func StayConnected(configDir string) bool {
	cfg, _, err := load(configDir)
	return err == nil && cfg.StayConnected
}

// SetStayConnected turns idle off (true) or back on (false). It applies at
// once to a running session.
func SetStayConnected(configDir string, on bool) error {
	cfg, _, err := load(configDir)
	if err != nil {
		return err
	}
	cfg.StayConnected = on
	cfgPath, _ := paths(configDir)
	if err := state.WriteConfig(cfgPath, cfg); err != nil {
		return err
	}
	mu.Lock()
	if s := running; s != nil {
		s.stayConnected = on
	}
	mu.Unlock()
	if on {
		wake("stay connected")
	}
	return nil
}

// shouldIdle is the rule. Pure, for the tests.
func shouldIdle(now time.Time, screenOn bool, screenSince, lastActive time.Time, stay bool) bool {
	if stay || screenOn {
		return false
	}
	return now.Sub(screenSince) >= IdleAfter && now.Sub(lastActive) >= IdleAfter
}

// watchIdle puts the session's meshes to sleep when the rule says so.
func watchIdle(ctx context.Context, s *session, log *slog.Logger) {
	t := time.NewTicker(idleCheck)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			screen.Lock()
			on, since := screen.on, screen.since
			screen.Unlock()
			mu.Lock()
			stay := s.stayConnected
			mu.Unlock()
			// A session that has just started counts as active.
			last := s.mux.LastActive()
			if last.Before(s.started) {
				last = s.started
			}
			if shouldIdle(now, on, since, last, stay) {
				sleep(s, log)
			}
		}
	}
}

// sleep puts every mesh of the session to sleep, and arms the mux to wake
// them on the next packet.
func sleep(s *session, log *slog.Logger) {
	if !s.idle.CompareAndSwap(false, true) {
		return
	}
	log.Info("idle: screen off and the mesh unused", "after", IdleAfter)
	for _, in := range s.instances {
		in.mesh.SetIdle(true)
	}
	s.mux.Sleep(func() { wake("traffic") })
}

// wake ends idle on the running session, if any.
func wake(why string) {
	mu.Lock()
	s := running
	mu.Unlock()
	if s == nil {
		return
	}
	s.mux.Awake()
	if !s.idle.CompareAndSwap(true, false) {
		return
	}
	if s.log != nil {
		s.log.Info("awake", "why", why)
	}
	for _, in := range s.instances {
		in.mesh.SetIdle(false)
	}
}
