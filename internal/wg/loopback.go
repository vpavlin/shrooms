package wg

import (
	"encoding/binary"
	"net/netip"

	"golang.zx2c4.com/wireguard/tun"
)

// Loopback wraps a TUN so that packets the operating system addresses to one
// of the interface's own addresses come straight back in, instead of going to
// WireGuard.
//
// macOS needs it; Linux never sends such a packet into a TUN at all. XNU
// delivers a packet for a local address by handing it to the output routine of
// the interface that owns the address, and counts on that interface to loop it
// back: Ethernet does, in its framer. A utun's output is the process holding
// it, so the packet arrived here, WireGuard found no peer owning our own
// address, and dropped it. Everything on the Mac aimed at its own mesh address
// timed out — the resolver /etc/resolver points at, ssh to its own name, a
// local client of a service on the mesh address.
//
// It cannot be fixed with routes. The route to our own IPv6 address already
// pointed at lo0 and the packet still came out of the utun. Trying it by hand
// on 2026-12-02 (`route change` of our /32 with gateway 127.0.0.1) rewrote the
// default route instead and took the machine off the internet.
//
// Writing the packet back makes it an inbound packet on the utun, addressed to
// a local address, which the kernel delivers — exactly what the Ethernet loop
// does. It cannot loop again: a packet for a local address is delivered, never
// forwarded. Nothing from a peer passes through here; Read is only ever what
// this machine sent.
//
// Back, but not unchanged. XNU does not finish the TCP or UDP checksum of a
// packet it expects to loop internally, so the copy handed to the utun fails
// the receive check: with reflection alone, ping to our own address worked
// (ICMP's checksum is always computed) while every DNS query to it vanished,
// one "bad checksum" per query in `netstat -s -p udp`. So the transport
// checksum is recomputed on the way back. The IPv4 header checksum is
// recomputed too: if the stack deferred ip_sum the way it defers the transport
// checksum, traffic to this Mac's own synthetic IPv4 address would be dropped
// the same way. Recomputing a checksum that is already right leaves it right.
func Loopback(t tun.Device, own ...netip.Addr) tun.Device {
	l := &loopbackTun{Device: t}
	for _, a := range own {
		if a.IsValid() {
			l.own = append(l.own, a)
		}
	}
	return l
}

type loopbackTun struct {
	tun.Device
	own []netip.Addr
}

// Read is the outbound path. The batch is compacted by copying, never by
// swapping slice headers: wireguard-go pairs each buffer with an element that
// points into it (see dns.Intercept.Read).
func (l *loopbackTun) Read(bufs [][]byte, sizes []int, offset int) (int, error) {
	n, err := l.Device.Read(bufs, sizes, offset)
	if n == 0 || err != nil {
		return n, err
	}
	kept := 0
	for k := 0; k < n; k++ {
		pkt := bufs[k][offset : offset+sizes[k]]
		if l.toSelf(pkt) {
			fixIPv4HeaderChecksum(pkt)
			fixTransportChecksum(pkt)
			// The headroom before offset goes with it: the darwin TUN writes
			// its address-family header there. A failed write is a dropped
			// packet, as it would have been anyway.
			_, _ = l.Device.Write([][]byte{bufs[k][:offset+sizes[k]]}, offset)
			continue
		}
		if kept != k {
			sizes[kept] = copy(bufs[kept][offset:], pkt)
		}
		kept++
	}
	return kept, nil
}

func (l *loopbackTun) toSelf(pkt []byte) bool {
	var dst netip.Addr
	switch {
	case len(pkt) >= 40 && pkt[0]>>4 == 6:
		dst = netip.AddrFrom16([16]byte(pkt[24:40]))
	case len(pkt) >= 20 && pkt[0]>>4 == 4:
		dst = netip.AddrFrom4([4]byte(pkt[16:20]))
	default:
		return false
	}
	for _, a := range l.own {
		if a == dst {
			return true
		}
	}
	return false
}

// fixIPv4HeaderChecksum recomputes the IPv4 header checksum in place. IPv6
// has no header checksum and is left alone. A short or corrupt header is
// left alone too: fixTransportChecksum will then decline it as well.
func fixIPv4HeaderChecksum(pkt []byte) {
	if len(pkt) < 20 || pkt[0]>>4 != 4 {
		return
	}
	ihl := int(pkt[0]&0x0f) * 4
	if ihl < 20 || ihl > len(pkt) {
		return
	}
	pkt[10], pkt[11] = 0, 0
	acc := onesSum(pkt[:ihl], 0)
	for acc>>16 != 0 {
		acc = acc&0xffff + acc>>16
	}
	binary.BigEndian.PutUint16(pkt[10:12], ^uint16(acc))
}

// fixTransportChecksum recomputes, in place, the checksum of a TCP or UDP
// packet that toSelf accepted. Anything else is left alone: ICMP arrives
// correct, and a fragment cannot be fixed on its own because the checksum
// covers the whole datagram — local traffic large enough to fragment is not
// worth reassembling for.
func fixTransportChecksum(pkt []byte) {
	var src, dst, body []byte
	var proto byte
	switch pkt[0] >> 4 {
	case 6:
		n := int(binary.BigEndian.Uint16(pkt[4:6]))
		if 40+n > len(pkt) {
			return
		}
		// An extension header (a fragment, say) is a next header other than
		// TCP or UDP, and so is left alone below.
		src, dst, proto, body = pkt[8:24], pkt[24:40], pkt[6], pkt[40:40+n]
	case 4:
		ihl := int(pkt[0]&0x0f) * 4
		total := int(binary.BigEndian.Uint16(pkt[2:4]))
		if ihl < 20 || total < ihl || total > len(pkt) {
			return
		}
		if binary.BigEndian.Uint16(pkt[6:8])&0x3fff != 0 {
			return // more fragments, or not the first
		}
		src, dst, proto, body = pkt[12:16], pkt[16:20], pkt[9], pkt[ihl:total]
	default:
		return
	}

	var at int
	switch proto {
	case 6: // TCP
		at = 16
	case 17: // UDP
		at = 6
	default:
		return
	}
	if len(body) < at+2 {
		return
	}
	body[at], body[at+1] = 0, 0

	// Both pseudo-headers come to the same sum: the addresses, the protocol
	// and the transport length, whichever way round they are laid out.
	acc := onesSum(src, 0)
	acc = onesSum(dst, acc)
	acc += uint32(proto) + uint32(len(body))
	acc = onesSum(body, acc)
	for acc>>16 != 0 {
		acc = acc&0xffff + acc>>16
	}
	c := ^uint16(acc)
	if c == 0 && proto == 17 {
		c = 0xffff // zero means "no checksum" in UDP
	}
	binary.BigEndian.PutUint16(body[at:at+2], c)
}

func onesSum(b []byte, acc uint32) uint32 {
	for i := 0; i+1 < len(b); i += 2 {
		acc += uint32(binary.BigEndian.Uint16(b[i : i+2]))
	}
	if len(b)%2 == 1 {
		acc += uint32(b[len(b)-1]) << 8
	}
	return acc
}
