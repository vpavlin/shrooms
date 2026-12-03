package listeners

import (
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The byte order is the part that is easy to get wrong and impossible to
// notice: /proc prints each 32-bit word in host order, so on a little-endian
// machine every group of four bytes is reversed relative to the address as
// written. This case is taken from a real /proc/net/tcp6 next to the address
// the daemon reported for the same interface.
func TestParseLocalUnscramblesTheAddress(t *testing.T) {
	addr, port, ok := parseLocal("E9FF3BFDA781810FB169BC18697EBB09:0050")
	if !ok {
		t.Fatal("did not parse a line taken from a live kernel")
	}
	want := netip.MustParseAddr("fd3b:ffe9:f81:81a7:18bc:69b1:9bb:7e69")
	if addr != want {
		t.Errorf("address is %v, wanted %v", addr, want)
	}
	if port != 80 {
		t.Errorf("port is %d", port)
	}
}

func TestParseLocalReadsIPv4(t *testing.T) {
	addr, port, ok := parseLocal("0100007F:1FA0")
	if !ok {
		t.Fatal("did not parse an IPv4 local address")
	}
	if addr != netip.MustParseAddr("127.0.0.1") || port != 8096 {
		t.Errorf("got %v port %d", addr, port)
	}
	wild, _, ok := parseLocal("00000000:0016")
	if !ok || !wild.IsUnspecified() {
		t.Errorf("0.0.0.0 parsed as %v ok=%v", wild, ok)
	}
}

func TestParseLocalRejectsRubbish(t *testing.T) {
	for _, s := range []string{"", "nonsense", "ABCD:0050", "E9FF3BFD:zzzz"} {
		if _, _, ok := parseLocal(s); ok {
			t.Errorf("accepted %q", s)
		}
	}
}

// The whole safety property: a socket on :: is reachable from every network the
// device is on, so announcing it as a mesh service would be a lie about who can
// reach it.
func TestOnlySocketsOnOurOwnAddressesCount(t *testing.T) {
	mine := netip.MustParseAddr("fd3b:ffe9:f81:81a7:18bc:69b1:9bb:7e69")
	dir := t.TempDir()
	path := filepath.Join(dir, "tcp6")
	// Column 1 is the local address, column 3 the state. 0A is LISTEN.
	fixture := "  sl  local_address remote_address st\n" +
		// ours, listening, port 22
		"   0: E9FF3BFDA781810FB169BC18697EBB09:0016 00000000000000000000000000000000:0000 0A\n" +
		// the wildcard, listening, port 8080 — not ours
		"   1: 00000000000000000000000000000000:1F90 00000000000000000000000000000000:0000 0A\n" +
		// ours, but an established connection rather than a listener
		"   2: E9FF3BFDA781810FB169BC18697EBB09:0050 E9FF3BFDA781810FB169BC18697EBB09:9999 01\n"
	if err := os.WriteFile(path, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := parseProc(path, "tcp", map[netip.Addr]bool{mine: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("found %v, wanted only the listener on our own address", got)
	}
	if got[0].Port != 22 || got[0].Name != "ssh" {
		t.Errorf("found %+v", got[0])
	}
	if got[0].Spec() != "ssh:22" {
		t.Errorf("spec is %q", got[0].Spec())
	}
}

// A common program on the wildcard is named. An unnamed port there is not:
// that is still every network this machine is on, and the name would be a guess.
func TestCommonServicesOnTheWildcardCount(t *testing.T) {
	mine := netip.MustParseAddr("fd3b:ffe9:f81:81a7:18bc:69b1:9bb:7e69")
	dir := t.TempDir()
	tcp6 := filepath.Join(dir, "tcp6")
	tcp4 := filepath.Join(dir, "tcp")
	// :: jellyfin, :: a forgotten port, and the same jellyfin again as a
	// v4-mapped wildcard so the two tables do not announce it twice.
	v6 := "  sl  local_address remote_address st\n" +
		"   0: 00000000000000000000000000000000:1FA0 00000000000000000000000000000000:0000 0A\n" +
		"   1: 00000000000000000000000000000000:1267 00000000000000000000000000000000:0000 0A\n" +
		"   2: 0000000000000000FFFF000000000000:1FA0 00000000000000000000000000000000:0000 0A\n"
	v4 := "  sl  local_address rem_address st\n" +
		"   0: 00000000:1FA0 00000000:0000 0A\n" +
		"   1: 00000000:231D 00000000:0000 0A\n" + // sonarr, a second common service
		"   2: 0100007F:1F90 0100007F:0000 0A\n" // loopback 8080, not the wildcard
	if err := os.WriteFile(tcp6, []byte(v6), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tcp4, []byte(v4), 0o600); err != nil {
		t.Fatal(err)
	}
	procTCP, procTCP6 = tcp4, tcp6
	procUDP, procUDP6 = filepath.Join(dir, "no-udp"), filepath.Join(dir, "no-udp6")
	t.Cleanup(func() {
		procTCP, procUDP = "/proc/net/tcp", "/proc/net/udp"
		procTCP6, procUDP6 = "/proc/net/tcp6", "/proc/net/udp6"
	})

	got, err := On([]netip.Addr{mine})
	if err != nil {
		t.Fatal(err)
	}
	var specs []string
	for _, l := range got {
		specs = append(specs, l.Spec())
	}
	want := []string{"jellyfin:8096", "sonarr:8989"}
	if strings.Join(specs, ",") != strings.Join(want, ",") {
		t.Errorf("announced %v, wanted %v", specs, want)
	}
}

// A port with no well-known name is still announced, by number: the port is
// what a peer connects to, and the name only helps it read.
func TestAnUnnamedPortIsStillUsable(t *testing.T) {
	l := Listener{Port: 4711, Proto: "tcp"}
	if l.Spec() != "port-4711:4711" {
		t.Errorf("spec is %q", l.Spec())
	}
}

// Missing tables mean "nothing is bound", not an error: a container without
// IPv6 in /proc is an ordinary place to run this.
func TestAMissingTableIsNotAnError(t *testing.T) {
	got, err := parseProc(filepath.Join(t.TempDir(), "absent"), "tcp", nil, true)
	if err != nil || got != nil {
		t.Errorf("got %v, %v", got, err)
	}
}
