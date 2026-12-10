// Package mobile is the Kotlin-facing surface of the mesh, bound with
// `gomobile bind`.
//
// Deliberately narrow. gomobile supports a restricted type set — no maps, no
// slices of structs, no channels — and every type crossing the boundary becomes
// a generated Java class to keep in step. So the boundary is start, stop, a
// JSON snapshot, and setup; everything else stays inside Go, where it is
// already tested.
//
// Status is returned as JSON rather than as bound types precisely so that
// adding a field is not an API change on both sides. It is the same payload the
// CLI's `status --json` produces, so the app and the CLI read one schema.
package mobile

import (
	"context"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"

	"github.com/vpavlin/shrooms/internal/clip"
	"github.com/vpavlin/shrooms/internal/cred"
	dnssrv "github.com/vpavlin/shrooms/internal/dns"
	"github.com/vpavlin/shrooms/internal/identity"
	"github.com/vpavlin/shrooms/internal/invite"
	"github.com/vpavlin/shrooms/internal/mesh"
	"github.com/vpavlin/shrooms/internal/rendezvous"
	"github.com/vpavlin/shrooms/internal/state"
	"github.com/vpavlin/shrooms/internal/ustack"
	"github.com/vpavlin/shrooms/internal/v4"
	"github.com/vpavlin/shrooms/internal/waku"
	"github.com/vpavlin/shrooms/internal/wg"
)

// Protector is implemented by the Android side, forwarding to
// VpnService.protect.
//
// A socket created inside a VpnService routes through the tunnel. Ours carries
// the rendezvous and disco traffic the tunnel depends on, so an unprotected one
// makes the interface feed itself — and it fails silently. See ADR-016.
type Protector interface {
	Protect(fd int) bool
}

// Logger lets the app see what the daemon is doing without a log file.
type Logger interface {
	Log(level, message string)
}

var (
	mu      sync.Mutex
	running *session

	// node outlives a disconnect, deliberately.
	//
	// liblogosdelivery keeps process-global state that its destroy does not
	// release: creating a second node in the same process fails with
	// "Failed to initialize persistency instance - persistency already
	// initialized". On a phone, connect/disconnect/connect is the normal thing
	// to do, so the node is created once and only stopped and started again.
	//
	// The cost is that it is never destroyed while the process lives, which is
	// what Android does to processes anyway.
	node *waku.Node
)

type session struct {
	name    string
	suffix  string
	overlay string
	prefix  string

	// instances is one per mesh (ADR-015). The first is what the single-mesh
	// fields above describe, so an app that knows nothing about several meshes
	// sees what it always saw.
	instances []*meshInstance
	mux       *wg.Mux

	// st is the state this session loaded. Edits made while it runs must go
	// through it: a second State loaded from disk writes the whole file on its
	// next save, so anything it deleted comes back the moment a mesh advances
	// its sequence number.
	st *state.State

	cancel context.CancelFunc
	done   chan struct{}

	// Idle (ADR-092, idle.go): whether its meshes are asleep, whether this
	// device has idle turned off, and when the session began.
	idle          atomic.Bool
	stayConnected bool
	started       time.Time
	log           *slog.Logger

	// dnsIntercept and dnsServer are kept so status can report whether queries
	// are arriving at all.
	//
	// "Names do not resolve" has three completely different causes that look
	// identical from the outside: the query never reaches us, it reaches us and
	// we refuse it, or we answer and the platform ignores the reply. Counting
	// at both layers separates them, and guessing between them wasted a day.
	dnsIntercept *dnssrv.Intercept
	dnsServer    *dnssrv.Server

	// ustack is where clips are taken and sent from (ADR-083): this app is
	// outside its own tunnel, so the kernel cannot do it for it.
	ustack        *ustack.Stack
	clipListeners []net.Listener
}

// b32 matches how admin keys are written in a config: uppercase, unpadded.
var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// tap lets a join listen to the running node. See eventTap.
var tap eventTap

// meshInstance is one mesh running on the phone: its own WireGuard device and
// identity, on a virtual TUN carved out of the single descriptor Android gives.
type meshInstance struct {
	label string
	// networkID identifies the mesh itself, as opposed to what this device
	// currently calls it. A label is local and can be changed — by editing the
	// config, or by accepting an invite to a mesh this device is already on
	// under a different name — and when it is, the session is still running
	// with the old one. See resolveAll.
	networkID string
	mesh      *mesh.Mesh
	dev       *wg.Device
	aliases   *v4.Table
	self      netip.Addr
	prefix    netip.Prefix
	// port is the one this mesh's WireGuard device actually bound. Carried
	// rather than recomputed: it was worked out in one loop and needed in
	// another, and deriving it twice is how the config handed to the mesh
	// package ended up with the device's port instead of this one.
	port uint16
}

// Init creates a new mesh called meshName and returns its network key.
//
// The mesh is named because every first mesh is now: names are qualified
// everywhere — peer.<mesh>.mesh — so an unnamed mesh would be one nothing
// could reach by name (docs/one-kind-of-mesh.md). "default" is refused for
// the same reason: it is what the old unlabelled shape was called, not a name.
func Init(name, meshName, configDir string) (string, error) {
	if meshName == state.DefaultLabel {
		return "", fmt.Errorf("%q is not a mesh name — pick one you will want to type", meshName)
	}
	if err := state.ValidMeshLabel(meshName); err != nil {
		return "", err
	}
	cfg, _, err := setup(configDir, name, meshName, "")
	if err != nil {
		return "", err
	}
	return cfg.MeshSet[meshName].NetworkKey, nil
}

// Join is gone: a raw network key no longer makes this device a member.
//
// It was the prototype, and the desktop lost the same thing on 2026-08-27 —
// `shrooms join <KEY>` and `shrooms set-key`. The key WAS the membership, so
// everybody holding it was a member and nobody could be removed without
// changing it for everybody.
//
// JoinWithInvite is the way in. It carries the same key sealed to this one
// device for fifteen minutes, and what makes the device a member afterwards is
// an admin-signed credential that can be revoked (ADR-017, ADR-018).
//
// Kept as a stub rather than deleted, because gomobile bindings are consumed by
// an app that may be older than the library: an app still calling this gets a
// sentence it can show instead of a method that is not there.
func Join(key, name, configDir string) error {
	return errors.New("joining with a network key has been removed — scan or " +
		"paste an invite instead. Ask someone on the mesh to run `shrooms " +
		"invite`, or use the invite button in their app")
}

// JoinWithInvite redeems an invite token (ADR-017): the phone's way onto a mesh
// that admits devices by credential rather than by holding the network key.
//
// Blocking, so Kotlin must call it off the main thread. It runs a rendezvous
// node for the length of the exchange and throws it away — the app's own node
// is not running yet, since there is nothing to run it for until this returns.
//
// On success the device has a config, the mesh's admin keys, and a credential
// signed for the keys generated here. On failure it has written nothing.
func JoinWithInvite(token, name, configDir string, timeoutSeconds int) error {
	cfgPath, _ := paths(configDir)
	if _, err := os.Stat(cfgPath); err == nil {
		return errors.New("this device has already joined a mesh")
	}
	return joinInvite(token, name, "", configDir, timeoutSeconds)
}

// fleetFor is the fleet settings a node on this device should use: the shipped
// defaults, overridden by whatever this device's config already says.
//
// One function because the node and the log line must agree. A join that never
// meets its inviter is usually two devices on different fleets — "both sides
// work perfectly and never meet", as internal/mesh/invite.go puts it — and a
// log line that reported the defaults while the node used something else would
// hide exactly that.
func fleetFor(cfgPath string) state.Config {
	fleet := phoneDefaults()
	if onDisk, err := state.LoadConfigUnvalidated(cfgPath); err == nil {
		if onDisk.Preset != "" {
			fleet.Preset = onDisk.Preset
		}
		if onDisk.Mode != "" {
			fleet.Mode = onDisk.Mode
		}
		fleet.ClusterID = onDisk.ClusterID
		fleet.EntryNodes = onDisk.EntryNodes
		fleet.NameServers = onDisk.NameServers
	}
	return fleet
}

// noteJoinAttempt records what an enrolment is about to try, in the file
// Diagnostics reads.
//
// Until this existed, a device that had not joined yet produced no diagnostics
// at all: the log is written by the session logger, and there is no session
// before the first mesh. So the one moment somebody most needs to see the
// fleet settings — a tablet stuck on the join screen, 2026-09-25 — was the one
// moment nothing was recorded, and the app's own screen has no way to show it
// either.
func noteJoinAttempt(configDir string, fleet state.Config, reusing bool) {
	where := "started a node for this"
	if reusing {
		where = "reusing the running node"
	}
	appendLog(configDir, "INFO", fmt.Sprintf(
		"redeeming an invite: preset=%s cluster=%d entry_nodes=%d mode=%s, %s",
		fleet.Preset, fleet.ClusterID, len(fleet.EntryNodes), fleet.Mode, where))
}

// noteJoinResult records how it ended, so a timeout is distinguishable from a
// refusal when somebody sends the diagnostics in.
func noteJoinResult(configDir string, err error) {
	if err == nil {
		appendLog(configDir, "INFO", "the invite was accepted")
		return
	}
	appendLog(configDir, "ERROR", "the invite was not accepted: "+err.Error())
}

// NoteRestart records that somebody restarted the app by hand, so the next
// diagnostics say why the log begins again.
//
// The delivery node is process-global and cannot be rebuilt in place: a node
// that never reached the fleet stays that way for the life of the process.
// Before the first mesh there is no session and therefore no watchdog, so the
// only cure is ending the process — which a tablet owner discovered on
// 2026-09-25 by force-stopping the app after two invites went nowhere.
//
// It also closes the running session's record, as SessionRebuilt does: the
// watchdog's restart ends the process with a kill, and the next start read
// the record left open as one, listing the watchdog's own restarts as
// "KILLED" among Android's (a phone on 2026-10-31, twice in a morning).
func NoteRestart(configDir, why string) {
	appendLog(configDir, "WARN", "restarting the app on purpose: "+why)
	sessionRestarted(configDir, why)
}

// NoteWatchdog records what the app's watchdog decided not to do, in the log
// Diagnostics shows.
//
// Its holds (no usable network, a network still settling) went only to
// Android's own log, so a phone whose delivery stayed dead for hours after an
// airplane-mode toggle (2026-11-03) sent diagnostics that could not say
// whether the watchdog had seen the fault and waited, or never seen it.
func NoteWatchdog(configDir, what string) {
	appendLog(configDir, "INFO", "watchdog: "+what)
}

// joinInvite records the attempt around the exchange, so a device that has
// never joined still leaves something for Diagnostics to show.
//
// A wrapper rather than a defer inside: the exchange returns unnamed errors
// from a dozen places, and a deferred closure over a local `err` would have
// reported every one of them as a success.
func joinInvite(token, name, label, configDir string, timeoutSeconds int) error {
	cfgPath, _ := paths(configDir)
	mu.Lock()
	reusing := node != nil && running != nil
	mu.Unlock()
	noteJoinAttempt(configDir, fleetFor(cfgPath), reusing)
	err := redeemInvite(token, name, label, configDir, timeoutSeconds)
	noteJoinResult(configDir, err)
	return err
}

// redeemInvite is the exchange itself. label empty writes the single-mesh form;
// otherwise the mesh is added alongside whatever is already there.
func redeemInvite(token, name, label, configDir string, timeoutSeconds int) error {
	cfgPath, stateDir := paths(configDir)
	secret, err := invite.ParseToken(token)
	if err != nil {
		return err
	}
	if timeoutSeconds <= 0 || timeoutSeconds > 900 {
		timeoutSeconds = 120
	}

	// The identity first: it is what the credential names, and generating it
	// here means the keys in the request are the keys this device keeps.
	st, err := state.LoadOrCreateState(stateDir)
	if err != nil {
		return fmt.Errorf("state: %w", err)
	}
	if name == "" {
		name = "phone"
	}

	// The node this device is already using, if it has one.
	//
	// Starting a second one here did not work and could not: the library has a
	// single global event callback, so a join attempted while the mesh was up
	// simply never heard an answer. It also used the shipped fleet defaults
	// rather than this device's, which is a second way to hear nothing.
	mu.Lock()
	live := node
	running := running != nil
	mu.Unlock()

	var tr invite.Transport
	switch {
	case live != nil && running:
		msgs, detach := tap.attach()
		defer detach()
		tr = tapTransport{node: live, msgs: msgs}

	default:
		// One node per process, always. The library keeps process-global
		// persistency that Close does not release, so a second node fails with
		// "Persistency already initialised with rootDir ... cannot re-init" and
		// the app is stuck until it is force-stopped.
		//
		// This used to create a throwaway node here and close it, which broke
		// two ways: redeeming an invite before ever connecting poisoned the
		// first connect, and redeeming after a disconnect hit it immediately,
		// because the node deliberately outlives a disconnect and `running` is
		// nil by then. The old condition required both, so the second case fell
		// through to creating one anyway.
		// The invite may name somewhere to start (ADR-031): a mesh Core node,
		// so a new phone does not depend on the public fleet to hear its own
		// invite answered. The CLI has always read it; the phone did not.
		n, err := sharedNode(cfgPath, invite.BootFromToken(token))
		if err != nil {
			return err
		}
		// Started here rather than at creation because a node kept from an
		// earlier connect is already built and merely stopped.
		//
		// Under the same lock that guards creating it, which it was not. Start
		// holds mu across its own node.Start(); this path released mu when
		// sharedNode returned and then started the node unguarded, so a connect
		// arriving alongside an enrolment could start the one native node from
		// two threads at once. The library's state is process-global, and its
		// own comment above says a second one is not a thing that can be made
		// to work — starting one twice is the same problem wearing a different
		// hat.
		if err := startNode(n); err != nil {
			return fmt.Errorf("start rendezvous plane: %w", err)
		}
		// Stopped, never closed, and only when nothing else wants it: an
		// enrolment that does not go on to connect should not leave the radio
		// busy.
		defer func() {
			if meshIdle() {
				_ = n.Stop()
			}
		}()
		tr = rendezvous.InviteTransport(n)
	}
	// No blind wait: on a cold node, rendezvous.InviteTransport tells
	// invite.Redeem when the node is connected, and Redeem waits for that before
	// asking. A running session's node (tapTransport) is already connected.
	// The fixed three seconds that was here is what three devices lost the
	// answer to on 2026-09-29.

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSeconds)*time.Second)
	defer cancel()

	base := &invite.Request{
		DevicePub: st.Identity.DevicePub,
		WGPub:     st.Identity.WGPub[:],
		SealPub:   st.Identity.SealPub[:],
		Name:      name,
	}
	// An additional mesh takes two rounds: this device cannot derive the
	// identity it will use on a mesh it has not been told about yet (ADR-017).
	// Without it a phone on two invited meshes announces the same device key to
	// both, which is visible to anyone in both and is what per-mesh identities
	// exist to prevent. The first mesh keeps the base identity, because that is
	// what the single-mesh config form means.
	// label is empty for the device's FIRST mesh (JoinWithInvite) and set for an
	// additional one (JoinAnotherWithInvite). Only an additional mesh derives an
	// identity; the first keeps the base keys, whatever it ends up called.
	var resp *invite.Response
	if label != "" {
		resp, err = invite.RedeemForMesh(ctx, tr, secret, base,
			func(r *invite.Response) (*invite.Request, error) {
				id, err := state.MeshIDFromInvite(r.MeshID, r.NetworkKey)
				if err != nil {
					return nil, err
				}
				ms, err := st.MeshState(id, false)
				if err != nil {
					return nil, err
				}
				return &invite.Request{
					DevicePub: ms.Identity.DevicePub,
					WGPub:     ms.Identity.WGPub[:],
					SealPub:   ms.Identity.SealPub[:],
					Name:      name,
				}, nil
			})
	} else {
		resp, err = invite.Redeem(ctx, tr, secret, base)
	}
	if err != nil {
		return errors.New("no answer — is `shrooms invite` still running on the other machine?")
	}

	nk, err := identity.NetworkKeyFromBytes(resp.NetworkKey)
	if err != nil {
		return err
	}
	// An additional mesh keeps everything already configured and adds itself;
	// a first one writes the config.
	first := label == ""
	cfg := phoneDefaults()
	if existing, err := state.LoadConfig(cfgPath); err == nil {
		cfg = existing
	}
	// The device name is config-wide, so setting it here would rename this
	// device on every mesh it is already on — which is what happened: a phone
	// called "nothing" became "a063" on the mesh it had been using for weeks.
	if first {
		cfg.Name = name
	}
	var adminKeys []string
	for _, k := range resp.AdminKeys {
		if !cred.ValidAdminKey(k) {
			return errors.New("the invitation carried a malformed admin key")
		}
		adminKeys = append(adminKeys, b32.EncodeToString(k))
	}
	if first {
		// Named, like every first mesh now: the name the inviting device uses
		// for it, else one derived from the mesh id. A first mesh used to be
		// written into the top-level fields and so became "default", which
		// answers only to peer.mesh — a tablet joined "office" on 2026-09-29
		// and could reach nothing by the names the rest of the mesh used
		// (docs/one-kind-of-mesh.md).
		meshName, from := state.ChooseMeshLabel("", resp.Label, state.NetworkID(nk), nil)
		appendLog(configDir, "INFO", fmt.Sprintf("calling the mesh %q (%s)", meshName, from))
		label = meshName
		cfg = cfg.WithFirstMesh(label, state.Mesh{NetworkKey: nk.String(), AdminKeys: adminKeys})
	} else {
		if cfg.MeshSet == nil {
			cfg.MeshSet = map[string]state.Mesh{}
		}
		cfg.MeshSet[label] = state.Mesh{
			Label: label, NetworkKey: nk.String(), AdminKeys: adminKeys,
		}
	}
	if err := cfg.Validate(); err != nil {
		return err
	}

	// The credential is checked before anything is written, so a failed join
	// leaves the device exactly as it was rather than half-joined.
	//
	// Both checks, which is the point: the signature here, and — below, before
	// the config is written — that it names the identity this mesh will
	// announce with. Only the signature used to run first. The second check
	// lives in SetMeshCredentialFor and used to run after WriteConfig, so a
	// credential for the wrong keys left the config listing a mesh with no
	// credential stored. On the FIRST mesh that is unrecoverable from inside
	// the app: JoinWithInvite then refuses with "this device has already joined
	// a mesh" and LeaveMesh refuses to leave the only one, so the remedy was
	// clearing app data, which destroys the device identity for every mesh.
	if len(resp.Credential) > 0 {
		c, err := cred.UnmarshalCredential(resp.Credential)
		if err != nil {
			return fmt.Errorf("the invitation carried a malformed credential: %w", err)
		}
		// The authority of the mesh being joined, which is on its own entry
		// whether it is the first mesh or an additional one.
		auth, err := cfg.MeshSet[label].Authority()
		if err != nil {
			return err
		}
		if auth != nil {
			if err := cred.VerifyBy(auth, c, time.Now()); err != nil {
				return fmt.Errorf("the credential does not verify: %w", err)
			}
		}
	}

	if len(resp.Credential) > 0 {
		// Stored against the identity the credential actually names. The first
		// mesh keeps this device's base identity, which is what the single-mesh
		// config form means; an additional mesh uses the identity derived in
		// the second round of the exchange (ADR-017). Getting this flag wrong
		// derives a fresh identity beside a credential naming another, and
		// every peer then refuses this device — correctly, and silently.
		//
		// Before the config is written, because this is the call that rejects a
		// credential naming the wrong keys. An orphan credential for a mesh the
		// config does not list is inert; a config listing a mesh with no
		// credential is a phone that cannot join and cannot back out.
		if err := st.SetMeshCredentialFor(state.NetworkID(nk), first, resp.Credential); err != nil {
			return err
		}
	}
	if err := state.WriteConfig(cfgPath, cfg); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	return nil
}

// InviteToken reports whether scanned text is an enrolment invite, and returns
// it in canonical form. Empty means it is not one — it may still be a network
// key, which InviteKey handles.
func InviteToken(scanned string) string {
	s, err := invite.ParseToken(scanned)
	if err != nil {
		return ""
	}
	return s.String()
}

// Configured reports whether this device has already been set up, so the app
// knows whether to show the join screen.
func Configured(configDir string) bool {
	_, err := os.Stat(filepath.Join(configDir, "config.toml"))
	return err == nil
}

// OverlayAddress returns this device's address on the mesh, or "" if not yet
// configured. Derived from the device key, so it is stable for the life of the
// installation.
func OverlayAddress(configDir string) string {
	nk, id, ok := primaryOf(configDir)
	if !ok {
		return ""
	}
	return identity.OverlayAddr(nk, id.DevicePub).String()
}

// primaryOf is the mesh the tunnel is built around — the first active one, the
// same one Start picks — with its key and the identity it announces.
//
// These answers used to come from cfg.Key(), the config's TOP-LEVEL network
// key. A first mesh stopped living there on 2026-09-29 (every mesh is named
// now, docs/one-kind-of-mesh.md), so on every device that joined afterwards
// OverlayAddress returned "" and connecting failed with "no overlay address;
// config unreadable" — the first thing a pocophone saw after its first
// successful join. OverlayV4 and DNSAddress had the same bug quietly: no IPv4
// alias, and no resolver address, so names would not have worked either.
//
// Read-only on purpose. State.MeshState CREATES an entry and derives an
// identity for a mesh it has not seen, and these are questions the app asks
// before anything has started; asking must not change the answer.
func primaryOf(configDir string) (identity.NetworkKey, *identity.Identity, bool) {
	cfg, st, err := load(configDir)
	if err != nil {
		return identity.NetworkKey{}, nil, false
	}
	meshes := cfg.Active()
	if len(meshes) == 0 {
		return identity.NetworkKey{}, nil, false
	}
	m := meshes[0]
	nk, err := m.Key()
	if err != nil {
		return identity.NetworkKey{}, nil, false
	}
	if m.InheritsIdentity {
		return nk, st.Identity, true
	}
	// A mesh with its own identity has one only once it has been started or
	// joined; before that there is no address to report, which is the truth.
	if ms, ok := st.Meshes[state.NetworkID(nk)]; ok && ms != nil && ms.Identity != nil {
		return nk, ms.Identity, true
	}
	return identity.NetworkKey{}, nil, false
}

// OverlayV4 returns this device's synthetic IPv4 address, or "" if the device
// is not configured (ADR-021).
//
// The VpnService needs it before anything starts: an address the interface does
// not hold is an address the operating system will not send us packets for.
func OverlayV4(configDir string) string {
	nk, id, ok := primaryOf(configDir)
	if !ok {
		return ""
	}
	t := v4.NewTable(state.NetworkID(nk), v4.Entry{
		Overlay:   identity.OverlayAddr(nk, id.DevicePub),
		DevicePub: id.DevicePub,
	}, nil)
	return t.Self().String()
}

// liveState is the state the running session loaded, or a fresh one.
//
// Anything that edits state while the mesh is up must use this. Two State
// values over one file do not merge: each writes the whole thing, so an edit
// made through a second copy is undone by the first mesh to advance its
// sequence number — which is every 45 seconds.
func liveState(stateDir string) *state.State {
	mu.Lock()
	s := running
	mu.Unlock()
	if s != nil && s.st != nil {
		return s.st
	}
	st, err := state.LoadOrCreateState(stateDir)
	if err != nil {
		return nil
	}
	return st
}

// SetMeshEnabled switches a mesh on or off without leaving it.
//
// Takes effect on the next connect: the tunnel's addresses and routes are
// built when it comes up.
func SetMeshEnabled(configDir, label string, enabled bool) error {
	cfgPath, _ := paths(configDir)
	cfg, err := state.LoadConfig(cfgPath)
	if err != nil {
		return err
	}
	m, ok := cfg.MeshSet[label]
	if !ok {
		// The ORIGINAL mesh, described by the config's top-level fields rather
		// than by a [mesh.<label>] block. It used to be unleavable, and the
		// error said so — "or it is the original one" — which on a phone means
		// the option simply does not exist, with no way to reach it and no
		// `config flatten` to run first.
		//
		// That made the desktop and the phone disagree about something they
		// should not: the same operation, possible on one and not the other,
		// for a reason that is a config FORMAT rather than anything about the
		// mesh. Flattening is exactly what the CLI does before removing it, so
		// do that here rather than asking somebody to clear the app's data.
		//
		// Guarded by the check above: this is never the only mesh, so
		// flattening cannot leave the device with nothing.
		flat, ferr := cfg.Flatten()
		if ferr != nil {
			return ferr
		}
		if verr := flat.Validate(); verr != nil {
			return fmt.Errorf("the flattened config does not validate, so nothing "+
				"was changed: %w", verr)
		}
		if m, ok = flat.MeshSet[label]; !ok {
			return fmt.Errorf("no mesh called %q", label)
		}
		cfg = flat
	}
	m.Disabled = !enabled
	cfg.MeshSet[label] = m
	return state.WriteConfig(cfgPath, cfg)
}

// LeaveMesh removes one mesh from this device, keeping the others.
//
// The way back from a join that went wrong. Without it a device with a broken
// mesh entry — a credential stored against the wrong identity, say — had no
// remedy but clearing the app's data, which throws away the identity of every
// other mesh with it.
//
// Refuses the last one: leaving that is "forget everything", which is what
// clearing app data is for, and doing it by accident is expensive.
func LeaveMesh(configDir, label string) error {
	cfgPath, stateDir := paths(configDir)
	cfg, err := state.LoadConfig(cfgPath)
	if err != nil {
		return err
	}
	if len(cfg.Meshes()) < 2 {
		return errors.New("this is the only mesh; clear the app's data to start over")
	}
	m, ok := cfg.MeshSet[label]
	if !ok {
		// The ORIGINAL mesh, described by the config's top-level fields rather
		// than by a [mesh.<label>] block. It used to be unleavable, and the
		// error said so — "or it is the original one" — which on a phone means
		// the option simply does not exist, with no way to reach it and no
		// `config flatten` to run first.
		//
		// That made the desktop and the phone disagree about something they
		// should not: the same operation, possible on one and not the other,
		// for a reason that is a config FORMAT rather than anything about the
		// mesh. Flattening is exactly what the CLI does before removing it, so
		// do that here rather than asking somebody to clear the app's data.
		//
		// Guarded by the check above: this is never the only mesh, so
		// flattening cannot leave the device with nothing.
		flat, ferr := cfg.Flatten()
		if ferr != nil {
			return ferr
		}
		if verr := flat.Validate(); verr != nil {
			return fmt.Errorf("the flattened config does not validate, so nothing "+
				"was changed: %w", verr)
		}
		if m, ok = flat.MeshSet[label]; !ok {
			return fmt.Errorf("no mesh called %q", label)
		}
		cfg = flat
	}
	nk, err := m.Key()
	if err == nil {
		// The state entry too, so re-joining starts clean rather than
		// inheriting whatever was wrong — through the running session's state
		// if there is one, because a second copy loaded from disk would be
		// overwritten wholesale the next time a mesh saved.
		if st := liveState(stateDir); st != nil {
			delete(st.Meshes, state.NetworkID(nk))
			_ = st.Save()
		}
	}
	delete(cfg.MeshSet, label)
	return state.WriteConfig(cfgPath, cfg)
}

// DeviceName is what this device calls itself on every mesh it is on.
func DeviceName(configDir string) string {
	cfg, _, err := load(configDir)
	if err != nil {
		return ""
	}
	return cfg.Name
}

// SetDeviceName renames this device.
//
// One name for every mesh, because that is what the config holds and what the
// announce carries. Renaming takes effect on the next connect: the name rides
// the announce, and peers keep the old one until they hear a new one.
func SetDeviceName(configDir, name string) error {
	cfgPath, _ := paths(configDir)
	cfg, err := state.LoadConfig(cfgPath)
	if err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("a device needs a name")
	}
	if name == cfg.Name {
		return nil
	}
	cfg.Name = name
	if err := cfg.Validate(); err != nil {
		return err
	}
	return state.WriteConfig(cfgPath, cfg)
}

// MeshesJSON lists every mesh this device belongs to, with the address and
// routes VpnService.Builder must install for it (ADR-015).
//
// One call rather than several, because the Builder needs all of it before the
// tunnel exists, and a phone with two meshes that routed only one would look
// like a mesh that silently does not work.
func MeshesJSON(configDir string) string {
	cfg, st, err := load(configDir)
	if err != nil {
		return "[]"
	}
	type entry struct {
		Label    string `json:"label"`
		Disabled bool   `json:"disabled,omitempty"`
		Overlay  string `json:"overlay"`
		Prefix   string `json:"prefix"`
		V4       string `json:"v4"`
		V4Block  string `json:"v4_block"`
	}
	var out []entry
	// Assigned over the meshes that RUN, which is the set the tunnel assigns
	// over (see Start). A block depends on the whole set — two meshes can prefer
	// the same one and the loser is probed onto the next — so computing this
	// over cfg.Meshes() while the tunnel computes it over cfg.Active() gave a
	// mesh one block here and a different one there whenever a switched-off
	// mesh collided with a running one. Android then installed the route for a
	// range nothing translated into, so every synthetic IPv4 address the
	// resolver handed out for that mesh went nowhere. IPv6 was unaffected,
	// which is what made it so hard to see: a terminal resolves and connects
	// over v6 and looks perfect, while a browser races A against AAAA and
	// fails whenever the A wins.
	blocks := meshBlocks(cfg.Active())
	for _, m := range cfg.Meshes() {
		nk, err := m.Key()
		if err != nil {
			continue
		}
		networkID := state.NetworkID(nk)
		ms, err := st.MeshState(networkID, m.InheritsIdentity)
		if err != nil {
			continue
		}
		self := identity.OverlayAddr(nk, ms.Identity.DevicePub)
		// Reported for a mesh that is switched off as well as one that is on.
		// The identity and the address exist either way — they are derived, not
		// allocated — and hiding them made a mesh look half-forgotten rather
		// than simply not running.
		e := entry{
			Label:    m.Label,
			Disabled: m.Disabled,
			Overlay:  self.String(),
			Prefix:   nk.Prefix().String(),
		}
		// The synthetic IPv4 side exists only while the mesh runs, because it is
		// the running instance that translates into it. A switched-off mesh has
		// no block, and saying it had one is what would put a route on the
		// tunnel with nothing behind it.
		if block, running := blocks[networkID]; running {
			aliases := v4.NewTableIn(block,
				v4.Entry{Overlay: self, DevicePub: ms.Identity.DevicePub}, nil)
			e.V4, e.V4Block = aliases.Self().String(), aliases.Block().String()
		}
		out = append(out, e)
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// JoinAnotherWithInvite redeems an invite for an ADDITIONAL mesh, keeping the
// ones this device already has.
//
// label is what this phone calls it. There is no way to learn it later: mesh
// names are local and never travel on the wire.
func JoinAnotherWithInvite(token, label, name, configDir string, timeoutSeconds int) error {
	cfg, _, err := load(configDir)
	if err != nil {
		return fmt.Errorf("this device has no mesh yet; use JoinWithInvite: %w", err)
	}
	if label == "" {
		return errors.New("an additional mesh needs a name to tell it apart")
	}
	for _, m := range cfg.Meshes() {
		if m.Label == label {
			return fmt.Errorf("this device already has a mesh called %q", label)
		}
	}
	return joinInvite(token, name, label, configDir, timeoutSeconds)
}

// OverlayV4Range is the range the synthetic addresses come from, as
// "address/bits", for the route the VpnService has to install.
func OverlayV4Range() string {
	// The whole range: the app has one mesh, and routing the umbrella is
	// correct while that is true. A multi-mesh app must route each mesh's
	// block separately, as the daemon does.
	return v4.Prefix.String()
}

// NetworkKey returns the mesh key, for showing a QR code to another device.
func NetworkKey(configDir string) string {
	cfg, _, err := load(configDir)
	if err != nil {
		return ""
	}
	return cfg.NetworkKey
}

// Mode returns the rendezvous node mode, "Core" or "Edge", or "" if the device
// is not configured yet.
func Mode(configDir string) string {
	cfg, _, err := load(configDir)
	if err != nil {
		return ""
	}
	return cfg.Mode
}

// SetMode changes the node mode and persists it.
//
// Core relays for the whole cluster and cost ~20 MB/h measured idle, most of it
// other applications' traffic; Edge subscribes and forwards nothing, at
// ~3 MB/h. On a phone that difference is a data plan and a battery, so the
// setting has to be reachable without editing a file — which on Android is not
// a thing anyone can do.
//
// Takes effect on the next connect: the node is built at Start, and rebuilding
// it under a live tunnel would drop the tunnel to change a preference.
func SetMode(configDir, mode string) error {
	cfg, _, err := load(configDir)
	if err != nil {
		return err
	}
	switch mode {
	case state.ModeCore, state.ModeEdge:
	default:
		return fmt.Errorf("mode %q is not a node mode", mode)
	}
	cfg.Mode = mode
	cfgPath, _ := paths(configDir)
	return state.WriteConfig(cfgPath, cfg)
}

// meshBlocks assigns each configured mesh its slice of the synthetic IPv4
// range, across the whole set.
//
// Per mesh and not per network id, because two ids land on the same block about
// once in sixteen and both meshes would then route the same /19 — one route,
// one translator, and every packet for the other mesh dropped by a table that
// has never heard of it (ADR-021).
func meshBlocks(meshes []state.Mesh) map[string]netip.Prefix {
	ids := make([]string, 0, len(meshes))
	for _, m := range meshes {
		nk, err := m.Key()
		if err != nil {
			continue
		}
		ids = append(ids, state.NetworkID(nk))
	}
	return v4.Blocks(ids)
}

// AnnounceServices reports whether this device tells its peers which service
// names it publishes (ADR-023).
func AnnounceServices(configDir string) bool {
	cfg, _, err := load(configDir)
	if err != nil {
		return false
	}
	return cfg.AnnounceServices
}

// SetAnnounceServices turns that on or off.
//
// Reachable from the phone because it is a disclosure decision, and the person
// making it is holding the phone rather than editing a config file. It applies
// on the next connect, like the node mode: the list goes out on a timer the
// running session owns.
//
// A phone rarely publishes services itself, so this mostly matters as the
// setting people find while wondering why a peer's services are visible and
// theirs are not.
func SetAnnounceServices(configDir string, on bool) error {
	cfg, _, err := load(configDir)
	if err != nil {
		return err
	}
	cfg.AnnounceServices = on
	cfgPath, _ := paths(configDir)
	return state.WriteConfig(cfgPath, cfg)
}

// SetDNSSuffix sets the domain this device answers for (ADR-032).
//
// Returns a warning rather than an error for a suffix that is valid and
// somebody else's: whose domain it is, is the user's business, and the phone
// should say so rather than refuse. An empty string restores the default, which
// is what a form's "reset" wants and saves the app knowing what the default is.
//
// Takes effect when the tunnel is next started, because the search domain is
// handed to VpnService.Builder as the interface is built.
func SetDNSSuffix(configDir, suffix string) (string, error) {
	suffix = strings.ToLower(strings.Trim(strings.TrimSpace(suffix), "."))
	warn := ""
	if suffix != "" {
		var err error
		if warn, err = dnssrv.ValidSuffix(suffix); err != nil {
			return "", err
		}
	}
	cfg, _, err := load(configDir)
	if err != nil {
		return "", err
	}
	cfg.HostsSuffix = suffix
	cfgPath, _ := paths(configDir)
	if err := state.WriteConfig(cfgPath, cfg); err != nil {
		return "", err
	}
	return warn, nil
}

// DefaultDNSSuffix is what the app should offer as the default, so it does not
// have to carry its own copy of the answer.
func DefaultDNSSuffix() string { return dnssrv.DefaultSuffix }

// LegacyDNSSuffix is the suffix still answered alongside the configured one, so
// a settings screen can say that old names keep working.
func LegacyDNSSuffix() string { return dnssrv.LegacySuffix }

// lifecycle serialises starting and stopping a session, end to end. See Start
// for what interleaving them did.
var lifecycle sync.Mutex

// fwd is the live DNS forwarder, so its upstream list can be replaced without
// restarting the tunnel.
var fwd atomic.Pointer[forwarder]

// SetDNSServers replaces the upstream resolvers used for names that are not
// ours, as a comma-separated list from ConnectivityManager.
//
// Must be called whenever the underlying network changes. The list captured at
// connect belongs to the network the phone was on then; after roaming, every
// non-mesh query fails slowly against resolvers that are no longer reachable,
// and Android responds by dropping our resolver altogether — which takes .mesh
// names with it, since the same resolver serves them.
//
// Returns false if the list held nothing usable, in which case the previous one
// is kept: a phone between networks reports no resolvers for a moment, and
// forwarding to nothing is worse than forwarding to something stale.
func SetDNSServers(servers string) bool {
	f := fwd.Load()
	if f == nil {
		return false
	}
	return f.Set(servers)
}

// NetworkChanged is called by the app when the phone's network changes, with
// the device's addresses on the new network as a comma-separated list.
//
// The addresses are stored for every announce from now on
// (mesh.ProvideLocalAddrs), and each running mesh drops the old observations
// and announces at once (mesh.NetworkChanged). Values that do not parse are
// skipped. Returns how many addresses were taken, for the app's log. Works
// with no session running too, so the first announce after Start has them.
func NetworkChanged(addresses string) int {
	addrs := parseLocalAddresses(addresses)
	mesh.ProvideLocalAddrs(addrs)

	mu.Lock()
	s := running
	mu.Unlock()
	if s != nil {
		// A new network is a new set of paths to find: not idle for that.
		wake("network changed")
		for _, in := range s.instances {
			if in.mesh != nil {
				in.mesh.NetworkChanged()
			}
		}
	}
	return len(addrs)
}

// parseLocalAddresses parses a comma-separated list of IP addresses, ignoring
// whitespace and any zone suffix ("fe80::1%wlan0").
func parseLocalAddresses(csv string) []netip.Addr {
	var out []netip.Addr
	for _, f := range strings.Split(csv, ",") {
		f = strings.TrimSpace(f)
		if i := strings.IndexByte(f, '%'); i >= 0 {
			f = f[:i]
		}
		if f == "" {
			continue
		}
		a, err := netip.ParseAddr(f)
		if err != nil {
			continue
		}
		out = append(out, a)
	}
	return out
}

// Start brings the mesh up on a TUN descriptor from VpnService.Builder.
//
// The descriptor is dup'd, because Go's os.File takes ownership and would close
// the caller's copy — leaving Android holding a closed interface.
func Start(tunFd int, configDir string, dnsServers string, p Protector, l Logger) error {
	// A whole transition at a time, and not with mu, which Running and
	// StatusJSON take on every poll and which must stay cheap.
	//
	// stopSession clears `running` first and then spends up to five seconds
	// tearing the old session down. In that window Running reports false, so a
	// start that arrived alongside a stop would build a new session while the
	// old one was still closing — and since the delivery node is a package
	// global, the old teardown's node.Stop() would then stop the node the new
	// session had just brought up. That is the "delivery sometimes does not
	// start" that no amount of looking at the delivery code explains.
	lifecycle.Lock()
	defer lifecycle.Unlock()

	mu.Lock()
	defer mu.Unlock()
	if running != nil {
		return errors.New("already running")
	}

	cfg, st, err := load(configDir)
	if err != nil {
		return err
	}
	log := slog.New(newBridge(l, configDir))

	dupped, err := dupFd(tunFd)
	if err != nil {
		return fmt.Errorf("dup tun fd: %w", err)
	}

	// CreateUnmonitoredTUNFromFD, not CreateTUNFromFile.
	//
	// The latter also opens a netlink socket to watch for route and MTU
	// changes, which an ordinary Android app has no privilege for: it fails
	// with EPERM, reported as "tun from fd: permission denied" on a descriptor
	// that is perfectly usable. The unmonitored variant is what
	// wireguard-android uses, and the monitoring is not wanted here anyway —
	// the interface is ours and its MTU is fixed.
	//
	// It takes ownership of the descriptor, which is why we hand it the dup
	// rather than Android's copy.
	rawTun, _, err := tun.CreateUnmonitoredTUNFromFD(dupped)
	if err != nil {
		syscall.Close(dupped)
		return fmt.Errorf("tun from fd %d: %w", tunFd, err)
	}

	// Answer DNS in the tun read path.
	//
	// The wrapper has to exist before the WireGuard device, but the resolver
	// needs the mesh, which needs the device. So the wrapper holds a pointer
	// that is filled in once the mesh exists; queries arriving in that window
	// are dropped rather than answered wrongly, and the client retries.
	// Answered on the service address, not this device's: a packet to an
	// address the interface holds is delivered locally and never reaches the
	// tun, so nothing could answer it there.
	// Only the meshes that are switched on. A mesh left in the config but not
	// running costs nothing; one running that nobody wants costs an announce
	// loop, a WireGuard device and the battery to carry them.
	meshes := cfg.Active()
	if len(meshes) == 0 {
		return errors.New("no meshes are enabled")
	}
	primary := meshes[0]
	primaryKey, err := primary.Key()
	if err != nil {
		return err
	}

	// The resolver answers on one address — the first mesh's — because Android
	// takes a single DNS server. It resolves names across every mesh, so the
	// one address is enough (see resolveAll).
	dnsAddr := dnssrv.ServiceAddr(primaryKey.Prefix())
	var resolver atomic.Pointer[dnssrv.Server]
	intercept := dnssrv.NewIntercept(rawTun, dnsAddr, func(q []byte) ([]byte, error) {
		r := resolver.Load()
		if r == nil {
			return nil, errors.New("resolver not ready")
		}
		return r.Answer(q)
	})

	// One descriptor, several meshes. VpnService hands back exactly one tun,
	// and a WireGuard device cannot be shared between meshes — one static key
	// each, one preshared key per peer — so the descriptor is multiplexed by
	// destination prefix instead. Below the DNS intercept, so a query is still
	// an ordinary packet when the intercept sees it.
	mux := wg.NewMux(intercept)

	// The clipboard's userspace stack (ADR-083). What it sends goes into the
	// mux as though the tun had read it; what is for it is taken out of
	// WireGuard's write path below, before the kernel would get it.
	// Above the kernel's own ports, as this phone sets them: a maker may have
	// widened Linux's default, and a reply to another app's port inside the
	// band would be taken by the stack and never reach that app.
	portRange, _ := os.ReadFile("/proc/sys/net/ipv4/ip_local_port_range")
	low, safe := ustack.PortsAbove(string(portRange))
	if !safe {
		log.Warn("the kernel's ports reach the top; the clipboard's may collide with another app's", "range", strings.TrimSpace(string(portRange)))
	}
	us, err := ustack.New(wg.DefaultMTU, low, mux.Inject)
	if err != nil {
		mux.Close()
		return fmt.Errorf("clipboard stack: %w", err)
	}

	var instances []*meshInstance
	closeAll := func() {
		for _, in := range instances {
			in.dev.Close()
		}
		mux.Close()
		us.Close()
	}

	blocks := meshBlocks(meshes)
	for i, mc := range meshes {
		nk, err := mc.Key()
		if err != nil {
			closeAll()
			return fmt.Errorf("mesh %q: %w", mc.Label, err)
		}
		networkID := state.NetworkID(nk)
		// The mesh written as network_key keeps the identity this device
		// already had; anything else derives its own.
		ms, err := st.MeshState(networkID, mc.InheritsIdentity)
		if err != nil {
			closeAll()
			return fmt.Errorf("mesh %q: %w", mc.Label, err)
		}
		self := identity.OverlayAddr(nk, ms.Identity.DevicePub)
		aliases := v4.NewTableIn(blocks[networkID],
			v4.Entry{Overlay: self, DevicePub: ms.Identity.DevicePub}, nil)

		// This mesh's slice of the tun: its own /48 and its own block of the
		// synthetic IPv4 range. Exact, so a packet belongs to one mesh or none.
		port := mux.Port(nk.Prefix(), aliases.Block())
		translated := v4.NewDevice(port, aliases, wg.DefaultMTU-40-20)

		// A port each: two WireGuard devices cannot share one, since a
		// transport packet names its device only by an index that device
		// allocated.
		listen := cfg.ListenPort + uint16(i)
		// Only what is addressed to this device reaches the phone: WireGuard
		// checks a packet's source, not where it is going (F-26).
		if err := us.Add(self); err != nil {
			closeAll()
			return fmt.Errorf("mesh %q: %w", mc.Label, err)
		}
		toStack := func(p []byte) bool { return us.Wants(p, clip.Port) }
		dev, err := wg.NewDevice(wg.SelfOnly(wg.Divert(translated, toStack, us.Deliver), self), ms.Identity.WGPriv, listen,
			device.NewLogger(device.LogLevelError, "[wg "+mc.Label+"] "))
		if err != nil {
			closeAll()
			return fmt.Errorf("mesh %q: wireguard: %w", mc.Label, err)
		}

		// Before any traffic. An unprotected socket is the failure that looks
		// like nothing working at all.
		fds := dev.Bind.SocketFds()
		if len(fds) == 0 {
			dev.Close()
			closeAll()
			return errors.New("no sockets to protect: the bind exposed none, so the tunnel would carry its own control traffic")
		}
		for _, fd := range fds {
			if !p.Protect(fd) {
				dev.Close()
				closeAll()
				return fmt.Errorf("VpnService.protect(%d) refused", fd)
			}
		}

		instances = append(instances, &meshInstance{
			label: mc.Label, networkID: networkID, dev: dev, aliases: aliases,
			self: self, prefix: nk.Prefix(), port: listen,
		})
		log.Info("data plane up", "mesh", mc.Label, "port", listen,
			"overlay", self, "protected_sockets", len(fds))
	}

	// Reuse the node across reconnects; see the comment on the package
	// variable. Only the first connect creates one.
	if node == nil {
		if learned := learnedBootPeers(st); len(learned) > 0 {
			log.Info("bootstrapping from addresses peers published", "learned", len(learned))
		}
		n, err := waku.New(sessionNodeConfig(cfg, st))
		if err != nil {
			closeAll()
			return fmt.Errorf("rendezvous plane: %w", err)
		}
		node = n
	}
	if err := node.Start(); err != nil {
		closeAll()
		return fmt.Errorf("start rendezvous plane: %w", err)
	}
	log.Info("rendezvous plane up", "preset", cfg.Preset)

	for i, in := range instances {
		mc := meshes[i]
		// Each mesh sees its own key, relay setting, admin keys and services;
		// the rest of the config is the device's and shared.
		// in.port, not cfg.ListenPort: this mesh bound its own and the config
		// holds the device's. Announcing the device's sent peers to the first
		// mesh's socket, where the handshake is rejected in silence.
		meshCfg := cfg.ForMesh(mc, in.port)

		nk, _ := mc.Key()
		ms, err := st.MeshState(state.NetworkID(nk), mc.InheritsIdentity)
		if err != nil {
			_ = node.Stop()
			closeAll()
			return err
		}
		mst := st
		if ms.Identity != st.Identity {
			mst = st.View(ms)
		}

		m, err := mesh.New(log.With("mesh", mc.Label), meshCfg, mst, node, in.dev)
		if err != nil {
			_ = node.Stop()
			closeAll()
			return err
		}
		m.SetV4(in.aliases)
		// Always fed, even with one mesh: the dispatcher is also what lets an
		// enrolment listen in while the mesh is up (see eventTap).
		m.SetFed()
		in.mesh = m
	}

	// Names. On Android this is what makes `laptop.mesh` work at all: there is
	// no hosts file to write, and VpnService.Builder.addDnsServer is a
	// first-class API (ADR-013). Not fatal if the bind is refused — port 53 is
	// privileged, and losing names is smaller than losing the tunnel.
	// Refuse to answer DNS at all unless we can forward what is not ours.
	// Android sends us every query, so a resolver that only knows .mesh takes
	// the device's name resolution away — no browsing, no app updates.
	var forward func([]byte) ([]byte, error)
	if f, fw, ferr := newForwarder(dnsServers, p); ferr != nil {
		log.Warn("name resolution disabled: no usable upstream resolvers", "err", ferr)
	} else {
		forward = fw
		// Kept so SetDNSServers can replace the list when the phone changes
		// network. Without that the forwarder keeps querying the resolvers of
		// the network it just left.
		fwd.Store(f)
	}

	ctx, cancel := context.WithCancel(context.Background())
	s := &session{
		st:        st,
		name:      cfg.Name,
		suffix:    cfg.HostsSuffix,
		overlay:   instances[0].self.String(),
		prefix:    instances[0].prefix.String(),
		instances: instances,
		mux:       mux,
		cancel:    cancel, done: make(chan struct{}),
		dnsIntercept:  intercept,
		ustack:        us,
		stayConnected: cfg.StayConnected,
		started:       time.Now(),
		log:           log,
	}
	go watchIdle(ctx, s, log)

	// One reader on the node, feeding every mesh — and any enrolment in
	// progress. A channel delivers each event to exactly one reader, so
	// everything that wants them has to be fed from here.
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-node.Events():
				if !ok {
					return
				}
				// Guarded per mesh and per event, so a message that trips
				// something takes that message down and not the reader — and
				// not, as it did before, the whole app. See mobile/recover.go.
				for _, in := range instances {
					in := in
					guard(log, configDir, "deliver to mesh "+in.label, func() {
						in.mesh.Deliver(ev)
					})
				}
				guard(log, configDir, "tap feed", func() { tap.feed(ev) })
			}
		}
	}()

	var wgRun sync.WaitGroup
	for _, in := range instances {
		wgRun.Add(1)
		go func(in *meshInstance) {
			defer wgRun.Done()
			guard(log, configDir, "run mesh "+in.label, func() {
				if err := in.mesh.Run(ctx); err != nil && ctx.Err() == nil {
					log.Error("mesh stopped", "mesh", in.label, "err", err)
				}
			})
		}(in)
	}
	go func() {
		defer close(s.done)
		wgRun.Wait()
	}()

	if forward != nil {
		// No socket and no port: the intercept already holds the packets. The
		// lookups span every mesh, so one resolver address serves them all.
		srv := &dnssrv.Server{
			Suffix:   cfg.HostsSuffix,
			Also:     []string{dnssrv.LegacySuffix},
			Lookup:   resolveAll(instances, configDir),
			Alias:    aliasAll(instances),
			Upstream: forward,
		}
		resolver.Store(srv)
		s.dnsServer = srv
		log.Info("name resolution up", "address", dnsAddr, "suffix", cfg.HostsSuffix,
			"meshes", len(instances))
	}
	running = s
	serveClips(s, configDir, log)
	return nil
}

// Stop tears the mesh down. Safe to call when not running.
func Stop() error { return stopSession(true) }

// StopForRestart tears the meshes down but leaves the rendezvous node running.
//
// For rebuilding the tunnel after a config change — adding a mesh, switching
// one on — which is now a routine thing to do. Stopping and starting the node
// each time is the part that is not routine: the library keeps process-global
// state, and a restart of it has been seen to crash inside its own persistency
// setup. Leaving it up costs nothing that it was not already costing a second
// earlier, and removes the churn entirely.
func StopForRestart() error { return stopSession(false) }

func stopSession(stopNode bool) error {
	lifecycle.Lock()
	defer lifecycle.Unlock()

	mu.Lock()
	s := running
	running = nil
	mu.Unlock()
	if s == nil {
		return nil
	}

	s.cancel()
	select {
	case <-s.done:
	case <-time.After(5 * time.Second):
		// Do not block the UI thread on a shutdown that is stuck.
	}
	// The tunnel first, the node last.
	//
	// node.Stop is a library call that may take up to its thirty-second FFI
	// timeout to answer, and it used to run before the devices were closed —
	// so a disconnect could leave the tunnel carrying traffic for most of a
	// minute while the app waited, and the Disconnect button appeared to do
	// nothing.
	for _, in := range s.instances {
		in.dev.Close()
	}
	err := s.mux.Close()
	for _, ln := range s.clipListeners {
		ln.Close()
	}
	if s.ustack != nil {
		s.ustack.Close()
	}
	if stopNode {
		stopNodeLocked()
	}
	return err
}

// StopNode stops the rendezvous node when no session is using it.
//
// The second half of a disconnect: StopForRestart takes the tunnel down
// promptly, the app tells the user so, and then this does the part that can be
// slow. A session that started in between keeps its node — this is a no-op
// while one is running.
func StopNode() {
	lifecycle.Lock()
	defer lifecycle.Unlock()
	mu.Lock()
	busy := running != nil
	mu.Unlock()
	if !busy {
		stopNodeLocked()
	}
}

// stopNodeLocked stops the shared node. The caller holds lifecycle.
//
// Stop, never destroy: destroying leaves state behind that stops the next node
// being created at all.
func stopNodeLocked() {
	mu.Lock()
	n := node
	mu.Unlock()
	if n != nil {
		_ = n.Stop()
	}
}

// Running reports whether the mesh is up.
func Running() bool {
	mu.Lock()
	defer mu.Unlock()
	return running != nil
}

// StatusJSON returns a snapshot: self, peers, and rendezvous health. Returns
// "{}" when not running, so the caller never has to special-case nil.
func StatusJSON() string {
	mu.Lock()
	s := running
	mu.Unlock()
	if s == nil {
		return "{}"
	}
	snap := snapshotAll(s.instances, s.suffix)
	snap.Name, snap.Overlay, snap.Prefix = s.name, s.overlay, s.prefix
	// This device's own name on its first mesh, qualified like every other.
	if len(s.instances) > 0 {
		snap.DNSName = mesh.QualifiedDNSName(s.name, s.instances[0].label, s.suffix)
	}
	if s.dnsIntercept != nil {
		handled, failed := s.dnsIntercept.Stats()
		snap.DNS.Intercepted, snap.DNS.InterceptFailed = handled, failed
		snap.DNS.Missed = s.dnsIntercept.Missed()
	}
	if s.dnsServer != nil {
		c := s.dnsServer.Count()
		snap.DNS.Queries, snap.DNS.Answers = c.Queries, c.Answers
		snap.DNS.Refused, snap.DNS.Forwarded, snap.DNS.ForwardFailed = c.Refused, c.Forwarded, c.ForwardFail
		snap.DNS.NXDomain, snap.DNS.NoDataA, snap.DNS.NoDataOther = c.NXDomain, c.NoDataA, c.NoDataOther
	}
	b, err := json.Marshal(snap)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// InviteKey is gone with Join.
//
// It read a bare network key, or a legacy invite:// URI — which carried the key
// directly rather than sealing it to a device, and so was the same prototype
// path wearing a URI. InviteToken is what a scan should go through now.
//
// A stub for the same reason Join is one.
func InviteKey(scanned string) (string, error) {
	return "", errors.New("that is a network key, not an invite. A key no longer " +
		"admits a device: ask someone on the mesh to run `shrooms invite` and " +
		"scan the code it prints")
}

// meshIdle reports whether no mesh session is running.
//
// A function rather than an inline check because the invite path shadows
// `running` with a bool of its own, and reading the package variable through
// that shadow is exactly the kind of thing that compiles by accident.
func meshIdle() bool {
	mu.Lock()
	defer mu.Unlock()
	return running == nil
}

// startNode starts the shared node under the lock that guards it.
//
// Idempotent from the library's point of view — a node already running is
// started again harmlessly — but not safe to call from two threads at once,
// which is the only thing this exists to prevent.
func startNode(n *waku.Node) error {
	mu.Lock()
	defer mu.Unlock()
	return n.Start()
}

// sharedNode returns the one delivery node this process may have, creating it
// on first use.
//
// The library's persistency is process-global and its destroy does not release
// it, so "create a second one" is not a thing that can be made to work — it can
// only be avoided.
//
// One consequence is worth stating rather than discovering: the fleet settings
// are fixed for the life of the process by whichever path built the node. A
// device that redeems an invite before it has ever connected builds the node
// from the shipped defaults, and if the mesh it joins names a different preset
// or cluster, this process keeps the old one until it is restarted. Nothing can
// rebuild it in place. The defaults match the fleet every mesh currently uses,
// so this is latent rather than live — and the fix, if it ever bites, is for
// the app to restart its service after a join that changes those settings.
// sharedNodeConfig is what sharedNode builds a node from: this device's fleet
// settings, the addresses it learned from peers, then any the caller was
// handed (an invite's boot address). Separate so the composition can be
// checked without starting a delivery node.
func sharedNodeConfig(cfgPath string, hints ...string) waku.Config {
	var learned []string
	_, stateDir := paths(filepath.Dir(cfgPath))
	if st, err := state.LoadOrCreateState(stateDir); err == nil {
		learned = learnedBootPeers(st)
	}
	for _, h := range hints {
		if h != "" {
			learned = append(learned, h)
		}
	}
	return withFreePorts(nodeConfig(fleetFor(cfgPath), learned...))
}

func sharedNode(cfgPath string, hints ...string) (*waku.Node, error) {
	mu.Lock()
	defer mu.Unlock()
	if node != nil {
		// Built already, and the library takes entry nodes only at
		// construction, so a hint arriving now cannot be used. Saying so beats
		// pretending: it is the one way an invite's boot address is ignored.
		return node, nil
	}
	n, err := waku.New(sharedNodeConfig(cfgPath, hints...))
	if err != nil {
		return nil, fmt.Errorf("rendezvous plane: %w", err)
	}
	node = n
	return n, nil
}
