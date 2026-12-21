//go:build darwin

package wg

import (
	"fmt"
	"net/netip"
	"os/exec"
	"strconv"
	"strings"

	"golang.zx2c4.com/wireguard/tun"
)

// CreateTUN opens a macOS utun device and assigns the overlay address and route.
//
// macOS kernel utun interfaces must be named "utun" (auto-assigned utunN) or
// "utun<N>", so a Linux-style configured name such as "shrooms0" is mapped to
// "utun" and the kernel-assigned name is returned via dev.Name().
//
// Requires root. Interface and route configuration shells out to ifconfig and
// route — one-shot commands at startup, matching tun_linux.go.
func CreateTUN(name string, addr netip.Addr, prefix netip.Prefix, mtu int, v4Addr netip.Addr, v4Prefix netip.Prefix) (tun.Device, error) {
	if mtu == 0 {
		mtu = DefaultMTU
	}

	reqName := name
	if !strings.HasPrefix(reqName, "utun") {
		reqName = "utun"
	}

	dev, err := tun.CreateTUN(reqName, mtu)
	if err != nil {
		return nil, fmt.Errorf("create tun %s: %w", reqName, err)
	}

	actual, err := dev.Name()
	if err != nil {
		dev.Close()
		return nil, fmt.Errorf("tun name: %w", err)
	}

	type cmdStep struct {
		bin        string
		args       []string
		ignoreFail bool
	}

	steps := []cmdStep{
		{"ifconfig", []string{actual, "mtu", strconv.Itoa(mtu), "up"}, false},
		{"ifconfig", []string{actual, "inet6", addr.String(), "prefixlen", "128", "alias"}, false},
		// Replace any stale route left from a previous daemon run.
		{"route", []string{"-n", "delete", "-inet6", prefix.String()}, true},
		{"route", []string{"-n", "add", "-inet6", prefix.String(), "-interface", actual}, false},
	}
	if v4Addr.IsValid() {
		// Synthetic IPv4 side (ADR-021). utun is a point-to-point interface, so
		// ifconfig takes both local and peer addresses; route carries the 20-byte
		// lower MTU for IPv4->IPv6 header expansion.
		steps = append(steps,
			cmdStep{"ifconfig", []string{actual, "inet", v4Addr.String(), v4Addr.String(), "alias"}, false},
			cmdStep{"route", []string{"-n", "delete", "-inet", v4Prefix.String()}, true},
			cmdStep{"route", []string{"-n", "add", "-inet", v4Prefix.String(), "-interface", actual, "-mtu", strconv.Itoa(mtu - 20)}, false},
		)
	}

	for _, s := range steps {
		if out, err := exec.Command(s.bin, s.args...).CombinedOutput(); err != nil {
			if s.ignoreFail {
				continue
			}
			dev.Close()
			return nil, fmt.Errorf("%s %v: %w: %s", s.bin, s.args, err, strings.TrimSpace(string(out)))
		}
	}
	// macOS hands our own addresses' traffic to the utun rather than looping
	// it in the kernel; see Loopback.
	return Loopback(dev, addr, v4Addr), nil
}

// RouteHost routes one IPv4 address at a mesh interface: a LAN alias (ADR-068).
// The MTU is the IPv4 side's, as for the synthetic range.
func RouteHost(iface string, a, src netip.Addr, mtu int) error {
	if mtu == 0 {
		mtu = DefaultMTU
	}
	dest := netip.PrefixFrom(a, a.BitLen()).String()
	// Scoped to this interface. Without -interface the delete removes whatever
	// host route exists for the address: a LAN alias that is also on en0, a
	// VPN route. UnrouteHost cannot put that back.
	_ = exec.Command("route", "-n", "delete", "-inet", dest, "-interface", iface).Run()
	args := []string{"-n", "add", "-inet", dest, "-interface", iface, "-mtu", strconv.Itoa(mtu - 20)}
	if out, err := exec.Command("route", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("route %v: %w: %s", args, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// UnrouteHost takes such a route away again.
func UnrouteHost(iface string, a netip.Addr) error {
	dest := netip.PrefixFrom(a, a.BitLen()).String()
	args := []string{"-n", "delete", "-inet", dest, "-interface", iface}
	if out, err := exec.Command("route", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("route %v: %w: %s", args, err, strings.TrimSpace(string(out)))
	}
	return nil
}
