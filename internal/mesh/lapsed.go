package mesh

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/vpavlin/shrooms/internal/control"
	"github.com/vpavlin/shrooms/internal/cred"
)

// Lapsed members: devices still announcing with a credential this mesh signed
// and that has run out.
//
// They are refused before the roster, and the roster was all a renewal sweep
// could see, so a device that came back after its expiry could never be
// renewed: the admin's own node renewed itself and reported nobody else. They
// are kept here instead, off the data plane, so status can name them and
// `shrooms admin renew --lapsed NAME` can renew one.
//
// Not renewed by an ordinary sweep: a lapsed device may be one that was lost
// and left to expire, so bringing it back is a decision about that device,
// made by naming it. A device that was ever revoked is not listed at all
// (cred.Tombstone).

// maxLapsed bounds the list. Only admin-signed credentials get in, so this is
// a limit on a mesh's own devices, not on strangers.
const maxLapsed = 64

type lapsedMember struct {
	devicePub []byte
	wgPub     []byte
	sealPub   []byte
	name      string
	notAfter  int64
	heard     time.Time
}

// noteLapsed records the device behind an announce refused only because its
// credential expired. c has passed every other check cred.VerifyBy makes.
func (m *Mesh) noteLapsed(a *control.Announce, c *cred.Credential, now time.Time) {
	// The same bindings an admitted announce needs: a member must not be able
	// to list another device, or another tunnel key, for renewal.
	if !bytes.Equal(c.DevicePub, a.DevicePub) || !bytes.Equal(c.WGPub, a.WGPub) {
		return
	}
	// Revoked now, or once: a revocation is forgotten when the credentials it
	// withdrew have expired, which is exactly when its device would turn up
	// here. The tombstone it leaves keeps the device off this list for good.
	if m.revoked.WasRevoked(c) {
		return
	}
	// Our own announce comes back from the bus; Members lists this device
	// from its own state.
	if m.st != nil && m.st.Identity != nil && bytes.Equal(c.DevicePub, m.st.Identity.DevicePub) {
		return
	}
	id := hex.EncodeToString(c.DevicePub)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lapsed == nil {
		m.lapsed = map[string]lapsedMember{}
	}
	if _, held := m.lapsed[id]; !held && len(m.lapsed) >= maxLapsed {
		// Full: the one heard longest ago makes room.
		var oldest string
		for k, l := range m.lapsed {
			if oldest == "" || l.heard.Before(m.lapsed[oldest].heard) {
				oldest = k
			}
		}
		delete(m.lapsed, oldest)
	}
	l := lapsedMember{
		devicePub: append([]byte(nil), c.DevicePub...),
		wgPub:     append([]byte(nil), c.WGPub...),
		name:      c.Name,
		notAfter:  c.NotAfter,
		heard:     now,
	}
	if len(c.SealPub) == 32 {
		l.sealPub = append([]byte(nil), c.SealPub...)
	}
	m.lapsed[id] = l
}

// forgetLapsed drops a device from the list: it was renewed, or revoked.
func (m *Mesh) forgetLapsed(devicePub []byte) {
	m.mu.Lock()
	delete(m.lapsed, hex.EncodeToString(devicePub))
	m.mu.Unlock()
}

// pruneLapsed drops devices not heard for ForgetAfter, as the roster does.
func (m *Mesh) pruneLapsed(now time.Time) {
	m.mu.Lock()
	for id, l := range m.lapsed {
		if now.Sub(l.heard) > ForgetAfter {
			delete(m.lapsed, id)
		}
	}
	m.mu.Unlock()
}

// lapsedMembers lists the lapsed devices that are not in the roster, by name.
//
// A peer whose credential ran out while it was in the roster stays there
// until ForgetAfter and is reported from there, with the expiry the roster's
// bookkeeping holds.
func (m *Mesh) lapsedMembers(inRoster map[string]bool) []Member {
	m.mu.Lock()
	out := make([]Member, 0, len(m.lapsed))
	for id, l := range m.lapsed {
		if inRoster[id] {
			continue
		}
		out = append(out, Member{
			DevicePub: l.devicePub,
			WGPub:     l.wgPub,
			SealPub:   l.sealPub,
			Name:      l.name,
			NotAfter:  time.Unix(l.notAfter, 0),
			Lapsed:    true,
		})
	}
	m.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return bytes.Compare(out[i].DevicePub, out[j].DevicePub) < 0
	})
	return out
}

// minLapsedKeyPrefix is the shortest start of a device key that names a
// lapsed device, in hex digits.
const minLapsedKeyPrefix = 8

// PickLapsed resolves what an admin wrote after --lapsed to lapsed members,
// returned as a set of device keys in hex. Each entry is a device's name or
// the start of its device key in hex, and must match exactly one lapsed
// member: renewing a lapsed device is a decision about that device.
func PickLapsed(members []Member, wants []string) (map[string]bool, error) {
	picked := map[string]bool{}
	for _, want := range wants {
		var hit []string
		for _, mem := range members {
			if !mem.Lapsed {
				continue
			}
			id := hex.EncodeToString(mem.DevicePub)
			if mem.Name == want || (len(want) >= minLapsedKeyPrefix && strings.HasPrefix(id, strings.ToLower(want))) {
				hit = append(hit, id)
			}
		}
		switch len(hit) {
		case 0:
			return nil, fmt.Errorf("no lapsed device is called %q", want)
		case 1:
			picked[hit[0]] = true
		default:
			for i := range hit {
				hit[i] = hit[i][:16]
			}
			return nil, fmt.Errorf("%d lapsed devices are called %q: name one by its device key (%s)",
				len(hit), want, strings.Join(hit, ", "))
		}
	}
	return picked, nil
}

// LapsedRef is what to write after --lapsed for a member: its name when that
// can be typed as it stands, or else the start of its device key.
func LapsedRef(mem Member) string {
	plain := mem.Name != ""
	for _, r := range mem.Name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			plain = false
		}
	}
	if plain && !strings.HasPrefix(mem.Name, "-") {
		return mem.Name
	}
	id := hex.EncodeToString(mem.DevicePub)
	if len(id) > 16 {
		id = id[:16]
	}
	return id
}
