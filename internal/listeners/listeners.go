// Package listeners finds what is listening where this device's peers can
// open it.
//
// Two kinds of socket count.
//
// A service bound to the overlay address — sshd on fd3b:…:22 rather than on
// :: — is reachable by mesh members and by nothing else. The bind itself is
// the access control, which is stronger than the forwarder in internal/service
// and needs no forwarder at all (ADR-026). Every such socket is announced,
// named when the port is well known and numbered otherwise.
//
// A service bound to 0.0.0.0 or :: is reachable on the mesh address too, and
// also on the LAN. It is not mesh-only, so a random port there stays quiet:
// announcing it would be a guess about a program, and a debug server somebody
// forgot. A port that belongs to one common program is named anyway. Jellyfin
// on 8096 is Jellyfin whether or not it was bound to the overlay, and the name
// is the part a peer cannot see by connecting.
package listeners

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/netip"
	"os"
	"sort"
	"strconv"
	"strings"
)

// Listener is one socket bound to a mesh address.
type Listener struct {
	Addr  netip.Addr
	Port  uint16
	Proto string // "tcp" or "udp"

	// Name is what to call it, from the well-known port if there is one.
	// Advisory: the port is the fact, and the name is for reading.
	Name string
}

// Spec renders a listener the way it travels and is displayed: "ssh:22".
func (l Listener) Spec() string {
	name := l.Name
	if name == "" {
		name = "port-" + strconv.Itoa(int(l.Port))
	}
	return name + ":" + strconv.Itoa(int(l.Port))
}

// The /proc tables Linux publishes this in. Variables so a test can point
// them at a fixture; there is no portable API for the question and parsing
// /proc is what every tool that answers it does.
//
// IPv4 listeners live in tcp and udp. A Docker published port is one of
// those, and it never appears in the v6 table. The v6 tables also carry
// IPv4-mapped wildcards, which parseLocal turns back into 0.0.0.0.
var (
	procTCP  = "/proc/net/tcp"
	procUDP  = "/proc/net/udp"
	procTCP6 = "/proc/net/tcp6"
	procUDP6 = "/proc/net/udp6"
)

// listenState is TCP_LISTEN in the st column.
const listenState = "0A"

// On is what is listening on any of the given addresses, plus common services
// listening on the wildcard. Sorted by port so the result is stable: this
// ends up in an announcement, and a list that reorders itself would look like
// a change every time.
func On(addrs []netip.Addr) ([]Listener, error) {
	want := map[netip.Addr]bool{}
	for _, a := range addrs {
		want[a] = true
	}

	var out []Listener
	for _, src := range []struct {
		path, proto string
		listening   bool
	}{
		{procTCP, "tcp", true},
		{procTCP6, "tcp", true},
		// UDP has no listen state — a bound socket is simply bound. WireGuard's
		// own socket binds the wildcard and has no common-service name, so it
		// stays out: it is how the mesh is reached, not something on it.
		{procUDP, "udp", false},
		{procUDP6, "udp", false},
	} {
		found, err := parseProc(src.path, src.proto, want, src.listening)
		if err != nil {
			return nil, err
		}
		out = append(out, found...)
	}

	// One entry per port. The same service shows up in the v4 table and again
	// as a mapped address in the v6 table; announcing it twice says nothing.
	// An exact bind wins over a wildcard for the same port, so the address we
	// keep is the narrower one.
	best := map[string]Listener{}
	for _, l := range out {
		key := l.Proto + "/" + strconv.Itoa(int(l.Port))
		prev, ok := best[key]
		if !ok || (prev.Addr.Unmap().IsUnspecified() && !l.Addr.Unmap().IsUnspecified()) {
			best[key] = l
		}
	}
	out = out[:0]
	for _, l := range best {
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Port != out[j].Port {
			return out[i].Port < out[j].Port
		}
		return out[i].Proto < out[j].Proto
	})
	return out, nil
}

// parseProc reads one of the /proc tables.
func parseProc(path, proto string, want map[netip.Addr]bool, listening bool) ([]Listener, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			// A kernel without IPv6, or a container without the table. Not an
			// error: the answer is simply that nothing is bound.
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var out []Listener
	seen := map[uint16]bool{}
	sc := bufio.NewScanner(f)
	for first := true; sc.Scan(); {
		if first { // the header row
			first = false
			continue
		}
		fields := strings.Fields(sc.Text())
		if len(fields) < 4 {
			continue
		}
		if listening && fields[3] != listenState {
			continue
		}
		addr, port, ok := parseLocal(fields[1])
		if !ok || !counts(addr, port, want) {
			continue
		}
		// One entry per port: a service listening on two of our addresses is
		// one service, and announcing it twice says nothing extra.
		if seen[port] {
			continue
		}
		seen[port] = true
		out = append(out, Listener{Addr: addr, Port: port, Proto: proto, Name: WellKnown(port)})
	}
	return out, sc.Err()
}

// counts reports whether this socket is one we announce.
//
// Exactly one of our mesh addresses: always, named or not. A wildcard
// (0.0.0.0, ::, or the v4-mapped form of either): only when the port is a
// common service. Anything else — a LAN address, a leftover debug port on
// the wildcard — is not ours to name.
func counts(addr netip.Addr, port uint16, want map[netip.Addr]bool) bool {
	if want[addr] || want[addr.Unmap()] {
		return true
	}
	return addr.Unmap().IsUnspecified() && commonOnWildcard(port)
}

// parseLocal decodes the "local_address" column: an IPv4 address as one
// little-endian word, or an IPv6 address as four, then the port in hex.
//
// The byte order is the part worth being careful about. /proc prints each
// 32-bit word in host order, so on a little-endian machine every group of four
// bytes is reversed relative to the address as written.
func parseLocal(s string) (netip.Addr, uint16, bool) {
	host, portHex, ok := strings.Cut(s, ":")
	if !ok || (len(host) != 8 && len(host) != 32) {
		return netip.Addr{}, 0, false
	}
	port, err := strconv.ParseUint(portHex, 16, 16)
	if err != nil {
		return netip.Addr{}, 0, false
	}
	raw, err := hex.DecodeString(host)
	if err != nil {
		return netip.Addr{}, 0, false
	}
	if len(raw) == 4 {
		v := binary.LittleEndian.Uint32(raw)
		return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}), uint16(port), true
	}
	var b [16]byte
	for i := 0; i < 4; i++ {
		w := binary.LittleEndian.Uint32(raw[i*4 : i*4+4])
		binary.BigEndian.PutUint32(b[i*4:i*4+4], w)
	}
	return netip.AddrFrom16(b), uint16(port), true
}

// WellKnown names a port, or returns "" when there is nothing useful to say.
//
// A short table rather than /etc/services: what matters is that the common
// cases read well, and a name is advisory anyway — the port is what a peer
// connects to. Anything unlisted is announced by its number, which is honest
// and still useful.
func WellKnown(port uint16) string {
	switch port {
	case 22:
		return "ssh"
	case 53:
		return "dns"
	case 80:
		return "http"
	case 443:
		return "https"
	case 445:
		return "smb"
	case 631:
		return "ipp"
	case 3000:
		return "dev"
	case 3389:
		return "rdp"
	case 5432:
		return "postgres"
	case 5900:
		return "vnc"
	case 8006:
		return "proxmox"
	case 8080, 8000:
		return "http-alt"
	case 2283:
		return "immich"
	case 4533:
		return "audiobookshelf"
	case 5055:
		return "seerr"
	case 6767:
		return "bazarr"
	case 7387:
		return "shrooms-agent"
	case 7389:
		return "foray"
	case 7392:
		return "loam" // Loam's shrooms_mesh bearer: Scala and other Loam apps syncing over the mesh (ADR-064)
	case 7575:
		return "homarr"
	case 7878:
		return "radarr"
	case 8096:
		return "jellyfin"
	case 8123:
		return "home-assistant"
	case 8686:
		return "lidarr"
	case 8920:
		return "navidrome"
	case 8989:
		return "sonarr"
	case 9090:
		return "cockpit"
	case 9117:
		return "jackett"
	case 9180:
		return "metrics"
	case 9696:
		return "prowlarr"
	case 11434:
		return "ollama"
	case 32400:
		return "plex"
	}
	return ""
}

// commonOnWildcard is the part of WellKnown that is one program rather than
// a generic protocol. A wildcard listener on 8080 might be anything, so
// naming it would be a guess. Jellyfin's port is Jellyfin's.
func commonOnWildcard(port uint16) bool {
	switch port {
	case 53, 80, 443, 3000, 8000, 8080:
		return false
	default:
		return WellKnown(port) != ""
	}
}

// String is for logs.
func (l Listener) String() string {
	return fmt.Sprintf("%s/%d %s", l.Proto, l.Port, l.Addr)
}
