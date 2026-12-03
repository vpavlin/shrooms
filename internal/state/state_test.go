package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The rendezvous port can be pinned, which is what lets a node publish an
// address others bootstrap from (ADR-031). Zero means "the library chooses",
// which is what every node did before this existed and stays the default.
func TestDeliveryPortRoundTrips(t *testing.T) {
	in := DefaultConfig()
	in.NetworkKey = testKey
	in.DeliveryPort = 39777

	path := filepath.Join(t.TempDir(), "config.toml")
	if err := WriteConfig(path, in); err != nil {
		t.Fatal(err)
	}
	out, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if out.DeliveryPort != 39777 {
		t.Errorf("delivery_port came back as %d, want 39777", out.DeliveryPort)
	}

	// An unset port must stay unset rather than becoming a real one: a node
	// nobody dials should keep letting the library choose.
	in.DeliveryPort = 0
	path2 := filepath.Join(t.TempDir(), "config.toml")
	if err := WriteConfig(path2, in); err != nil {
		t.Fatal(err)
	}
	out2, err := LoadConfig(path2)
	if err != nil {
		t.Fatal(err)
	}
	if out2.DeliveryPort != 0 {
		t.Errorf("an unset delivery_port became %d", out2.DeliveryPort)
	}

	// And the written form must be commented out, not absent, so somebody
	// reading the file learns the setting exists.
	body, err := os.ReadFile(path2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "delivery_port") {
		t.Error("an unset delivery_port left no trace in the config")
	}
}

// RLN is off unless a helper is named (ADR-086), and a named one survives the
// daemon rewriting its config.
func TestRLNHelperRoundTrips(t *testing.T) {
	in := DefaultConfig()
	in.NetworkKey = testKey
	for _, want := range []string{"127.0.0.1:7390", ""} {
		in.RLNHelper = want
		path := filepath.Join(t.TempDir(), "config.toml")
		if err := WriteConfig(path, in); err != nil {
			t.Fatal(err)
		}
		out, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if out.RLNHelper != want {
			t.Errorf("rln_helper came back as %q, want %q", out.RLNHelper, want)
		}
	}
}

// Relay discovery is off until a device is given a session to look up with
// (ADR-090), and its settings survive the daemon rewriting the config.
func TestRelayDiscoveryRoundTrips(t *testing.T) {
	in := DefaultConfig()
	in.NetworkKey = testKey
	in.RelayDiscoveryLogosctl = "/opt/logosctl/AppRun"
	in.RelayDiscoveryModule = "/var/lib/shrooms/libp2p_module.lgx"
	in.RelayDiscover = "only"
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := WriteConfig(path, in); err != nil {
		t.Fatal(err)
	}
	out, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if out.RelayDiscoveryLogosctl != in.RelayDiscoveryLogosctl || out.RelayDiscoveryModule != in.RelayDiscoveryModule || out.RelayDiscover != "only" {
		t.Errorf("came back as %q %q %q", out.RelayDiscoveryLogosctl, out.RelayDiscoveryModule, out.RelayDiscover)
	}
}

// A mesh's relay_discover overrides the device's, and empty inherits it.
func TestRelayDiscoverPerMesh(t *testing.T) {
	c := DefaultConfig()
	c.RelayDiscover = "off"
	if got := c.ForMesh(Mesh{}, 51820).RelayDiscover; got != "off" {
		t.Errorf("inherited %q, want off", got)
	}
	if got := c.ForMesh(Mesh{RelayDiscover: "only"}, 51820).RelayDiscover; got != "only" {
		t.Errorf("override gave %q, want only", got)
	}
}
