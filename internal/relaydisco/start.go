package relaydisco

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// BootstrapNode is one Kad bootstrap node of the network.
type BootstrapNode struct {
	PeerID string   `json:"peerId"`
	Addrs  []string `json:"addrs"`
}

// LogosTest is the logos.test fleet's Kad bootstrap nodes, as rln_module's
// allocator-networks.json lists them (checked 2026-12-03).
var LogosTest = []BootstrapNode{
	{"16Uiu2HAmPRGrrnz7MuSedbQhyPcSq3WhcEU8UoEL4i3F2P1n2zah", []string{"/dns4/node-01.do-ams3.logos.test.status.im/tcp/30304"}},
	{"16Uiu2HAkx5NJcdztNbY9PXzkebJczz5hPLMzKxwEPUFT6Qzzxsxt", []string{"/dns4/node-02.do-ams3.logos.test.status.im/tcp/30304"}},
	{"16Uiu2HAmPWyVUVYcMQkfUfUvUf1p41k1juvennoTBdRbYnoRUuPS", []string{"/dns4/node-01.gc-us-central1-a.logos.test.status.im/tcp/30304"}},
	{"16Uiu2HAmNc1nzAbk5kDRXXUMYNDsJmrHampys3c85VxeCCGn7wLL", []string{"/dns4/node-02.gc-us-central1-a.logos.test.status.im/tcp/30304"}},
	{"16Uiu2HAmUPTW6pFsYi77gtaVEcSgnt9YGbFnWveGVoek2F1dXRe1", []string{"/dns4/node-01.ac-cn-hongkong-c.logos.test.status.im/tcp/30304"}},
	{"16Uiu2HAm7fSsQ1Vhp9zyoGgJtiU4HfD8ciLtKiUV7C8W6asHucwq", []string{"/dns4/node-02.ac-cn-hongkong-c.logos.test.status.im/tcp/30304"}},
}

// Options start a Logos Core session of our own with libp2p_module and
// discovery running in it.
type Options struct {
	Logosctl string // the logosctl binary
	Dir      string // the session directory; nothing in it needs to survive
	Module   string // libp2p_module .lgx to install

	// Port is the libp2p node's TCP port; 0 picks one, which is right for a
	// node that only looks up.
	Port int
	// PublicIP is set on a node that advertises: it is put in the node's
	// records, and turns on autonat, without which a node never reaches Kad
	// server mode and so never advertises.
	PublicIP  netip.Addr
	Bootstrap []BootstrapNode // nil for LogosTest

	// Log receives the daemon's output; nil discards it.
	Log io.Writer
}

// Config is LIBP2P_MODULE_CONFIG for the node.
//
// Each setting cost a failed run to learn (ADR-090):
//   - the outgoing connection limit raised, because with the default a lookup
//     fails with "Total outgoing connections limit reached" while dialling the
//     registrars the DHT hands back;
//   - autonat on for an advertiser (see PublicIP);
//   - gossipsub off: discovery needs none of it.
func (o Options) Config() ([]byte, error) {
	nodes := o.Bootstrap
	if nodes == nil {
		nodes = LogosTest
	}
	cfg := map[string]any{
		"addrs":                 []string{fmt.Sprintf("/ip4/0.0.0.0/tcp/%d", o.Port)},
		"transport":             "tcp",
		"mountKad":              true,
		"mountServiceDiscovery": true,
		"mountGossipsub":        false,
		"bootstrapNodes":        nodes,
		"maxConnections":        200,
		"maxOutConnections":     150,
		"maxInConnections":      50,
	}
	if o.PublicIP.IsValid() {
		cfg["autonat"] = true
		cfg["natExplicitIp"] = o.PublicIP.String()
	}
	return json.Marshal(cfg)
}

// Start starts the session's daemon, installs and starts libp2p_module and
// discovery, and returns the session and a channel that receives when the
// daemon exits. Cancelling ctx stops the daemon.
//
// The module's configuration goes in the environment because libp2p_module
// reads it only as it loads: once the module has made its default node,
// createNode refuses.
func Start(ctx context.Context, o Options) (*Session, <-chan error, error) {
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return nil, nil, err
	}
	cfg, err := o.Config()
	if err != nil {
		return nil, nil, err
	}
	cfgPath := filepath.Join(o.Dir, "libp2p.json")
	if err := os.WriteFile(cfgPath, cfg, 0o600); err != nil {
		return nil, nil, err
	}
	env := append(os.Environ(), "LOGOSCTL_CONFIG_DIR="+o.Dir)
	cmd := exec.CommandContext(ctx, o.Logosctl, "-D")
	cmd.Env = append(env, "LIBP2P_MODULE_CONFIG="+cfgPath)
	if o.Log != nil {
		cmd.Stdout, cmd.Stderr = o.Log, o.Log
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, fmt.Errorf("starting logosctl: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	deadline := time.Now().Add(time.Minute)
	for {
		status := exec.CommandContext(ctx, o.Logosctl, "status")
		status.Env = env
		if status.Run() == nil {
			break
		}
		select {
		case err := <-done:
			return nil, nil, fmt.Errorf("logosctl daemon exited while starting: %v", err)
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(time.Second):
		}
		if time.Now().After(deadline) {
			return nil, nil, errors.New("logosctl daemon did not answer within a minute")
		}
	}

	for _, args := range [][]string{
		{"package", "install", "-y", "--file", o.Module},
		{"module", "load", "libp2p_module"},
	} {
		c := exec.CommandContext(ctx, o.Logosctl, append([]string{"-j"}, args...)...)
		c.Env = env
		if out, err := c.CombinedOutput(); err != nil {
			return nil, nil, fmt.Errorf("logosctl %v: %v: %s", args, err, firstLine(string(out)))
		}
	}
	s := &Session{Bin: o.Logosctl, Dir: o.Dir}
	for _, m := range []string{"start", "discoStart"} {
		if _, err := s.Call(ctx, m); err != nil {
			return nil, nil, err
		}
	}
	return s, done, nil
}

// RegisterInterest tells the node this service is wanted, which a lookup for
// it benefits from.
func (s *Session) RegisterInterest(ctx context.Context) error {
	_, err := s.Call(ctx, "discoRegisterInterest", Str(ServiceID))
	return err
}
