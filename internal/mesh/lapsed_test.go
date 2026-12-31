package mesh

import (
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vpavlin/shrooms/internal/cred"
	"github.com/vpavlin/shrooms/internal/identity"
)

// lapsedFixture is a mesh with an authority and a peer whose credential ran
// out an hour before now.
func lapsedFixture(t *testing.T) (m *Mesh, admin *cred.Admin, auth *cred.Authority, peer *identity.Identity, expiredCred []byte, now time.Time) {
	t.Helper()
	admin, _ = cred.NewAdmin()
	auth, _ = cred.NewAuthority(admin.Pub)
	m, _ = meshFor(t, auth)
	m.roster = NewRoster(m.nk, make([]byte, 32))
	peer, err := identity.New()
	if err != nil {
		t.Fatal(err)
	}
	now = time.Now()
	expiredCred = issue(t, admin, auth, peer, 1, now.Add(-25*time.Hour), 24*time.Hour)
	return m, admin, auth, peer, expiredCred, now
}

func lapsedAmong(ms []Member) []Member {
	var out []Member
	for _, mem := range ms {
		if mem.Lapsed {
			out = append(out, mem)
		}
	}
	return out
}

// A device back after its credential expired is refused, and must still be
// somewhere a renewal sweep can find it: the roster never holds it again.
func TestADeviceBackAfterItsExpiryCanStillBeRenewed(t *testing.T) {
	m, _, _, peer, raw, now := lapsedFixture(t)

	err := m.checkMembership(announceFor(t, peer, raw), now)
	if !errors.Is(err, cred.ErrExpired) {
		t.Fatalf("an expired credential was not refused as expired: %v", err)
	}
	got := lapsedAmong(m.Members())
	if len(got) != 1 {
		t.Fatalf("lapsed members = %+v, want the one device", got)
	}
	if string(got[0].DevicePub) != string(peer.DevicePub) || string(got[0].WGPub) != string(peer.WGPub[:]) {
		t.Error("the lapsed member does not carry the keys its credential names")
	}
	if got[0].Name != "peer" || !got[0].NotAfter.Before(now) {
		t.Errorf("lapsed member = %+v, want the credential's name and its past expiry", got[0])
	}
	due := DueAmong("home", m.Members(), now)
	if len(due) != 1 || !due[0].Expired || due[0].Fix != "shrooms admin renew --mesh home --lapsed peer" {
		t.Errorf("due = %+v, want it expired with the command that renews a lapsed device", due)
	}
}

func TestARenewedDeviceIsNoLongerLapsed(t *testing.T) {
	m, admin, auth, peer, raw, now := lapsedFixture(t)
	m.checkMembership(announceFor(t, peer, raw), now)

	renewed := issue(t, admin, auth, peer, 2, now, 24*time.Hour)
	if err := m.checkMembership(announceFor(t, peer, renewed), now); err != nil {
		t.Fatalf("refused the renewed credential: %v", err)
	}
	if got := lapsedAmong(m.Members()); len(got) != 0 {
		t.Errorf("still lapsed after a valid announce: %+v", got)
	}
}

// A revoked device must not be offered for renewal, before or after it is
// heard again.
func TestARevokedDeviceIsNotLapsed(t *testing.T) {
	m, admin, _, peer, raw, now := lapsedFixture(t)
	m.revoked = cred.NewList()

	m.checkMembership(announceFor(t, peer, raw), now)
	r, err := admin.Revoke(peer.DevicePub, 5, time.Time{}, now)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := r.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	if !m.revoked.Add(r, wire) {
		t.Fatal("the revocation was not taken")
	}
	m.forgetLapsed(peer.DevicePub)

	m.checkMembership(announceFor(t, peer, raw), now)
	if got := lapsedAmong(m.Members()); len(got) != 0 {
		t.Errorf("a revoked device is offered for renewal: %+v", got)
	}
}

// Any member can read another's credential. One announcing somebody else's
// expired credential must not put a device on the renewal list.
func TestACopiedExpiredCredentialListsNobody(t *testing.T) {
	m, _, _, _, raw, now := lapsedFixture(t)
	thief, _ := identity.New()

	m.checkMembership(announceFor(t, thief, raw), now)
	if got := lapsedAmong(m.Members()); len(got) != 0 {
		t.Errorf("a copied credential listed a device: %+v", got)
	}
}

func TestAnotherMeshsExpiredCredentialListsNobody(t *testing.T) {
	m, _, _, peer, _, now := lapsedFixture(t)
	other, _ := cred.NewAdmin()
	otherAuth, _ := cred.NewAuthority(other.Pub)
	raw := issue(t, other, otherAuth, peer, 1, now.Add(-25*time.Hour), 24*time.Hour)

	m.checkMembership(announceFor(t, peer, raw), now)
	if got := lapsedAmong(m.Members()); len(got) != 0 {
		t.Errorf("a credential this mesh did not sign listed a device: %+v", got)
	}
}

func TestALapsedDeviceGoneQuietIsForgotten(t *testing.T) {
	m, _, _, peer, raw, now := lapsedFixture(t)
	m.checkMembership(announceFor(t, peer, raw), now)

	m.pruneLapsed(now.Add(ForgetAfter - time.Minute))
	if got := lapsedAmong(m.Members()); len(got) != 1 {
		t.Fatalf("forgotten while still inside ForgetAfter: %+v", got)
	}
	m.pruneLapsed(now.Add(ForgetAfter + time.Minute))
	if got := lapsedAmong(m.Members()); len(got) != 0 {
		t.Errorf("still listed after ForgetAfter of silence: %+v", got)
	}
}

func TestTheLapsedListIsBounded(t *testing.T) {
	m, admin, auth, first, raw, now := lapsedFixture(t)
	m.checkMembership(announceFor(t, first, raw), now)
	for i := 0; i < maxLapsed; i++ {
		id, _ := identity.New()
		c := issue(t, admin, auth, id, 1, now.Add(-25*time.Hour), 24*time.Hour)
		m.checkMembership(announceFor(t, id, c), now.Add(time.Duration(i+1)*time.Second))
	}
	got := lapsedAmong(m.Members())
	if len(got) != maxLapsed {
		t.Fatalf("holding %d lapsed devices, want the limit %d", len(got), maxLapsed)
	}
	for _, mem := range got {
		if string(mem.DevicePub) == string(first.DevicePub) {
			t.Error("the device heard longest ago was kept over newer ones")
		}
	}
}

// A revocation is forgotten once the credentials it withdrew have expired,
// which is when its device would start to look lapsed. It must not be offered
// for renewal then either, nor after a restart.
func TestADeviceRevokedOnceIsNeverLapsed(t *testing.T) {
	m, admin, _, peer, raw, now := lapsedFixture(t)
	m.revoked = cred.NewList()

	r, err := admin.Revoke(peer.DevicePub, 5, now.Add(time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := r.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	m.revoked.Add(r, wire)
	later := now.Add(2 * time.Hour)
	m.pruneForgotten(later)
	if m.revoked.Len() != 0 {
		t.Fatal("the revocation was not forgotten")
	}

	m.checkMembership(announceFor(t, peer, raw), later)
	if got := lapsedAmong(m.Members()); len(got) != 0 {
		t.Fatalf("a device revoked once is offered for renewal: %+v", got)
	}

	// As a restart finds it.
	m.revoked = cred.NewList()
	m.loadRevocations()
	m.checkMembership(announceFor(t, peer, raw), later)
	if got := lapsedAmong(m.Members()); len(got) != 0 {
		t.Errorf("offered for renewal after a restart: %+v", got)
	}
}

// If the tombstones cannot be written, the revocations must stay on disk: with
// the second write done and the first not, a restart would remember neither
// and offer the revoked device for renewal.
func TestARevocationStaysOnDiskUntilItsTombstoneIsWritten(t *testing.T) {
	m, admin, _, peer, raw, now := lapsedFixture(t)
	m.revoked = cred.NewList()

	r, err := admin.Revoke(peer.DevicePub, 5, now.Add(time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := r.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	m.revoked.Add(r, wire)
	m.saveRevocations()

	// A directory with something in it where the file belongs: the write fails.
	blocked := filepath.Join(m.st.Dir(), "revoked-once-default.json")
	if err := os.MkdirAll(filepath.Join(blocked, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	later := now.Add(2 * time.Hour)
	m.pruneForgotten(later)
	if m.revoked.Len() != 0 {
		t.Fatal("the revocation was not forgotten")
	}
	if got := len(m.st.Revocations(m.networkID)); got != 1 {
		t.Fatalf("%d revocations left on disk with no tombstone written, want 1", got)
	}

	// As a restart finds it, the write working again.
	if err := os.RemoveAll(blocked); err != nil {
		t.Fatal(err)
	}
	m.revoked = cred.NewList()
	m.loadRevocations()
	m.pruneForgotten(later)
	if got := len(m.st.Revocations(m.networkID)); got != 0 {
		t.Errorf("%d revocations still on disk once the tombstone was written", got)
	}
	m.revoked = cred.NewList()
	m.loadRevocations()
	m.checkMembership(announceFor(t, peer, raw), later)
	if got := lapsedAmong(m.Members()); len(got) != 0 {
		t.Errorf("offered for renewal after a restart: %+v", got)
	}
}

func TestALapsedDeviceIsPickedByNameOrKey(t *testing.T) {
	key := func(b byte) []byte { return append([]byte{b, 0xab, 0xcd, 0xef}, make([]byte, 28)...) }
	members := []Member{
		{Name: "laptop", DevicePub: key(1)},
		{Name: "phone", DevicePub: key(2), Lapsed: true},
		{Name: "tablet", DevicePub: key(3), Lapsed: true},
		{Name: "tablet", DevicePub: key(4), Lapsed: true},
	}
	got, err := PickLapsed(members, []string{"phone", "04ABCDEF"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !got[hex.EncodeToString(key(2))] || !got[hex.EncodeToString(key(4))] {
		t.Errorf("picked %v, want the phone and the second tablet", got)
	}
	for _, want := range []string{"laptop", "nobody", "tablet", "02ab"} {
		if _, err := PickLapsed(members, []string{want}); err == nil {
			t.Errorf("--lapsed %s picked a device: not lapsed, unknown, ambiguous or too short a key", want)
		}
	}
	if got, err := PickLapsed(members, nil); err != nil || len(got) != 0 {
		t.Errorf("naming nobody picked %v, %v", got, err)
	}
	if ref := LapsedRef(Member{Name: "my phone", DevicePub: key(2)}); ref != "02abcdef00000000" {
		t.Errorf("a name with a space is referred to as %q, want the device key", ref)
	}
}
