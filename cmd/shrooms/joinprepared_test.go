package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vpavlin/shrooms/internal/identity"
	"github.com/vpavlin/shrooms/internal/state"
)

// A machine set up with `prepare` and then edited — an entry node added, the
// delivery port pinned — must still say all of it after the invite is
// redeemed. joinHere used to write a fresh default config, so everything but
// the mesh went: on 2026-12-03 an Orange Pi prepared with entry_nodes pointing
// at a LAN hub joined, lost the line, and sat on the public fleet alone with
// "rendezvous: nothing has arrived yet".
func TestJoiningKeepsWhatPrepareWrote(t *testing.T) {
	hub := "/ip4/192.168.68.64/tcp/30304/p2p/16Uiu2HAm77bsZpcvsMnB89CmeCLmSmkDNQ87NZXuk7qSuYrVMeAZ"
	prepared := func(t *testing.T) (cfgPath, stateDir string, st *state.State) {
		t.Helper()
		dir := t.TempDir()
		cfgPath = filepath.Join(dir, "config.toml")
		stateDir = filepath.Join(dir, "state")
		cfg := state.DefaultConfig()
		cfg.Name = "nas"
		cfg.ListenPort = 51821
		cfg.Relay = true
		cfg.Advertise = []string{"203.0.113.7:51821"}
		cfg.NetworkKey = state.KeyPlaceholder
		cfg.EntryNodes = []string{hub}
		cfg.DeliveryPort = 30304
		cfg.NameServers = []string{"192.168.68.67"}
		if err := state.WriteConfig(cfgPath, cfg); err != nil {
			t.Fatal(err)
		}
		st, err := state.LoadOrCreateState(stateDir)
		if err != nil {
			t.Fatal(err)
		}
		return cfgPath, stateDir, st
	}
	join := func(t *testing.T, cfgPath, stateDir string, st *state.State, name string, port uint16, advertise string, relay *bool) state.Config {
		t.Helper()
		i := newInviter(t, "home")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := joinHere(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), i,
			cfgPath, st, stateDir, i.s.String(), "", name, "", port, advertise, relay); err != nil {
			t.Fatalf("join: %v", err)
		}
		cfg, err := state.LoadConfig(cfgPath)
		if err != nil {
			t.Fatalf("the config join wrote does not load: %v", err)
		}
		return cfg
	}

	t.Run("nothing typed at join", func(t *testing.T) {
		cfgPath, stateDir, st := prepared(t)
		cfg := join(t, cfgPath, stateDir, st, "", 0, "", nil)

		if !slices.Equal(cfg.EntryNodes, []string{hub}) {
			t.Errorf("entry_nodes = %v, want the hub prepare's config named", cfg.EntryNodes)
		}
		if cfg.DeliveryPort != 30304 {
			t.Errorf("delivery_port = %d, want 30304", cfg.DeliveryPort)
		}
		if !slices.Equal(cfg.NameServers, []string{"192.168.68.67"}) {
			t.Errorf("name_servers = %v", cfg.NameServers)
		}
		if cfg.Name != "nas" {
			t.Errorf("name = %q, want the one prepare was given", cfg.Name)
		}
		if !slices.Equal(cfg.Advertise, []string{"203.0.113.7:51821"}) {
			t.Errorf("advertise = %v", cfg.Advertise)
		}
		m, ok := cfg.MeshSet["home"]
		if !ok {
			t.Fatalf("no mesh named home in %v", cfg.MeshSet)
		}
		if m.ListenPort != 51821 {
			t.Errorf("port = %d, want prepare's 51821", m.ListenPort)
		}
		if !m.Relay {
			t.Error("prepare said --relay, and the joined mesh does not relay")
		}
	})

	t.Run("what join is given wins", func(t *testing.T) {
		cfgPath, stateDir, st := prepared(t)
		relayOff := false
		cfg := join(t, cfgPath, stateDir, st, "office", 51830, "198.51.100.2:51830", &relayOff)

		if cfg.Name != "office" {
			t.Errorf("name = %q, want the one given to join", cfg.Name)
		}
		if m := cfg.MeshSet["home"]; m.ListenPort != 51830 {
			t.Errorf("port = %d, want 51830", m.ListenPort)
		}
		if m := cfg.MeshSet["home"]; m.Relay {
			t.Error("explicit --relay=false did not turn off prepare's relay")
		}
		if !slices.Equal(cfg.Advertise, []string{"198.51.100.2:51830"}) {
			t.Errorf("advertise = %v", cfg.Advertise)
		}
		// Still kept: join has no way to say these.
		if !slices.Equal(cfg.EntryNodes, []string{hub}) || cfg.DeliveryPort != 30304 {
			t.Errorf("entry_nodes = %v, delivery_port = %d", cfg.EntryNodes, cfg.DeliveryPort)
		}
	})

	t.Run("port change without advertise updates matching prepared advertise", func(t *testing.T) {
		cfgPath, stateDir, st := prepared(t)
		cfg := join(t, cfgPath, stateDir, st, "", 51830, "", nil)

		if m := cfg.MeshSet["home"]; m.ListenPort != 51830 {
			t.Errorf("port = %d, want 51830", m.ListenPort)
		}
		if !slices.Equal(cfg.Advertise, []string{"203.0.113.7:51830"}) {
			t.Errorf("advertise = %v, want port retargeted to 51830", cfg.Advertise)
		}
	})

	t.Run("invalid prepared config is rejected before spending the invite", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.toml")
		stateDir := filepath.Join(dir, "state")
		st, err := state.LoadOrCreateState(stateDir)
		if err != nil {
			t.Fatal(err)
		}
		// Valid TOML, invalid value: must fail before invite.Redeem runs.
		bad := "name = \"\"\nlisten_port = 51821\nmode = \"Core\"\nnetwork_key = \"" + state.KeyPlaceholder + "\"\n"
		if err := os.WriteFile(cfgPath, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		i := newInviter(t, "home")
		_, err = joinHere(context.Background(), slog.New(slog.NewTextHandler(io.Discard, nil)), i,
			cfgPath, st, stateDir, i.s.String(), "", "", "", 0, "", nil)
		if err == nil {
			t.Fatal("expected invalid prepared config to be rejected")
		}
		select {
		case <-i.msgs:
			t.Error("the invite exchange ran despite an invalid prepared config")
		default:
		}
	})

	t.Run("legacy-path config holding a mesh blocks join", func(t *testing.T) {
		dir := t.TempDir()
		preferred := filepath.Join(dir, "shrooms", "config.toml") // does not exist
		legacy := filepath.Join(dir, "logos-vpn", "config.toml")
		stateDir := filepath.Join(dir, "state")
		st, err := state.LoadOrCreateState(stateDir)
		if err != nil {
			t.Fatal(err)
		}
		var nk identity.NetworkKey
		nk[0] = 7
		existing := state.DefaultConfig().WithFirstMesh("existing", state.Mesh{
			NetworkKey: nk.String(),
		})
		if err := os.MkdirAll(filepath.Dir(legacy), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := state.WriteConfig(legacy, existing); err != nil {
			t.Fatal(err)
		}

		orig := loadConfigUnvalidated
		loadConfigUnvalidated = func(p string) (state.Config, error) {
			if p == preferred {
				return state.LoadConfigUnvalidated(legacy)
			}
			return orig(p)
		}
		t.Cleanup(func() { loadConfigUnvalidated = orig })

		i := newInviter(t, "home")
		_, err = joinHere(context.Background(), slog.New(slog.NewTextHandler(io.Discard, nil)), i,
			preferred, st, stateDir, i.s.String(), "", "", "", 0, "", nil)
		if err == nil || !strings.Contains(err.Error(), "already has a mesh") {
			t.Fatalf("got %v, want 'already has a mesh'", err)
		}
		if _, statErr := os.Stat(preferred); !os.IsNotExist(statErr) {
			t.Errorf("preferred config %s was created over a legacy mesh", preferred)
		}
		select {
		case <-i.msgs:
			t.Error("the invite exchange ran despite an existing legacy mesh")
		default:
		}
	})

	// No config at all is still a join: the package can install the unit
	// before anyone runs prepare.
	t.Run("no prepared config", func(t *testing.T) {
		dir := t.TempDir()
		st, err := state.LoadOrCreateState(filepath.Join(dir, "state"))
		if err != nil {
			t.Fatal(err)
		}
		cfg := join(t, filepath.Join(dir, "config.toml"), filepath.Join(dir, "state"), st, "", 0, "", nil)
		if cfg.Name != state.DefaultConfig().Name {
			t.Errorf("name = %q, want the default", cfg.Name)
		}
		if m := cfg.MeshSet["home"]; m.ListenPort != 51820 {
			t.Errorf("port = %d, want 51820", m.ListenPort)
		}
	})
}
