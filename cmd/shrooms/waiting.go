package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/vpavlin/shrooms/internal/cred"
	"github.com/vpavlin/shrooms/internal/identity"
	"github.com/vpavlin/shrooms/internal/invite"
	"github.com/vpavlin/shrooms/internal/rendezvous"
	"github.com/vpavlin/shrooms/internal/state"
)

// A daemon with no mesh yet.
//
// Installing the package enables the unit, and until now a machine that had not
// joined anything ran a daemon that exited at "network_key is not set" and was
// restarted forever by systemd. Joining then meant `shrooms join` followed by
// `systemctl restart`, which is a step people forget and a state — configured
// but not running — that nothing reports.
//
// So a daemon without a key waits instead. It holds the control socket, nothing
// else: no TUN, no rendezvous node, and in particular no Core subscription
// spending 20 MB/h on a mesh that does not exist. A node is started only for
// the length of an enrolment.
//
// This is also the first half of ADR-015. "One daemon, many meshes" needs a
// daemon that can gain a mesh while running; the empty case is the same
// primitive with nothing in it yet.

// runWaiting serves the control socket until somebody says which mesh this is.
func runWaiting(ctx context.Context, log *slog.Logger, cfgPath, stateDir, sock string) error {
	// The identity exists from the start, so the keys a credential will name
	// are settled before the mesh is, and do not change when it arrives.
	st, err := state.LoadOrCreateState(stateDir)
	if err != nil {
		return err
	}

	// The rendezvous node starts now rather than when someone joins.
	//
	// It used to start inside the join, which put its three seconds of dialling
	// at exactly the moment a human is watching — and worse, the first request
	// was often published before the node had peers, so the exchange waited out
	// a five-second retry before it could possibly work. Connecting while
	// nobody is waiting makes redeeming an invite immediate.
	//
	// The cost is honest: an idle node on a machine that has not joined
	// anything still carries the fleet's traffic, ~20 MB/h in the default Core
	// mode. A machine that will sit prepared for a long time should say
	// mode = "Edge" in its config, which is a sixth of that.
	// Failing to start it is not fatal. The daemon's job while waiting is to
	// hold the socket, and a node that would not come up now may come up later;
	// joinHere starts one itself if there is none. Returning an error here
	// instead would turn a rendezvous problem into a service that systemd
	// restarts forever.
	fleet := waitingFleet(cfgPath)
	var tr invite.Transport
	node, err := startNode(nodeConfig(fleet))
	if err != nil {
		log.Warn("rendezvous node did not start; will try again when joining", "err", err)
		node = nil
	} else {
		defer node.Close()
		// Immediately, not when a join arrives: the node's event channel is
		// bounded and its callback drops when full, so an unread node fills
		// with the fleet's traffic within seconds and then discards the
		// response an invite is waiting for.
		tr = rendezvous.InviteTransport(node)
	}

	log.Info("waiting to be told which mesh this is",
		"socket", sock, "device", hex.EncodeToString(st.Identity.DevicePub[:8]),
		"preset", fleet.Preset, "cluster", fleet.ClusterID, "mode", fleet.Mode)

	joined := make(chan struct{})
	mux := http.NewServeMux()

	mux.HandleFunc("/status", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(statusPayload{Name: "", Waiting: true, Config: absPath(cfgPath)})
	})

	// Joining with an invite is open to the socket group, as it is on a
	// running daemon: an invite is the admin's decision, made on another
	// device, and redeeming it is what Basecamp's join form does (ADR-050).
	// Joining with a bare network key is not an invite and stays root's.
	mux.HandleFunc("/join", requireIdentified(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Token   string `json:"token"`
			Key     string `json:"key"`
			Name    string `json:"name"`
			Port    uint16 `json:"port"`
			Relay   *bool  `json:"relay"`
			Mesh    string `json:"mesh"`
			Label   string `json:"label"`
			WaitS   int    `json:"wait_s"`
			Advert  string `json:"advertise"`
			Verbose bool   `json:"-"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if in.Mesh == "" {
			in.Mesh = in.Label
		}
		if firstJoinNeedsRoot(in.Token, in.Key) && !callerIsRoot(r) {
			http.Error(w, "joining with a network key needs root; with an invite, the socket "+
				"group may join", http.StatusForbidden)
			return
		}
		// No defaults for Name and Port here: empty and zero tell joinHere
		// nothing was asked for, so the prepared config's answer stands.

		wait := time.Duration(in.WaitS) * time.Second
		if wait <= 0 || wait > 15*time.Minute {
			wait = 2 * time.Minute
		}
		jctx, cancel := context.WithTimeout(r.Context(), wait)
		defer cancel()

		res, err := joinHere(jctx, log, tr, cfgPath, st, stateDir, in.Token, in.Key,
			in.Name, in.Mesh, in.Port, in.Advert, in.Relay)
		if err != nil {
			log.Warn("join failed", "err", err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(res)

		// Restart into the mesh we just joined. Re-exec rather than building
		// the data plane here: startup wires the TUN, WireGuard, services and
		// the resolver in one order, and a second way of doing that is a second
		// thing to keep correct. Same pid, and systemd sees no exit.
		go func() {
			time.Sleep(250 * time.Millisecond) // let the response reach the caller
			close(joined)
		}()
	}))

	// `init` and `set-key` write a config directly rather than going through
	// the socket, and a waiting daemon would otherwise sit there while the
	// machine has a mesh — the same "configured but not running" state waiting
	// mode exists to remove.
	mux.HandleFunc("/reload", requireRoot(func(w http.ResponseWriter, _ *http.Request) {
		unset, err := configHasNoKey(cfgPath)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if unset {
			http.Error(w, "there is still no mesh in the config", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		go func() {
			time.Sleep(250 * time.Millisecond)
			close(joined)
		}()
	}))

	// The real config, so socket_group is honoured while waiting.
	//
	// This passed state.Config{}, so the group was always empty here and the
	// socket stayed root-only until the daemon joined a mesh — which makes the
	// very first `shrooms status` anybody runs fail with permission denied.
	// Cosmetic in that nothing is broken underneath, and the first impression
	// of a tool that has not been given a mesh yet is exactly where it matters.
	//
	// Unvalidated, deliberately: this path exists BECAUSE the config has no
	// network key yet, so state.LoadConfig — which daemon.go uses and which
	// requires one — would refuse to read it. Everything listenControl wants
	// from a config is present long before the key is.
	waitCfg, err := state.LoadConfigUnvalidated(cfgPath)
	if err != nil {
		// Not fatal. A config that cannot be read at all is what this daemon is
		// waiting to be given; running root-only is worse than not running.
		log.Debug("could not read the config for socket_group while waiting", "err", err)
		waitCfg = state.Config{}
	}

	srv, err := listenControl(ctx, log, sock, mux, waitCfg)
	if err != nil {
		return err
	}
	defer srv.Close()

	select {
	case <-ctx.Done():
		return nil
	case <-joined:
		srv.Close()
		os.Remove(sock)
		// Closed explicitly: syscall.Exec replaces the process image, so no
		// deferred call runs, and a socket the library still holds would be
		// inherited by the daemon that comes up next and refuse to rebind.
		if node != nil {
			node.Close()
		}
		return reexec(log)
	}
}

// firstJoinNeedsRoot says whether a waiting daemon's join is root's alone:
// anything but an invite and nothing else. A token is an admin's decision made
// elsewhere; a bare network key is membership with nobody's say-so.
func firstJoinNeedsRoot(token, key string) bool {
	return key != "" || token == ""
}

// joinResult is what the daemon reports after joining.
type joinResult struct {
	Mesh       string `json:"mesh"`
	Name       string `json:"name"`
	Overlay    string `json:"overlay"`
	Prefix     string `json:"prefix"`
	Credential bool   `json:"credential"`
	Serial     uint64 `json:"serial,omitempty"`
	Expires    string `json:"expires,omitempty"`
}

// joinHere writes the config for the mesh this device has been invited to, or
// told the key of.
func joinHere(ctx context.Context, log *slog.Logger, tr invite.Transport, cfgPath string, st *state.State, stateDir,
	token, key, name, label string, port uint16, advertise string, relay *bool) (*joinResult, error) {

	// Refused before anything is exchanged, where it costs nothing.
	if label != "" {
		if err := checkNewMeshLabel(label); err != nil {
			return nil, err
		}
	}
	// What `prepare` wrote, and whatever was added to it since, is what the
	// joined config grows from. It used to grow from a blank default, so a
	// join kept the mesh and dropped the rest: entry_nodes, delivery_port,
	// name_servers, and the name, port and relay prepare had been given
	// (an Orange Pi pointed at a LAN hub lost the hub this way, 2026-12-03).
	//
	// One load through joinBase covers both the "already has a mesh" guard
	// and the base config — including the legacy-path fallback in
	// state.ConfigPath, which a raw os.Stat(cfgPath) used to miss.
	base, err := joinBase(cfgPath)
	if err != nil {
		return nil, err
	}
	// Meshes(), not NetworkKey: a first mesh is written in the named form
	// now, so a device already on one has no top-level key at all, and this
	// would have let a second join overwrite it.
	if len(base.Meshes()) > 0 {
		return nil, errors.New("this daemon already has a mesh")
	}

	// Empty and zero mean nothing was asked for at join, so prepare's answer
	// stands. Relay is a pointer for the same reason: nil keeps prepare's
	// setting, while an explicit false (--relay=false) turns it off.
	oldPort := base.ListenPort
	if name == "" {
		name = base.Name
	}
	if port == 0 {
		port = base.ListenPort
	}
	relayOn := base.Relay
	if relay != nil {
		relayOn = *relay
	}
	adv := base.Advertise
	if advertise != "" {
		adv = []string{advertise}
	} else if port != oldPort && len(base.Advertise) > 0 {
		// Carrying the new listen port into a prepared advertise that used the
		// old one prevents peers from dialling the stale port. Entries using a
		// different port (e.g. NAT port-forwarding) are left alone.
		adv = retargetAdvertise(base.Advertise, oldPort, port)
	}

	// Validate the would-be config before spending the invite: a file that
	// parses with an invalid value (empty name, bad mode, bad name_servers,
	// etc.) would otherwise fail after invite.Redeem has used up the one-time
	// token.
	probe := base
	probe.Name = name
	probe.ListenPort = port
	probe.Advertise = adv
	var dummyKey identity.NetworkKey
	dummyKey[0] = 1
	probeLabel := label
	if probeLabel == "" {
		probeLabel = "mesh"
	}
	probe = probe.WithFirstMesh(probeLabel, state.Mesh{
		NetworkKey: dummyKey.String(), Relay: relayOn,
	})
	if err := probe.Validate(); err != nil {
		return nil, err
	}
	suggested := ""

	var (
		nk        identity.NetworkKey
		adminKeys []string
		credRaw   []byte
	)

	switch {
	case token != "":
		secret, err := invite.ParseToken(token)
		if err != nil {
			return nil, err
		}

		// A node of our own only if the waiting daemon has none, which happens
		// when starting it failed earlier.
		if tr == nil {
			own, err := startNode(nodeConfig(waitingFleet(cfgPath)))
			if err != nil {
				return nil, err
			}
			defer own.Close()
			tr = rendezvous.InviteTransport(own)
		}

		log.Info("redeeming an invite")
		// This device's first mesh, so it keeps its base identity whatever it
		// is called: re-deriving would change the address of a device that
		// already has one. It used to derive whenever a label was given, since
		// only the unlabelled top-level shape could hold the base keys; every
		// first mesh is named now, and InheritsIdentity says which one holds
		// them.
		req := &invite.Request{
			DevicePub: st.Identity.DevicePub,
			WGPub:     st.Identity.WGPub[:],
			SealPub:   st.Identity.SealPub[:],
			Name:      name,
		}
		resp, err := invite.Redeem(ctx, tr, secret, req)
		if err != nil {
			return nil, fmt.Errorf("no answer — is `shrooms invite` still running there? (%w)", err)
		}
		if nk, err = identity.NetworkKeyFromBytes(resp.NetworkKey); err != nil {
			return nil, err
		}
		for _, k := range resp.AdminKeys {
			adminKeys = append(adminKeys, b32.EncodeToString(k))
		}
		credRaw = resp.Credential
		suggested = resp.Label

	case key != "":
		if nk, err = identity.ParseNetworkKey(key); err != nil {
			return nil, err
		}

	default:
		return nil, errors.New("give either an invite token or a network key")
	}

	// What this device calls the mesh: the name it was given, else the one the
	// inviting device uses, else one derived from the mesh id. Chosen after the
	// exchange, because that is when the suggestion arrives, and never failing
	// then, because the invite has already been spent.
	meshName, from := state.ChooseMeshLabel(label, suggested, state.NetworkID(nk), nil)
	log.Info("naming the mesh", "mesh", meshName, "from", from)

	cfg := base
	cfg.Name = name
	cfg.ListenPort = port
	cfg.Advertise = adv
	// Named, with the base identity: every first mesh is written this way
	// now (docs/one-kind-of-mesh.md). The admin keys go on the mesh entry.
	cfg = cfg.WithFirstMesh(meshName, state.Mesh{
		NetworkKey: nk.String(), Relay: relayOn, AdminKeys: adminKeys,
	})
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		return nil, err
	}
	if err := state.WriteConfig(cfgPath, cfg); err != nil {
		return nil, err
	}
	res := &joinResult{
		Mesh:    meshName,
		Name:    name,
		Overlay: identity.OverlayAddr(nk, st.Identity.DevicePub).String(),
		Prefix:  nk.Prefix().String(),
	}

	if len(credRaw) > 0 {
		c, err := cred.UnmarshalCredential(credRaw)
		if err != nil {
			return nil, fmt.Errorf("the invite carried a malformed credential: %w", err)
		}
		// Checked before it is stored: a credential that does not verify would
		// fail silently later, as a mesh where nobody talks to us.
		written, err := state.LoadConfig(cfgPath)
		if err != nil {
			return nil, err
		}
		auth, err := written.MeshSet[meshName].Authority()
		if err != nil {
			return nil, err
		}
		if auth != nil {
			if err := cred.VerifyBy(auth, c, time.Now()); err != nil {
				return nil, fmt.Errorf("the credential in the invite does not verify: %w", err)
			}
		}
		// Stored against the base identity, which is what the credential
		// names: this is the device's first mesh, redeemed with its own keys.
		// The wrong flag derives a fresh identity beside a credential naming
		// another, and every peer then refuses this device — correctly, and
		// silently.
		legacy := true

		// And that it names THIS device.
		//
		// Verifying the signature only proves the mesh's admin signed it for
		// somebody. A credential for another device is caught later, by every
		// peer refusing our announces — which presents as a mesh that ignores
		// us, with nothing local to look at. Better to refuse it here, where
		// the answer is one line rather than an afternoon.
		if ms, err := st.MeshState(state.NetworkID(nk), legacy); err == nil && ms.Identity != nil {
			if !bytes.Equal(c.DevicePub, ms.Identity.DevicePub) {
				return nil, fmt.Errorf("that credential is for another device: it names %s, this device is %s",
					hex.EncodeToString(c.DevicePub)[:16],
					hex.EncodeToString(ms.Identity.DevicePub)[:16])
			}
			if !bytes.Equal(c.WGPub, ms.Identity.WGPub[:]) {
				return nil, errors.New("that credential names a different tunnel key than this device holds")
			}
		}

		if err := st.SetMeshCredentialFor(state.NetworkID(nk), legacy, credRaw); err != nil {
			return nil, err
		}
		res.Credential = true
		res.Serial = c.Serial
		res.Expires = time.Unix(c.NotAfter, 0).Format(time.RFC3339)
	}

	log.Info("joined", "mesh", res.Prefix, "overlay", res.Overlay, "credential", res.Credential)
	return res, nil
}

// reexec replaces this process with a fresh one, now that there is a config to
// read. Same pid, so systemd sees a running service throughout.
func reexec(log *slog.Logger) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	log.Info("restarting into the mesh")
	return syscall.Exec(exe, os.Args, os.Environ())
}

// loadConfigUnvalidated is a var so tests can exercise the legacy-path
// fallback without touching /etc/logos-vpn.
var loadConfigUnvalidated = state.LoadConfigUnvalidated

// joinBase is the config a first join builds on: what is on disk, or
// the defaults when nothing is. A file that is there but does not parse is an
// error rather than a reason to start blank, which is the loss this replaced.
// parseConfig starts from DefaultConfig(), so an explicit empty name or zero
// listen_port is left intact for Validate() to reject before the exchange.
func joinBase(cfgPath string) (state.Config, error) {
	cfg, err := loadConfigUnvalidated(cfgPath)
	if errors.Is(err, fs.ErrNotExist) {
		return state.DefaultConfig(), nil
	}
	if err != nil {
		return state.Config{}, fmt.Errorf("the config here does not load, so joining would lose it: %w", err)
	}
	return cfg, nil
}

// retargetAdvertise updates advertised endpoints whose port matched oldPort to
// use newPort. Endpoints with a different port (or without one) are kept as-is.
func retargetAdvertise(advertise []string, oldPort, newPort uint16) []string {
	oldStr := strconv.Itoa(int(oldPort))
	newStr := strconv.Itoa(int(newPort))
	out := make([]string, len(advertise))
	for i, ep := range advertise {
		host, p, err := net.SplitHostPort(ep)
		if err == nil && p == oldStr {
			out[i] = net.JoinHostPort(host, newStr)
		} else {
			out[i] = ep
		}
	}
	return out
}

// waitingFleet is which rendezvous network to sit on while waiting.
//
// This machine's own config, not the shipped defaults: a node whose config
// names a different preset or cluster would otherwise publish its join request
// onto a fleet the inviter is not on, and both ends would behave perfectly and
// never meet. The invite is still not allowed to say — a device that could be
// told which fleet to use could be told to use somebody else's.
func waitingFleet(cfgPath string) state.Config {
	fleet := state.DefaultConfig()
	onDisk, err := state.LoadConfigUnvalidated(cfgPath)
	if err != nil {
		return fleet
	}
	if onDisk.Preset != "" {
		fleet.Preset = onDisk.Preset
	}
	if onDisk.Mode != "" {
		fleet.Mode = onDisk.Mode
	}
	fleet.ClusterID = onDisk.ClusterID
	fleet.EntryNodes = onDisk.EntryNodes
	fleet.NameServers = onDisk.NameServers
	return fleet
}

// configHasNoKey reports whether this machine has yet to join anything.
//
// A missing config counts: the package installs the unit before anyone has run
// `join`, and "no file" and "no key in the file" are the same situation to
// anyone looking at the machine.
func configHasNoKey(path string) (bool, error) {
	cfg, err := state.LoadConfigUnvalidated(path)
	if err != nil {
		// errors.Is rather than os.IsNotExist: the loader wraps it, and
		// os.IsNotExist does not unwrap — which is how a missing config came
		// back as a fatal error instead of "nothing to do yet".
		if errors.Is(err, fs.ErrNotExist) {
			return true, nil
		}
		return false, err
	}
	// Meshes(), not NetworkKey alone: a config that names its meshes the
	// multi-mesh way has no network_key at all, and would otherwise wait
	// forever for a mesh it already has.
	if cfg.NetworkKey == state.KeyPlaceholder {
		return true, nil
	}
	return len(cfg.Meshes()) == 0, nil
}
