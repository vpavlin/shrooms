package state

// The public fleet's current bootstrap addresses, carried here as well as in
// the presets compiled into liblogosdelivery (ADR-085).
//
// On 2026-11-27 the logos.test fleet's keys were rotated (logos-delivery
// #4874, #4875): the same hosts, new peer IDs, and a second port each. Our
// libraries still carried the old IDs, so every bootstrap dial reached the
// right machine and failed its identity check. Desktops hung on whatever one
// peer they still had, and the phone lost most of the mesh. logos.test has no
// DNS discovery tree to follow a rotation by itself; this list is what a
// rebuilt library would carry, and goes when ours is rebuilt against a
// logos-delivery that has it (from logos_delivery/waku/factory/networks_config.nim,
// master at 686d3b78, 2026-11-28). When the fleet rotates again, update it from
// there.
var presetEntryNodes = map[string][]string{
	"logos.test": {
		"/dns4/node-01.do-ams3.logos.test.status.im/tcp/30303/p2p/16Uiu2HAmN2cCRGr3UWnuvrguHWGPbey2KjCwiCRHE1ELYiPob9uH",
		"/dns4/node-01.do-ams3.logos.test.status.im/tcp/30304/p2p/16Uiu2HAmPRGrrnz7MuSedbQhyPcSq3WhcEU8UoEL4i3F2P1n2zah",
		"/dns4/node-02.do-ams3.logos.test.status.im/tcp/30303/p2p/16Uiu2HAmPafWwkUdmfNmm9agyNaKhHPkwLKRJx2WzP4YxCtZpsGT",
		"/dns4/node-02.do-ams3.logos.test.status.im/tcp/30304/p2p/16Uiu2HAkx5NJcdztNbY9PXzkebJczz5hPLMzKxwEPUFT6Qzzxsxt",
		"/dns4/node-01.gc-us-central1-a.logos.test.status.im/tcp/30303/p2p/16Uiu2HAmF2zynDrd5N4C3feScpojZy7B7guRcqtVhvynTrmUWqcG",
		"/dns4/node-01.gc-us-central1-a.logos.test.status.im/tcp/30304/p2p/16Uiu2HAmPWyVUVYcMQkfUfUvUf1p41k1juvennoTBdRbYnoRUuPS",
		"/dns4/node-02.gc-us-central1-a.logos.test.status.im/tcp/30303/p2p/16Uiu2HAmNaXL7SXLyAyqAPxpBDayVnD9R9S5AyMZUhoK6C2L5uEc",
		"/dns4/node-02.gc-us-central1-a.logos.test.status.im/tcp/30304/p2p/16Uiu2HAmNc1nzAbk5kDRXXUMYNDsJmrHampys3c85VxeCCGn7wLL",
		"/dns4/node-01.ac-cn-hongkong-c.logos.test.status.im/tcp/30303/p2p/16Uiu2HAmLMrXFsmuf8vB9hffn9DuKmjeY1uTsCjZwDrVyBtcBB45",
		"/dns4/node-01.ac-cn-hongkong-c.logos.test.status.im/tcp/30304/p2p/16Uiu2HAmUPTW6pFsYi77gtaVEcSgnt9YGbFnWveGVoek2F1dXRe1",
		"/dns4/node-02.ac-cn-hongkong-c.logos.test.status.im/tcp/30303/p2p/16Uiu2HAmUZVardTBhqmmTK6wHUAm3SB66mEv5SdfoKwf2X77wTk9",
		"/dns4/node-02.ac-cn-hongkong-c.logos.test.status.im/tcp/30304/p2p/16Uiu2HAm7fSsQ1Vhp9zyoGgJtiU4HfD8ciLtKiUV7C8W6asHucwq",
	},
}

// EntryNodesFor is what a node bootstraps from besides its preset's own
// compiled-in list: the configured entry_nodes first, an operator's word
// winning, then the preset's current addresses as carried here. The library
// adds these to the preset's list rather than replacing it.
func EntryNodesFor(c Config) []string {
	out := append([]string(nil), c.EntryNodes...)
	seen := make(map[string]bool, len(out))
	for _, e := range out {
		seen[e] = true
	}
	for _, e := range presetEntryNodes[c.Preset] {
		if !seen[e] {
			out = append(out, e)
			seen[e] = true
		}
	}
	return out
}
