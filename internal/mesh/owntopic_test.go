package mesh

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/vpavlin/shrooms/internal/control"
	"github.com/vpavlin/shrooms/internal/identity"
	"github.com/vpavlin/shrooms/internal/topic"
	"github.com/vpavlin/shrooms/internal/waku"
)

// A message of ours is read on our topic and nowhere else (ADR-095): the same
// sealed bytes on another application's topic, or another mesh's, are dropped
// before any key is tried. Health's LastAnnounce is set by every successful
// open, so it says whether the cascade ran.
func TestOnlyOurTopicsAreOpened(t *testing.T) {
	nk, err := identity.NewNetworkKey()
	if err != nil {
		t.Fatal(err)
	}
	m := rememberingMesh(t, t.TempDir(), nil, nk)
	now := time.Now()
	sealed, err := control.NewKeyring(nk, nil).Seal(topic.Epoch(now), m.st.Identity.DevicePriv, control.Revoke{
		Kind: control.KindRevoke, DevicePub: m.st.Identity.DevicePub, Payload: []byte("not a revocation"), Timestamp: now.Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	event := func(contentTopic string) waku.Event {
		return waku.Event{JSON: `{"eventType":"message_received","message":{"payload":"` +
			base64.StdEncoding.EncodeToString(sealed) + `","contentTopic":"` + contentTopic + `"}}`}
	}

	other, _ := identity.NewNetworkKey()
	for _, ct := range []string{"/someone-else/1/x/proto", topic.Current(other, now)} {
		m.handle(event(ct))
		if !m.Health().LastAnnounce.IsZero() {
			t.Fatalf("a message on %s was opened", ct)
		}
	}
	m.handle(event(topic.Current(nk, now)))
	if m.Health().LastAnnounce.IsZero() {
		t.Fatal("a message on our own topic was not opened")
	}
}
