package state

// The public fleet's current bootstrap addresses, carried here as well as in
// the presets compiled into liblogosdelivery (ADR-085).
//
// On 2026-11-27 the logos.test fleet's keys were rotated (logos-delivery
// #4874, #4875): the same hosts, new peer IDs. Our
// libraries still carried the old IDs, so every bootstrap dial reached the
// right machine and failed its identity check. Desktops hung on whatever one
// peer they still had, and the phone lost most of the mesh. logos.test has no
// DNS discovery tree to follow a rotation by itself; this list is what a
// rebuilt library would carry, and goes when ours is rebuilt against a
// logos-delivery that has it (from logos_delivery/waku/factory/networks_config.nim,
// master at 686d3b78, 2026-11-28). Its entryNodes only: the same hosts' port
// 30304 is kadBootstrapNodes, Kademlia discovery, another protocol. When the
// fleet rotates again, update it from there.
var presetEntryNodes = map[string][]string{
	"logos.test": {
		"/dns4/node-01.do-ams3.logos.test.status.im/tcp/30303/p2p/16Uiu2HAmN2cCRGr3UWnuvrguHWGPbey2KjCwiCRHE1ELYiPob9uH",
		"/dns4/node-02.do-ams3.logos.test.status.im/tcp/30303/p2p/16Uiu2HAmPafWwkUdmfNmm9agyNaKhHPkwLKRJx2WzP4YxCtZpsGT",
		"/dns4/node-01.gc-us-central1-a.logos.test.status.im/tcp/30303/p2p/16Uiu2HAmF2zynDrd5N4C3feScpojZy7B7guRcqtVhvynTrmUWqcG",
		"/dns4/node-02.gc-us-central1-a.logos.test.status.im/tcp/30303/p2p/16Uiu2HAmNaXL7SXLyAyqAPxpBDayVnD9R9S5AyMZUhoK6C2L5uEc",
		"/dns4/node-01.ac-cn-hongkong-c.logos.test.status.im/tcp/30303/p2p/16Uiu2HAmLMrXFsmuf8vB9hffn9DuKmjeY1uTsCjZwDrVyBtcBB45",
		"/dns4/node-02.ac-cn-hongkong-c.logos.test.status.im/tcp/30303/p2p/16Uiu2HAmUZVardTBhqmmTK6wHUAm3SB66mEv5SdfoKwf2X77wTk9",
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
