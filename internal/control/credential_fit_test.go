package control

import (
	"fmt"
	"testing"
	"time"

	"github.com/vpavlin/shrooms/internal/cred"
	"github.com/vpavlin/shrooms/internal/identity"
)

// The whole point: a real credential must fit a real announce.
func TestARealCredentialFitsARealAnnounce(t *testing.T) {
	nk, _ := identity.NewNetworkKey()
	id, _ := identity.New()
	admin, _ := cred.NewAdmin()
	now := time.Now()

	c, err := admin.Issue(id.DevicePub, id.WGPub[:], "a-fairly-long-device-name", 42, now, 30*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := c.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}

	a := &Announce{Kind: KindAnnounce, DevicePub: id.DevicePub, WGPub: id.WGPub[:],
		Name: "a-fairly-long-device-name", Seq: 4294967295, Timestamp: now.Unix(),
		Endpoints:  []string{"203.0.113.4:51820", "192.168.0.9:51820", "10.0.0.5:51820"},
		Credential: raw}
	sealed, err := Seal(nk, 1, id.DevicePriv, a)
	if err != nil {
		t.Fatalf("a real credential does not fit a real announce: %v", err)
	}
	fmt.Printf("  credential %d bytes, announce sealed to %d bytes\n", len(raw), len(sealed))

	got, err := OpenAnnounce(nk, 1, sealed, now)
	if err != nil {
		t.Fatal(err)
	}
	back, err := cred.UnmarshalCredential(got.Credential)
	if err != nil {
		t.Fatalf("the credential did not survive the announce: %v", err)
	}
	if err := cred.Verify(admin.Pub, back, now); err != nil {
		t.Errorf("did not verify after riding an announce: %v", err)
	}
}

// The named relay and two candidates (ADR-090) fit beside the largest announce
// a device that needs them sends: a long name and four endpoints with IPv6,
// with a credential, in the legacy framing senders still use. No bootstrap
// address: only a public Core relay sends one, and a public node never needs a
// discovered relay. Measured 2026-12-03 at 975 of 1022 bytes; more than this
// and the mesh trims the candidates first, the named relay last.
func TestDiscoveredRelaysFitTheLargestAnnounce(t *testing.T) {
	nk, _ := identity.NewNetworkKey()
	id, _ := identity.New()
	admin, _ := cred.NewAdmin()
	now := time.Now()
	name := "a-fairly-long-device-name"
	c, err := admin.Issue(id.DevicePub, id.WGPub[:], name, 42, now, 30*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := c.MarshalBinary()
	a := &Announce{Kind: KindAnnounce, DevicePub: id.DevicePub, WGPub: id.WGPub[:],
		Name: name, Seq: 1764763200123, Timestamp: now.Unix(),
		Endpoints:   []string{"[2a01:4f8:c17:1234::1]:51820", "203.0.113.4:51820", "192.168.0.9:51820", "10.0.0.5:51820"},
		Credential:  raw,
		BlindRelays: []string{"203.0.113.10:51830", "198.51.100.7:51820", "198.51.100.8:51820"}}
	sealed, err := Seal(nk, 1, id.DevicePriv, a)
	if err != nil {
		t.Fatalf("does not fit: %v", err)
	}
	got, err := OpenAnnounce(nk, 1, sealed, now)
	if err != nil || len(got.BlindRelays) != 3 {
		t.Fatalf("relays did not survive: %v, %v", got, err)
	}
}
