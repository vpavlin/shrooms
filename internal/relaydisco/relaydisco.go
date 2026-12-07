// Package relaydisco is how public blind relays are found through Logos
// Messaging's service discovery (ADR-090): what a relay advertises, and the
// calls into a Logos Core session's libp2p_module that advertise and look up.
//
// Nothing here travels over Delivery. A relay registers a signed record with
// the discovery DHT under ServiceID; the record's address is the relay's UDP
// endpoint, and its service data says what kind of relay it is.
package relaydisco

import (
	"errors"
	"fmt"
	"net/netip"
)

// ServiceID is the service a blind relay advertises.
//
// One service per node, on purpose: a second service advertised from the same
// node is found far less often (logos-libp2p-module#126, nim-libp2p#2430), so
// the relay's UDP endpoint rides this one record rather than a second service
// beside the libp2p node's own.
const ServiceID = "/shrooms/blind-relay/1"

// dataVersion is the layout of the service data. A reader skips a record whose
// version it does not know rather than guessing at its flags.
const dataVersion byte = 1

// Data is a relay's service data: two bytes, inside the 33 the protocol allows.
//
// A relay has no key to put here. It is open or asks for a token, and holds no
// identity (docs/blind-relays.md), so all a device needs before trying one is
// whether it may.
type Data struct {
	// Open means the relay takes registrations without a token. Only open
	// relays advertise: a device that found a token relay would have no token.
	Open bool
}

const flagOpen byte = 1 << 0

// Encode is the service data as advertised.
func (d Data) Encode() []byte {
	var flags byte
	if d.Open {
		flags |= flagOpen
	}
	return []byte{dataVersion, flags}
}

// ErrUnknownVersion means the record is from a newer relay than this reader.
var ErrUnknownVersion = errors.New("relay service data has a version this build does not know")

// DecodeData reads service data. Bytes after the flags are ignored, so a later
// version can add fields a current reader skips.
func DecodeData(b []byte) (Data, error) {
	if len(b) < 2 {
		return Data{}, fmt.Errorf("relay service data is %d bytes, want at least 2", len(b))
	}
	if b[0] != dataVersion {
		return Data{}, fmt.Errorf("%w: %d", ErrUnknownVersion, b[0])
	}
	return Data{Open: b[1]&flagOpen != 0}, nil
}

// UDPMultiaddr is a relay's endpoint as the record carries it.
func UDPMultiaddr(at netip.AddrPort) (string, error) {
	if !at.IsValid() || at.Port() == 0 {
		return "", fmt.Errorf("relay endpoint %q is not usable", at)
	}
	a := at.Addr().Unmap()
	if a.Is4() {
		return fmt.Sprintf("/ip4/%s/udp/%d", a, at.Port()), nil
	}
	if a.Zone() != "" {
		return "", fmt.Errorf("relay endpoint %q has a zone; a public relay cannot", at)
	}
	return fmt.Sprintf("/ip6/%s/udp/%d", a, at.Port()), nil
}

// ParseUDPMultiaddr reads an address from a record. Anything but a plain
// /ip4 or /ip6 address with a UDP port is refused: a relay is dialled by
// address, and a DNS name in a record from a stranger is one more thing for
// that stranger to point somewhere.
func ParseUDPMultiaddr(s string) (netip.AddrPort, error) {
	var proto, host string
	var port uint16
	// Fields: "", "ip4", host, "udp", port.
	parts := splitMultiaddr(s)
	if len(parts) != 4 || parts[2] != "udp" {
		return netip.AddrPort{}, fmt.Errorf("%q is not an /ip4|ip6/…/udp/… address", s)
	}
	proto, host = parts[0], parts[1]
	if _, err := fmt.Sscanf(parts[3], "%d", &port); err != nil || port == 0 {
		return netip.AddrPort{}, fmt.Errorf("%q has no usable port", s)
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("%q: %v", s, err)
	}
	if (proto == "ip4") != a.Is4() || (proto != "ip4" && proto != "ip6") || a.Zone() != "" {
		return netip.AddrPort{}, fmt.Errorf("%q is not an /ip4|ip6/…/udp/… address", s)
	}
	return netip.AddrPortFrom(a, port), nil
}

func splitMultiaddr(s string) []string {
	if len(s) == 0 || s[0] != '/' {
		return nil
	}
	var parts []string
	start := 1
	for i := 1; i <= len(s); i++ {
		if i == len(s) || s[i] == '/' {
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	return parts
}
