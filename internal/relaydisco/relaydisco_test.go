package relaydisco

import (
	"bytes"
	"errors"
	"net/netip"
	"testing"
)

func TestDataRoundTrips(t *testing.T) {
	for _, d := range []Data{{Open: true}, {Open: false}} {
		got, err := DecodeData(d.Encode())
		if err != nil || got != d {
			t.Errorf("%+v came back as %+v, %v", d, got, err)
		}
	}
	if n := len(Data{Open: true}.Encode()); n > 33 {
		t.Errorf("service data is %d bytes; the protocol allows 33", n)
	}
}

func TestDataFromANewerRelay(t *testing.T) {
	if _, err := DecodeData([]byte{2, 1}); !errors.Is(err, ErrUnknownVersion) {
		t.Errorf("version 2: %v, want ErrUnknownVersion", err)
	}
	// Extra bytes after the flags are a later field, not an error.
	if d, err := DecodeData([]byte{1, 1, 0xff, 0xff}); err != nil || !d.Open {
		t.Errorf("trailing bytes: %+v, %v", d, err)
	}
	if _, err := DecodeData([]byte{1}); err == nil {
		t.Error("one byte decoded")
	}
}

func TestUDPMultiaddr(t *testing.T) {
	for in, want := range map[string]string{
		"128.140.55.128:51821":          "/ip4/128.140.55.128/udp/51821",
		"[::ffff:128.140.55.128]:51821": "/ip4/128.140.55.128/udp/51821",
		"[2a01:4f8:c17::1]:51820":       "/ip6/2a01:4f8:c17::1/udp/51820",
	} {
		got, err := UDPMultiaddr(netip.MustParseAddrPort(in))
		if err != nil || got != want {
			t.Errorf("%s: %q, %v; want %q", in, got, err, want)
			continue
		}
		back, err := ParseUDPMultiaddr(got)
		if err != nil || back.Addr().Unmap() != netip.MustParseAddrPort(in).Addr().Unmap() || back.Port() != netip.MustParseAddrPort(in).Port() {
			t.Errorf("%s did not parse back: %v, %v", got, back, err)
		}
	}
}

// A record comes from a stranger, so anything but a literal address and a UDP
// port is refused rather than interpreted.
func TestParseUDPMultiaddrRefuses(t *testing.T) {
	for _, s := range []string{
		"/ip4/128.140.55.128/tcp/9102",
		"/dns4/relay.example.org/udp/51821",
		"/ip4/2a01::1/udp/51821",
		"/ip6/128.140.55.128/udp/51821",
		"/ip4/128.140.55.128/udp/0",
		"/ip4/128.140.55.128/udp/51821/p2p/16Uiu2",
		"ip4/128.140.55.128/udp/51821",
		"",
	} {
		if a, err := ParseUDPMultiaddr(s); err == nil {
			t.Errorf("%q parsed as %v", s, a)
		}
	}
}

// What logosctl prints, from the runs on 2026-12-03.
func TestResultFrom(t *testing.T) {
	ok := []byte(`{"method":"peerInfo","module":"libp2p_module","result":{"error":null,"success":true,"value":{"addrs":["/ip4/128.140.55.128/tcp/9102"],"peerId":"12D3KooWFhc1"}},"status":"ok"}`)
	v, err := resultFrom("peerInfo", ok, nil, "")
	if err != nil || !bytes.Contains(v, []byte("12D3KooWFhc1")) {
		t.Errorf("ok reply: %s, %v", v, err)
	}

	timeout := []byte(`{"method":"discoLookup","module":"libp2p_module","result":{"error":"Failed to lookup: timeout","success":false,"value":null},"status":"ok"}`)
	if _, err := resultFrom("discoLookup", timeout, nil, ""); err == nil || errors.Is(err, ErrNoDaemon) {
		t.Errorf("a timed-out lookup: %v; want an error that is not ErrNoDaemon", err)
	}

	silent := []byte(`{"method":"kadWaitBootstrap","module":"libp2p_module","result":{"error":null,"success":false,"value":null},"status":"ok"}`)
	if _, err := resultFrom("kadWaitBootstrap", silent, nil, ""); err == nil {
		t.Error("success false with no error was taken as success")
	}

	bare := []byte(`{"method":"version","module":"libp2p_module","result":"2.0.0","status":"ok"}`)
	if v, err := resultFrom("version", bare, nil, ""); err != nil || string(v) != `"2.0.0"` {
		t.Errorf("bare value: %s, %v", v, err)
	}

	noDaemon := []byte(`{"code":"NO_DAEMON","message":"No client config","status":"error"}`)
	if _, err := resultFrom("peerInfo", noDaemon, errors.New("exit status 1"), ""); !errors.Is(err, ErrNoDaemon) {
		t.Errorf("no daemon: %v, want ErrNoDaemon", err)
	}

	if _, err := resultFrom("peerInfo", nil, errors.New("exit status 127"), "logosctl: not found\n"); err == nil {
		t.Error("no output and a failed run was taken as success")
	}
}

// decodeXpr's value as libp2p_module 2.0.0 builds it (src/callbacks.cpp):
// services is a list, and data is standard base64.
func TestParseDecoded(t *testing.T) {
	v := []byte(`{"peerId":"12D3KooWFhc1","seqNo":1764763941,"addrs":["/ip4/128.140.55.128/udp/51821"],` +
		`"services":[{"id":"/other/1","data":"eA=="},{"id":"/shrooms/blind-relay/1","data":"AQE="}]}`)
	f, err := parseDecoded(v)
	if err != nil {
		t.Fatal(err)
	}
	if f.PeerID != "12D3KooWFhc1" || len(f.Addrs) != 1 {
		t.Errorf("got %+v", f)
	}
	d, err := DecodeData(f.Data)
	if err != nil || !d.Open {
		t.Errorf("service data %x: %+v, %v", f.Data, d, err)
	}
}
