package wg

import (
	"bytes"
	"net/netip"
	"testing"
)

// batchTun hands out one prepared batch and records what is written back.
type batchTun struct {
	fakeTun
	batch [][]byte
}

func (b *batchTun) Read(bufs [][]byte, sizes []int, offset int) (int, error) {
	for i, p := range b.batch {
		sizes[i] = copy(bufs[i][offset:], p)
	}
	return len(b.batch), nil
}

func (b *batchTun) Write(bufs [][]byte, offset int) (int, error) {
	for _, buf := range bufs {
		if offset < 4 || len(buf) < offset {
			panic("no headroom: the darwin TUN writes its header before offset")
		}
	}
	return b.fakeTun.Write(bufs, offset)
}

// Packets this machine sends to its own addresses go back to the OS, and
// nothing else does; what WireGuard reads keeps its order.
func TestLoopbackReflectsOwnAddresses(t *testing.T) {
	self6 := netip.MustParseAddr("fd17:de60:2a57:f95a:291:f59e:2c30:768d")
	self4 := netip.MustParseAddr("198.18.68.58")
	peer6 := netip.MustParseAddr("fd17:de60:2a57:1::1")
	peer4 := netip.MustParseAddr("198.18.68.59")

	toSelf6, toPeer6 := v6packet(self6), v6packet(peer6)
	toSelf4, toPeer4 := v4packet(self4), v4packet(peer4)
	toPeer6[47] = 0xaa // tell the two v6 packets apart after compaction
	// What XNU hands the utun for a local destination: a checksum it never
	// finished.
	copy(toSelf6[46:48], []byte{0xde, 0xad})
	copy(toSelf4[26:28], []byte{0xbe, 0xef})
	want6 := append([]byte(nil), toSelf6...)
	want4 := append([]byte(nil), toSelf4...)

	inner := &batchTun{batch: [][]byte{toSelf6, toPeer6, toSelf4, toPeer4}}
	dev := Loopback(inner, self6, self4, netip.Addr{})

	const offset = 16
	bufs := make([][]byte, 4)
	for i := range bufs {
		bufs[i] = make([]byte, offset+1500)
	}
	sizes := make([]int, 4)
	n, err := dev.Read(bufs, sizes, offset)
	if err != nil {
		t.Fatal(err)
	}

	if n != 2 {
		t.Fatalf("WireGuard got %d packets, want the 2 for peers", n)
	}
	if got := bufs[0][offset : offset+sizes[0]]; !bytes.Equal(got, toPeer6) {
		t.Errorf("first packet to WireGuard is not the one for the v6 peer")
	}
	if got := bufs[1][offset : offset+sizes[1]]; !bytes.Equal(got, toPeer4) {
		t.Errorf("second packet to WireGuard is not the one for the v4 peer")
	}

	if len(inner.written) != 2 {
		t.Fatalf("%d packets went back to the OS, want 2", len(inner.written))
	}
	got6, got4 := inner.written[0], inner.written[1]
	// The IPv4 header checksum moves as well as the UDP checksum. Zero it in
	// both copies so the comparison is about everything else.
	got4cmp, want4cmp := append([]byte(nil), got4...), append([]byte(nil), want4...)
	got4cmp[10], got4cmp[11], want4cmp[10], want4cmp[11] = 0, 0, 0, 0
	if !sameBut(got6, want6, 46, 48) || !sameBut(got4cmp, want4cmp, 26, 28) {
		t.Errorf("what went back to the OS differs from the packets for our own addresses beyond the checksum")
	}
	if !udpChecksumValid(got6[8:24], got6[24:40], got6[40:]) {
		t.Errorf("IPv6 UDP checksum still invalid after reflection")
	}
	if !udpChecksumValid(got4[12:16], got4[16:20], got4[20:]) {
		t.Errorf("IPv4 UDP checksum still invalid after reflection")
	}
	if !ipv4HeaderChecksumValid(got4) {
		t.Errorf("IPv4 header checksum still invalid after reflection")
	}
}

func ipv4HeaderChecksumValid(pkt []byte) bool {
	ihl := int(pkt[0]&0x0f) * 4
	if ihl < 20 || ihl > len(pkt) {
		return false
	}
	var acc uint32
	for i := 0; i+1 < ihl; i += 2 {
		acc += uint32(pkt[i])<<8 | uint32(pkt[i+1])
	}
	for acc>>16 != 0 {
		acc = acc&0xffff + acc>>16
	}
	return acc == 0xffff
}

// sameBut reports whether a and b are equal outside [from, to).
func sameBut(a, b []byte, from, to int) bool {
	return len(a) == len(b) && bytes.Equal(a[:from], b[:from]) && bytes.Equal(a[to:], b[to:])
}

// udpChecksumValid is the receiver's check, independent of how the sender
// computed it: the one's-complement sum over the pseudo-header and the whole
// datagram, checksum included, folds to all ones.
func udpChecksumValid(src, dst, udp []byte) bool {
	var acc uint32
	add := func(b []byte) {
		for i := 0; i+1 < len(b); i += 2 {
			acc += uint32(b[i])<<8 | uint32(b[i+1])
		}
		if len(b)%2 == 1 {
			acc += uint32(b[len(b)-1]) << 8
		}
	}
	add(src)
	add(dst)
	acc += 17 + uint32(len(udp))
	add(udp)
	for acc>>16 != 0 {
		acc = acc&0xffff + acc>>16
	}
	return acc == 0xffff && !(udp[6] == 0 && udp[7] == 0)
}
