package mesh

import (
	"errors"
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
	if len(due) != 1 || !due[0].Expired || due[0].Fix != "shrooms admin renew --mesh home --lapsed" {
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
