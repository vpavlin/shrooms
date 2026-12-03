package main

import (
	"encoding/json"
	"fmt"
	"os"
)

type bootstrapNode struct {
	PeerID string   `json:"peerId"`
	Addrs  []string `json:"addrs"`
}

// logosTest is the logos.test fleet's Kad bootstrap nodes, as rln_module's
// allocator-networks.json lists them (checked 2026-12-03).
var logosTest = []bootstrapNode{
	{"16Uiu2HAmPRGrrnz7MuSedbQhyPcSq3WhcEU8UoEL4i3F2P1n2zah", []string{"/dns4/node-01.do-ams3.logos.test.status.im/tcp/30304"}},
	{"16Uiu2HAkx5NJcdztNbY9PXzkebJczz5hPLMzKxwEPUFT6Qzzxsxt", []string{"/dns4/node-02.do-ams3.logos.test.status.im/tcp/30304"}},
	{"16Uiu2HAmPWyVUVYcMQkfUfUvUf1p41k1juvennoTBdRbYnoRUuPS", []string{"/dns4/node-01.gc-us-central1-a.logos.test.status.im/tcp/30304"}},
	{"16Uiu2HAmNc1nzAbk5kDRXXUMYNDsJmrHampys3c85VxeCCGn7wLL", []string{"/dns4/node-02.gc-us-central1-a.logos.test.status.im/tcp/30304"}},
	{"16Uiu2HAmUPTW6pFsYi77gtaVEcSgnt9YGbFnWveGVoek2F1dXRe1", []string{"/dns4/node-01.ac-cn-hongkong-c.logos.test.status.im/tcp/30304"}},
	{"16Uiu2HAm7fSsQ1Vhp9zyoGgJtiU4HfD8ciLtKiUV7C8W6asHucwq", []string{"/dns4/node-02.ac-cn-hongkong-c.logos.test.status.im/tcp/30304"}},
}

// libp2pConfig is LIBP2P_MODULE_CONFIG for the advertiser's node.
//
// Each setting here cost a failed run to learn (ADR-090):
//   - autonat on, because a node advertises only in Kad server mode, and auto
//     mode needs reachability verdicts to get there even with an explicit IP;
//   - the outgoing connection limit raised, because with the default a lookup
//     fails with "Total outgoing connections limit reached" while dialling the
//     registrars the DHT hands back;
//   - gossipsub off: discovery needs none of it.
func libp2pConfig(c config) ([]byte, error) {
	nodes := logosTest
	if c.bootstrap != "" {
		b, err := os.ReadFile(c.bootstrap)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &nodes); err != nil {
			return nil, fmt.Errorf("%s: want a JSON list of {peerId, addrs}: %v", c.bootstrap, err)
		}
	}
	cfg := map[string]any{
		"addrs":                 []string{fmt.Sprintf("/ip4/0.0.0.0/tcp/%d", c.libp2pPort)},
		"transport":             "tcp",
		"mountKad":              true,
		"mountServiceDiscovery": true,
		"mountGossipsub":        false,
		"bootstrapNodes":        nodes,
		"maxConnections":        200,
		"maxOutConnections":     150,
		"maxInConnections":      50,
		"autonat":               true,
		"natExplicitIp":         c.publicIP.String(),
	}
	return json.Marshal(cfg)
}
