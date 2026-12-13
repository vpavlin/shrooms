package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/vpavlin/shrooms/internal/disco"
	"github.com/vpavlin/shrooms/internal/hosts"
	"github.com/vpavlin/shrooms/internal/mesh"
	"github.com/vpavlin/shrooms/internal/rln"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/vpavlin/shrooms/internal/cred"
	dnssrv "github.com/vpavlin/shrooms/internal/dns"
)

// fetchStatus reads the daemon's status over its unix socket.
func fetchStatus(sock string) (statusPayload, error) {
	// A new CLI against a daemon that predates the rename: the old socket is
	// still there and still serving, so use it rather than reporting nothing.
	//
	// Only when the current one is genuinely absent. "Permission denied" means
	// it is right there and this user may not use it, and falling back then
	// produced an error naming a stale path from a previous install — which
	// sends you looking at the wrong socket, the wrong daemon and the wrong
	// day's files.
	if sock == DefaultSocket {
		if _, err := os.Stat(sock); errors.Is(err, fs.ErrNotExist) {
			if _, err := os.Stat(LegacySocket); err == nil {
				sock = LegacySocket
			}
		}
	}
	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", sock)
			},
		},
		Timeout: 5 * time.Second,
	}

	resp, err := client.Get("http://unix/status")
	if err != nil {
		// The daemon needs CAP_NET_ADMIN, so it usually runs as root and the
		// socket is root:root 0660. "permission denied" then means the daemon
		// is fine and you are not root — a completely different problem from
		// the daemon being down, and worth saying so rather than making
		// everyone work it out from errno.
		if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EACCES) {
			// Both ways out, because sudo is the answer once and the setting
			// is the answer every time after.
			return statusPayload{}, fmt.Errorf(
				"cannot read %s: permission denied.\n"+
					"The daemon runs as root; try: sudo %s\n"+
					"To stop needing that, set socket_group in the config to a group you are in.",
				sock, strings.Join(os.Args, " "))
		}
		if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
			return statusPayload{}, fmt.Errorf(
				"no daemon listening on %s — is `shrooms daemon` running?", sock)
		}
		return statusPayload{}, fmt.Errorf("cannot reach the daemon on %s: %w", sock, err)
	}
	defer resp.Body.Close()

	var st statusPayload
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return statusPayload{}, fmt.Errorf("decode status: %w", err)
	}
	return st, nil
}

// shortDur renders an age compactly enough for a table column.
func shortDur(sec int64) string {
	switch {
	case sec < 60:
		return fmt.Sprintf("%ds", sec)
	case sec < 3600:
		return fmt.Sprintf("%dm", sec/60)
	default:
		return fmt.Sprintf("%dh", sec/3600)
	}
}

func human(n uint64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1fG", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1fM", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fK", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d", n)
}

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	sock := fs.String("socket", DefaultSocket, "control socket path")
	asJSON := fs.Bool("json", false, "emit JSON")
	// Not a second column, a different one.
	//
	// Every peer has a synthetic IPv4 alias (ADR-021) and some people work
	// entirely in it, because a great deal of software still cannot take an
	// IPv6 address in a server field. Showing both families at once costs
	// fifteen characters on every row for a reader who wants one of them; this
	// swaps the column instead, so the table stays the width it was and says
	// which family it is showing.
	asV4 := fs.Bool("ipv4", false, "show the synthetic IPv4 addresses instead of the overlay ones")
	if err := fs.Parse(args); err != nil {
		return err
	}

	st, err := fetchStatus(*sock)
	if err != nil {
		return err
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(st)
	}

	// A daemon that has not joined anything has no roster, no addresses and no
	// rendezvous plane to report. Saying so beats an empty table with a
	// stalled-discovery warning underneath it.
	if st.Waiting {
		fmt.Println("waiting for a mesh — this machine has not joined one yet")
		fmt.Println()
		fmt.Println("Get an invite from a machine that is already on one:")
		fmt.Println("  there $ shrooms invite")
		fmt.Println("  here  $ sudo shrooms join <TOKEN>")
		return nil
	}

	// First, before anything that looks healthy: this daemon is not running
	// the config in place, and whoever edited it needs to know (ADR-080).
	if st.ConfigRefused != "" {
		fmt.Printf("CONFIG REFUSED: running on the last config that started, %s\n", st.ConfigRunning)
		fmt.Printf("  %s was refused: %s\n", st.Config, st.ConfigRefused)
		fmt.Printf("  fix it (shrooms config validate checks it), then restart the daemon\n\n")
	}

	// Online is the announce and up is the tunnel, the same words the ANNOUNCE
	// and TUNNEL columns use. The header used to say "up" for the announce
	// count, so it could read "0 up" above a row saying "up 4m".
	online, up := 0, 0
	for _, p := range st.Peers {
		if p.Online {
			online++
		}
		if p.Live {
			up++
		}
	}

	// tabwriter, not padding: the prefix and name are variable width, so
	// hardcoded spaces line up for one mesh and not the next.
	head := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(head, "network\t%s\tpeers %d (%d online, %d up)\n", st.Prefix, len(st.Peers), online, up)
	selfAddr := st.Overlay
	if *asV4 && st.OverlayV4 != "" {
		selfAddr = st.OverlayV4
	}
	fmt.Fprintf(head, "self\t%s  %s\t\n", st.Name, selfAddr)
	// More than one mesh: show them before the roster, because "which network
	// is this peer on" is the first question a split raises.
	if len(st.Meshes) > 1 {
		for _, m := range st.Meshes {
			fmt.Fprintf(head, "mesh %s\t%s\t%s  %s  peers %d%s%s%s\n",
				m.Label, m.Overlay, m.Prefix, m.Iface, m.Peers,
				relayNote(m), expiryNote(m.Expires), enrolNote(m))
		}
	}
	printDiscoveredRelays(head, st, time.Now())
	if len(st.Meshes) == 1 {
		if u := st.Meshes[0].RelayUsing; u != "" {
			// Which relay, and whose. "Somebody else's" is worth saying: it is
			// carrying your traffic and cannot read it, and both halves of that
			// are things an operator should be reminded of rather than assume.
			kind := "one of this mesh's own"
			if st.Meshes[0].RelayUsingBlind {
				kind = "run by somebody else; it cannot read what it carries"
			}
			if st.Meshes[0].RelayUsingAdvised {
				kind += " (named by the mesh's admin)"
			}
			fmt.Fprintf(head, "relay\t%s\t%s\n", u, kind)
		} else if relayNote(st.Meshes[0]) != "" {
			fmt.Fprintf(head, "relay\tnone\tpeers on mobile data may reach only public addresses\n")
		}
		if st.Meshes[0].Unenrolled {
			fmt.Fprintf(head, "member\t!! no credential\tpeers will refuse this device — %s\n", enrolFix(""))
		}
		if note := expiryNote(st.Meshes[0].Expires); note != "" {
			fmt.Fprintf(head, "member\t%s\tuntil %s\n",
				strings.TrimSpace(note),
				time.Unix(st.Meshes[0].Expires, 0).Format("2006-01-02"))
		}
	}
	// Whichever family the table is showing, this line shows the other one, so
	// the pair is always visible without either being repeated.
	//
	// Said at all because the second address is the one people ask about: it
	// exists so that software which cannot take an IPv6 address — which is
	// still a great deal of software — can use mesh names anyway. And said as a
	// property of every peer rather than of this device, which was impossible
	// to guess from a line that only ever mentioned ourselves.
	switch {
	case *asV4:
		fmt.Fprintf(head, "overlay\t%s\tthe real address; the ipv4 ones are a local alias\n",
			st.Overlay)
	case st.OverlayV4 != "":
		fmt.Fprintf(head, "ipv4\t%s\tevery peer has one too — `--ipv4`, or `shrooms hosts`\n",
			st.OverlayV4)
	}
	// A stale /etc/hosts block beats a correct resolver, silently.
	//
	// systemd-resolved answers from that file synthetically, ahead of the
	// resolver registered for the domain, so an entry left by an older build —
	// or by a `shrooms hosts --write` run once and never repeated — keeps
	// answering long after it stopped being true. It presents as one peer being
	// unreachable for no visible reason, and nothing else in this output would
	// ever mention it.
	if bad := staleHosts(st); len(bad) > 0 {
		fmt.Fprintf(head, "hosts\t!! %d stale entr%s\t/etc/hosts is answering ahead of the resolver — %s\n",
			len(bad), plural(len(bad), "y", "ies"), "`sudo shrooms hosts --write` to correct it")
	}
	// Serving DNS and being asked are different things, and the second half
	// fails on its own. The daemon warns in its log and the payload has carried
	// the answer all along — "reported because it fails on its own and quietly"
	// is what the field says — while this output, the thing anybody actually
	// looks at, said nothing. So `ping6 laptop.mesh` returned "Name or service
	// not known" beside a status page reporting a perfectly healthy mesh.
	//
	// The container install fails registration EVERY time: the image has no
	// resolvectl. That makes this the common case rather than an oddity.
	if st.DNS.Serving && !st.DNS.Registered {
		fmt.Fprintf(head, "names\t!! not resolving here\t%s\n", dnsRegisterFix(st, inContainer()))
	}

	// What this node has done as a relay, on the node that is one.
	//
	// In `status` rather than `paths` because "is my relay working?" is a
	// question about what this node is doing, which is what status answers.
	// It was in paths at first, where nobody looking for it would think to go.
	if r := st.Relay; r != nil {
		fmt.Fprintf(head, "relaying\t%d device(s), %d forwarded\t", r.Peers, r.Forwarded)
		switch {
		case r.Refused > 0:
			// The number that answers "why is the relay not carrying my
			// traffic": stale, or a device whose announce this relay has not
			// seen, so it cannot confirm the tunnel key belongs to it.
			fmt.Fprintf(head, "%d refused, %d unreadable\n", r.Refused, r.Dropped)
		case r.Dropped > 0:
			fmt.Fprintf(head, "%d unreadable frame(s)\n", r.Dropped)
		default:
			fmt.Fprintln(head)
		}
	}
	head.Flush()

	// The rendezvous plane is reported whenever it is unhealthy, and quietly
	// otherwise. When the fleet is unreachable, tunnels keep working and the
	// roster simply stops changing — which looks exactly like "nobody else is
	// online", and sends you debugging the wrong plane. This is the line that
	// distinguishes them.
	//
	// Gated on there being a problem rather than on OK, because they are not
	// the same question. OK counts any traffic on the shard, deliberately, so
	// a plane carrying everything except this mesh's is OK and broken at once
	// — the state that emptied a roster for fourteen hours while this command
	// printed nothing but "no peers seen yet". Every condition that makes OK
	// false also names a problem, so nothing that used to print stops.
	printRLN(os.Stdout, st.RLN, time.Now())
	if st.Rendezvous.Problem != "" {
		fmt.Printf("\n!! rendezvous: %s", st.Rendezvous.Problem)
		if st.Rendezvous.Detail != "" {
			fmt.Printf(" (%s)", st.Rendezvous.Detail)
		}
		fmt.Println()
		fmt.Println("   Peer discovery is stalled; established tunnels are unaffected.")
	}
	// Separate from the line above, because the cause is not the network: the
	// library this daemon talks to the fleet through has stopped taking
	// requests, while still reporting itself connected. Nothing but a new
	// process fixes that, and the daemon makes one itself once the evidence is
	// sustained (libwatch.go) — this says so in the meantime, and says it while
	// the status line above may still read healthy.
	printDue(os.Stdout, st.Due, st.DNS.Suffix, time.Now())

	if st.Rendezvous.LibraryEvidence != "" {
		fmt.Printf("\n!! %s\n", st.Rendezvous.LibraryEvidence)
		if st.Rendezvous.LibraryDead {
			fmt.Println("   The daemon restarts itself for this; a restart by hand fixes it now.")
		} else {
			fmt.Println("   Watching: a restart follows only if it lasts and a repair fails the same way.")
		}
	}
	// Separate from the problems above, because it is a cause rather than a
	// symptom and can be true while everything else looks well. Printed only
	// when it has happened, which on a healthy node is never.
	if st.Rendezvous.Dropped > 0 {
		fmt.Printf("\n!! rendezvous: %d event(s) arrived faster than this daemon read them\n",
			st.Rendezvous.Dropped)
		fmt.Println("   Announces among them would have been missed.")
	}
	fmt.Println()

	if len(st.Peers) == 0 {
		if st.Rendezvous.OK {
			fmt.Println("no peers seen yet")
		} else {
			fmt.Println("no peers seen yet — expected while rendezvous is down, see above")
		}
		return nil
	}

	// The mesh column appears only when there is more than one, so a node with
	// a single mesh — which is most of them — sees exactly the table it always
	// did rather than a column of the same word.
	multi := len(st.Meshes) > 1

	// Named rather than left to the reader: a column of 198.18 addresses under
	// a heading that says OVERLAY IP would be a quiet lie about which address
	// the peer actually holds.
	addrCol := "OVERLAY IP"
	if *asV4 {
		addrCol = "IPV4"
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	if multi {
		fmt.Fprintln(w, "MESH\tNAME\t"+addrCol+"\tANNOUNCE\tTUNNEL\tENDPOINT\tRX/TX\tCONNECTED IN")
	} else {
		fmt.Fprintln(w, "NAME\t"+addrCol+"\tANNOUNCE\tTUNNEL\tENDPOINT\tRX/TX\tCONNECTED IN")
	}
	for _, p := range st.Peers {
		ann := "offline"
		if p.Online {
			ann = "online"
		}
		// With the age of the last announce, as TUNNEL shows the handshake's:
		// "online" alone cannot tell a second ago from nearly three minutes,
		// and "offline" cannot tell four minutes from a day.
		if t, err := time.Parse(time.RFC3339, p.LastSeen); err == nil && !t.IsZero() {
			ann += " " + shortDur(max(int64(time.Since(t).Seconds()), 0))
		}
		// "up" only while the session is actually usable. A handshake that has
		// gone stale means the peer is gone — reporting that as up is worse
		// than reporting nothing, because status is what you check precisely
		// when you suspect something is wrong.
		// The handshake age is always shown, never just "up".
		//
		// A peer that restarts leaves the other side holding a session that
		// stays valid for REJECT_AFTER_TIME, so "up" can be true of a peer that
		// has already gone. The age is what distinguishes a tunnel rekeying
		// every ~165s from one frozen since the peer vanished, and hiding it
		// meant status asserted a connection that was not there.
		tun := "no handshake"
		switch {
		case p.Live:
			tun = fmt.Sprintf("up %s", shortDur(p.HandshakeAgeS))
		case p.Handshaked:
			tun = fmt.Sprintf("stale %s", shortDur(p.HandshakeAgeS))
		}
		ep := p.Endpoint
		if ep == "" && len(p.Endpoints) > 0 {
			ep = p.Endpoints[0] + " (announced)"
		}
		if ep == "" {
			ep = "-"
		}
		// Marked on the name rather than given a column: it is rarely true and
		// a mostly-empty column costs width on every row.
		name := p.Name
		if p.Relay {
			name += " (relay)"
		}
		// How long this peer took to become usable, since the daemon started.
		// Blank rather than "0s" when it never has: an absent measurement and a
		// fast one must not look the same.
		took := "-"
		if p.TunnelAfterS > 0 {
			took = shortDur(int64(p.TunnelAfterS))
		}
		// A peer with no alias shows nothing rather than falling back to its
		// overlay address: an IPv6 address under a heading that says IPV4 is
		// worse than an empty cell, because it looks like something you could
		// paste somewhere.
		addr := p.Overlay
		if *asV4 {
			if addr = p.OverlayV4; addr == "" {
				addr = "-"
			}
		}
		if multi {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s/%s\t%s\n",
				p.Mesh, name, addr, ann, tun, ep, human(p.RxBytes), human(p.TxBytes), took)
		} else {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s/%s\t%s\n",
				name, addr, ann, tun, ep, human(p.RxBytes), human(p.TxBytes), took)
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}

	printServices(os.Stdout, st.Services, st.NameRouter)
	printPeerServices(os.Stdout, st.Peers)
	printLanHosts(os.Stdout, st.LanHosts)
	return nil
}

// printLanHosts lists the LAN hosts on this device's meshes (ADR-068), with
// their gateway: "printer via pi5".
func printLanHosts(out io.Writer, hosts []lanHostStatus) {
	if len(hosts) == 0 {
		return
	}
	fmt.Fprintln(out, "\nLAN hosts:")
	w := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	for _, h := range hosts {
		via := "via " + h.Gateway
		switch {
		case h.Self:
			via = "offered by this device: " + h.LAN
		case !h.Online:
			via += " (gateway offline)"
		}
		// The IPv4 address too: an application that asks for "an IP", as
		// Bambu Studio does, cannot use the name and may not take IPv6.
		addr := h.Overlay
		if h.OverlayV4 != "" {
			addr = h.OverlayV4 + "  " + h.Overlay
		}
		if h.LANAlias != "" {
			addr += "  (alias " + h.LANAlias + ")"
		}
		fmt.Fprintf(w, "  %s\t%s\t%s\ttcp %s\t%s\n", h.DNSName, addr, via, h.Ports, h.Mesh)
	}
	w.Flush()
}

// printPeerServices lists what other devices say they offer (ADR-023).
//
// Separate from the section above, and worded differently, because they are
// different kinds of statement. What this device publishes is checked — the
// forwarder knows whether the port answers. What a peer publishes is a claim
// repeated every few minutes, so these are names worth trying rather than
// services known to be up.
func printPeerServices(out io.Writer, peers []peerStatus) {
	any := false
	for _, p := range peers {
		if len(p.Services) > 0 || len(p.Bound) > 0 {
			any = true
			break
		}
	}
	if !any {
		return
	}
	fmt.Fprintf(out, "\nservices offered by peers\n")
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "MESH\tNAME\tTRY")
	for _, p := range peers {
		// A list outlives reachability on purpose — it is a claim about what a
		// device offers, and a device that is asleep still offers it — but
		// printing it the same way as a reachable one invites somebody to try
		// an address that cannot answer.
		note := ""
		if !p.Live {
			note = "  (unreachable now)"
		}
		// Ports bound to the peer's own mesh address first, because they need
		// no forwarder and no name router — they are simply there.
		for _, b := range p.Bound {
			name, port, ok := strings.Cut(b, ":")
			if !ok {
				continue
			}
			fmt.Fprintf(w, "%s\t%s\t%s:%s%s\n", p.Mesh, name, hostOf(p), port, note)
		}
		for _, svc := range p.Services {
			fmt.Fprintf(w, "%s\t%s\thttp://%s.%s%s\n", p.Mesh, svc, svc, hostOf(p), note)
		}
	}
	w.Flush()
}

// printServices lists what this device publishes, and only this device. The
// names printed are the ones to type on another machine, which is the only
// reason to print them.
//
// Peers' services are printed by printPeers, from what they announce (ADR-023).
// This used to claim "nothing is announced, so no node knows what any other one
// runs" while printPeers, in this same file, printed exactly that.
func printServices(out io.Writer, svcs []serviceStatus, router []routerStatus) {
	if len(svcs) == 0 {
		return
	}
	fmt.Fprintf(out, "\nservices published here\n")
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tREACHABLE AS\tFORWARDS TO\tCONNS")
	// The bare name only works while the router holds port 80, so what is
	// printed as "reachable as" has to depend on whether it does. Printing a
	// URL that does not work is worse than printing a longer one that does.
	bare := false
	for _, r := range router {
		if r.Port == 80 && (r.Listening || r.Direct) {
			bare = true
		}
	}
	for _, s := range svcs {
		addr := fmt.Sprintf("%s.%s:%d", s.Name, s.DNSName, s.Port)
		if bare {
			addr = fmt.Sprintf("http://%s.%s", s.Name, s.DNSName)
		}
		state := s.Target
		switch {
		case s.Err != "":
			// The service is declared and not working. Say why on the row
			// rather than in a log the user is not reading.
			state = "unavailable: " + s.Err
		case s.Direct:
			// Something else holds the port on the overlay address, which
			// means the application binds it itself and is already reachable.
			state = "held by another process (not verified)"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%d\n", s.Name, addr, state, s.Conns)
	}
	w.Flush()

	// Only when it is broken. Working infrastructure does not need a line, but
	// "why do I still need the port?" needs an answer in the place the question
	// is asked.
	for _, r := range router {
		if r.Err != "" {
			fmt.Fprintf(out, "  note: port %d is not held (%s), so names need their port\n", r.Port, r.Err)
		}
	}
}

// cmdPaths shows candidate-level detail: which endpoints answered a probe,
// their RTT, and which one is in use. This is what tells you whether a peer is
// direct or falling back, and why.
func cmdPaths(args []string) error {
	fs := flag.NewFlagSet("paths", flag.ExitOnError)
	sock := fs.String("socket", DefaultSocket, "control socket path")
	if err := fs.Parse(splitArgs(fs, args)); err != nil {
		return err
	}
	want := ""
	if fs.NArg() > 0 {
		want = fs.Arg(0)
	}

	st, err := fetchStatus(*sock)
	if err != nil {
		return err
	}

	// First, because it decides whether anybody can reach this node at all and
	// is visible nowhere else. Skipped entirely when the daemon predates the
	// field, rather than reported as "nothing" — that would be a false
	// diagnosis pointing at the opposite of the real problem.
	// Per mesh when the daemon reports it that way. A node with four meshes
	// listens on four ports, and printing one mesh's addresses above peers
	// from all of them invites reading the wrong port as this mesh's — which
	// is not a cosmetic error: it turns "nothing can dial me on this mesh"
	// into "we announce an address", the opposite diagnosis.
	perMesh := false
	for _, m := range st.Meshes {
		if len(m.Announced) > 0 {
			perMesh = true
			break
		}
	}
	if perMesh {
		fmt.Printf("we announce (where peers are told to reach us):\n")
		for _, m := range st.Meshes {
			fmt.Printf("  %s:\n", m.Label)
			if len(m.Announced) == 0 {
				fmt.Printf("    nothing — no peer can dial this node on this mesh\n")
				fmt.Printf("    it needs a peer that can reach it first: a relay, or one\n")
				fmt.Printf("    with a public address\n")
				continue
			}
			for _, a := range m.Announced {
				fmt.Printf("    %s\n", a)
			}
		}
		fmt.Println()
	} else if st.Announced != nil {
		// A daemon that predates the per-mesh field. Labelled, so it is not
		// read as applying to every mesh listed below.
		fmt.Printf("we announce (where peers are told to reach us):\n")
		if len(*st.Announced) == 0 {
			fmt.Printf("  nothing — no peer can dial this node\n")
			fmt.Printf("  it becomes reachable once some peer reaches it first and reports\n")
			fmt.Printf("  the address back, which needs a relay or a peer with a public one\n")
		}
		for _, a := range *st.Announced {
			fmt.Printf("  %s\n", a)
		}
		if len(st.Meshes) > 1 {
			fmt.Printf("  (this daemon reports one mesh's addresses, not all %d —\n", len(st.Meshes))
			fmt.Printf("   restart it into a newer build for the rest)\n")
		}
		fmt.Println()
	}

	// Each mesh's NAT, as its peers saw it: what decides whether a pair of
	// NATed peers can ever go direct.
	for _, ms := range st.Meshes {
		if ms.NAT == nil {
			continue
		}
		fmt.Printf("NAT on %s: %s\n", ms.Label, natWords(ms.NAT.Mapping))
		for _, o := range ms.NAT.Observed {
			fmt.Printf("  seen at %s by %d\n", o.Addr, o.By)
		}
		fmt.Println()
	}

	if len(st.Reflexive) > 0 {
		fmt.Printf("reflexive addresses (as peers observe us):\n")
		for _, r := range st.Reflexive {
			fmt.Printf("  %s\n", r)
		}
		fmt.Print(reflexiveNote(st.Reflexive))
		fmt.Println()
	}

	shown := 0
	for _, p := range st.Peers {
		if want != "" && p.Name != want {
			continue
		}
		shown++
		// The alias goes here rather than in the status table. It is the
		// address to type into something that cannot speak IPv6, which is a
		// thing you look up for one peer at a time — and a fifteen-character
		// column on every row of the main table costs width that peers who
		// will never need it still pay for.
		if p.OverlayV4 != "" {
			fmt.Printf("%s  %s  (ipv4 %s)\n", p.Name, p.Overlay, p.OverlayV4)
		} else {
			fmt.Printf("%s  %s\n", p.Name, p.Overlay)
		}
		if p.Heard != "" {
			fmt.Printf("  its probes arrive from %s (%ds ago)\n", p.Heard, p.HeardAgeS)
		} else if p.Relayed {
			fmt.Printf("  none of its probes has arrived here\n")
		}
		if len(p.Paths) == 0 {
			// "No candidate has answered a probe" is true of a relayed peer
			// and reads as a failure, which it is not: a relay is used exactly
			// when no direct path exists, so the absence of one is the normal
			// state rather than a fault. Seen in the field on a tunnel that was
			// up and carrying traffic in both directions.
			switch {
			case p.Relayed && p.Live:
				fmt.Printf("  no direct path — carrying traffic through the relay\n")
			case p.Relayed:
				fmt.Printf("  no direct path — trying the relay\n")
			default:
				fmt.Printf("  no candidate has answered a probe yet\n")
			}
			fmt.Print(announcedLine(p))
			fmt.Println()
			continue
		}
		now := time.Now()
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "  CANDIDATE\tRTT\tLAST PONG\t")
		for _, path := range p.Paths {
			mark := ""
			switch {
			case path.Selected:
				mark = "  <- in use"
			case !pongFresh(path.LastPong, now):
				mark = "  stale"
			}
			fmt.Fprintf(w, "  %s\t%dms\t%s\t%s\n", path.Addr, path.RTTMs, path.LastPong, mark)
		}
		w.Flush()
		// A peer with history looked connected when it was not. Pongs are
		// never forgotten, so a phone that moved off Wi-Fi hours ago still
		// shows its Wi-Fi paths, and the one fact that explained it — an
		// announce with no endpoints in it — was printed only for peers with
		// no history at all. Seen as four rows, all hours old, nothing
		// current, and nothing saying so.
		if newest, ok := newestPong(p.Paths); ok && !pongFresh(newest.Format(time.RFC3339), now) {
			fmt.Printf("  none of these is current — newest pong %s ago\n",
				now.Sub(newest).Round(time.Second))
			fmt.Print(announcedLine(p))
		}
		fmt.Println()
	}

	if shown == 0 {
		if want != "" {
			return fmt.Errorf("no peer named %q", want)
		}
		fmt.Println("no peers known yet")
	}
	return nil
}

// reflexiveNote warns of endpoint-dependent NAT when peers see us at several
// addresses, counted within an address family.
//
// Counted per family because a dual-stack node on a LAN is seen at one IPv4
// and one IPv6 address by the same peer, which is two addresses and not two
// NAT mappings. The note fired on every such node and told its operator to
// get a relay. Several addresses in one family is the real signal: each peer
// reaching us through a different port of the same NAT.
func reflexiveNote(addrs []string) string {
	// Address and port together: under endpoint-dependent NAT the port is
	// what differs between observers, so two ports on one address are two.
	seen4, seen6 := map[netip.AddrPort]bool{}, map[netip.AddrPort]bool{}
	for _, s := range addrs {
		ap, err := netip.ParseAddrPort(s)
		if err != nil {
			continue
		}
		ap = netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
		if ap.Addr().Is4() {
			seen4[ap] = true
		} else {
			seen6[ap] = true
		}
	}
	var out strings.Builder
	for _, f := range []struct {
		name string
		n    int
	}{{"IPv4", len(seen4)}, {"IPv6", len(seen6)}} {
		if f.n > 1 {
			fmt.Fprintf(&out, "  note: %d distinct %s addresses suggests endpoint-dependent NAT,\n", f.n, f.name)
			out.WriteString("        where hole punching fails and a relay is needed.\n")
		}
	}
	return out.String()
}

// announcedLine is what a peer told everybody about where to reach it, which
// is the question to ask of a peer nobody can reach.
//
// Empty is the case worth reading and the one that used to be silent: a phone
// whose OS will not let it list its own addresses announces nothing, and can
// then be dialled only by a peer that has already heard from it.
func announcedLine(p peerStatus) string {
	if len(p.Endpoints) == 0 {
		return "  announced: nothing — it can be dialled only by a peer that has heard from it first\n"
	}
	return fmt.Sprintf("  announced: %v\n", p.Endpoints)
}

// pongFresh is the daemon's own standard for a working path, applied to the
// timestamp the status payload carries: a pong older than disco.PathFresh is
// not a path in use, whatever the table looks like.
func pongFresh(lastPong string, now time.Time) bool {
	t, err := time.Parse(time.RFC3339, lastPong)
	if err != nil {
		return false
	}
	return now.Sub(t) < disco.PathFresh
}

// newestPong is the most recent answer among a peer's paths, if any parses.
func newestPong(paths []pathStatus) (time.Time, bool) {
	var newest time.Time
	for _, path := range paths {
		if t, err := time.Parse(time.RFC3339, path.LastPong); err == nil && t.After(newest) {
			newest = t
		}
	}
	return newest, !newest.IsZero()
}

// expiryNote says how long this device's membership has left, and only when
// that is worth saying.
//
// Silent while there is plenty of time, because a countdown nobody has to act
// on is noise, and noise is what makes the line invisible on the day it
// matters. A credential lapsing takes the device off the mesh on a known date
// — the one scheduled failure in the system — so the warning starts as soon as
// a renewal sweep would act (cred.RenewBefore) and gets shorter and louder.
func expiryNote(unix int64) string {
	if unix == 0 {
		return ""
	}
	left := time.Until(time.Unix(unix, 0))
	switch {
	case left <= 0:
		return "  !! membership expired — shrooms admin renew"
	case left < 24*time.Hour:
		return fmt.Sprintf("  !! membership ends in %s", left.Round(time.Hour))
	case left < cred.RenewBefore(cred.DefaultLife):
		return fmt.Sprintf("  membership ends in %d days", int(left.Hours()/24))
	}
	return ""
}

// enrolNote says when this device holds no credential for a mesh that admits by
// one.
//
// Loud, and not silenced by anything, because it is the only failure here that
// is invisible from the machine it is on. The node runs, its peers appear in
// its roster, and every one of them refuses its announces — so the symptom
// shows up on other people's machines as a device that never arrives. Without
// this line, the status page of a node nobody will admit reads as healthy.
func enrolNote(m meshStatus) string {
	if !m.Unenrolled {
		return ""
	}
	return "  !! no credential — " + enrolFix(m.Label)
}

// enrolFix is the command that ends it, aimed at the mesh in question.
func enrolFix(label string) string {
	if label == "" || label == "default" {
		return "shrooms admin issue"
	}
	return "shrooms admin issue --mesh " + label
}

// relayNote says when a mesh has nowhere to relay through.
//
// Zero relays is a configuration, not a fault, and it is invisible until
// somebody is on mobile data: a phone behind carrier NAT can open a path to a
// publicly-addressable peer and to nothing else, so the mesh appears to work
// from the sofa and to be broken from the street. Relaying is per mesh
// (ADR-015), so a second mesh joined by invite has none until it is told to —
// which is exactly the case that looked like a regression.
func relayNote(m meshStatus) string {
	// A configured blind relay counts, even though it can never appear in the
	// roster: it holds no network key and never announces, so a node counting
	// relays among its peers finds none while routing everything through one.
	if m.Relays > 0 || m.BlindRelays > 0 || m.Peers == 0 {
		return ""
	}
	return "  no relay"
}

// hostOf is the name to print for a peer. The daemon already worked out its DNS
// name; re-deriving it here is how a front-end drifts from what resolves.
func hostOf(p peerStatus) string {
	if p.DNSName != "" {
		return p.DNSName
	}
	return p.Name
}

// dnsRegisterFix says how to point this host's resolver at ours.
//
// The commands, filled in, rather than a description of them: the address is
// this device's overlay address and the interface is this mesh's, so nobody can
// type either from memory and both are already known here. It is the same hint
// the daemon logs, put where somebody will see it.
func dnsRegisterFix(st statusPayload, containerised bool) string {
	iface := "shrooms0"
	if len(st.Meshes) > 0 && st.Meshes[0].Iface != "" {
		iface = st.Meshes[0].Iface
	}
	addr := st.DNS.Address
	if addr == "" {
		addr = st.Overlay
	}
	// The same builder the daemon logs its hint with, and the same suffix list
	// Register itself would have used — including the legacy one, which the
	// resolver answers and which a command naming only the configured suffix
	// would leave dead.
	fix := "`" + dnssrv.RegisterCommand("sudo ", iface, addr,
		st.DNS.Suffix, dnssrv.LegacySuffix) + "`"
	// A container install, which is every install done by scripts/install.sh:
	// the image has no resolvectl, so registration cannot happen from inside
	// and these have to be typed on the host. Through the `shrooms` wrapper
	// they would run where the binary is missing, which is where the daemon
	// already tried.
	//
	// Asked of the process rather than matched against the daemon's error text.
	// Reading "resolvectl" out of that string made the message an API nobody
	// had agreed to — and said "on the host, not through the wrapper" to a host
	// install that simply has no systemd-resolved, where it means nothing.
	if containerised {
		return "on the host, not through the wrapper — " + fix
	}
	return fix
}

// staleHosts reports managed /etc/hosts entries that no longer match the mesh.
//
// Built from the same status the rest of this command prints, so it compares
// what the file claims against what this node currently believes rather than
// against a second source that could itself be wrong.
func staleHosts(st statusPayload) []hosts.Disagreement {
	entries := hostsEntriesFrom(st)
	// The suffix the daemon answers for. A block written under a different one
	// shows up as unknown names, which is still worth reporting: it is the same
	// file answering for names this mesh does not serve.
	return hosts.Stale(hosts.DefaultFile, entries, hostsSuffix(st))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// printDue lists the credentials that are about to run out, or have, with the
// command that renews them. Quiet when nothing is due.
//
// Every node knows every member's expiry, so any one node's status is enough
// to see the whole mesh's — which is the point: k11's lapsed on 2026-09-25
// because nobody had looked at k11.
func printDue(w io.Writer, due []mesh.Due, suffix string, now time.Time) {
	if len(due) == 0 {
		return
	}
	fmt.Fprintln(w, "\n!! credentials due for renewal")
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fixes := map[string]bool{}
	var order []string
	for _, d := range due {
		name := mesh.QualifiedDNSName(d.Name, d.Mesh, suffix)
		if name == "" {
			name = d.Name
		}
		if d.Self {
			name += " (this device)"
		}
		left := d.NotAfter.Sub(now)
		when := "ends in " + roundDays(left)
		if d.Expired {
			when = "EXPIRED " + roundDays(-left) + " ago"
		}
		fmt.Fprintf(tw, "   %s\t%s\t%s\n", name, when, d.NotAfter.Format("2006-01-02"))
		if !fixes[d.Fix] {
			fixes[d.Fix] = true
			order = append(order, d.Fix)
		}
	}
	tw.Flush()
	// One line per mesh rather than per device: renew sweeps the whole mesh.
	fmt.Fprintln(w, "   renew, on the machine with that mesh's admin key:")
	for _, f := range order {
		fmt.Fprintf(w, "     %s\n", f)
	}
}

// roundDays says a duration the way a person would plan around it.
func roundDays(d time.Duration) string {
	switch {
	case d < time.Hour:
		return "under an hour"
	case d < 48*time.Hour:
		return fmt.Sprintf("%d hours", int(d.Hours()))
	default:
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	}
}

// natWords says what a NAT verdict means for going direct.
func natWords(mapping string) string {
	switch mapping {
	case "independent":
		return "maps the same way for everyone — a direct path to another NATed peer can work"
	case "dependent":
		return "a new port for every destination — direct only to a peer whose NAT is forgiving, otherwise the relay"
	default:
		return "not known yet — fewer than two peers have reported where they see this node"
	}
}

// printRLN says how this node's RLN proofs are doing (ADR-086), when it has
// RLN on. A failure newer than the last proof is the line that matters: the
// node's messages are held for proofs that don't come, and peers on Edge stop
// seeing it, which from anywhere else looks like a network problem.
func printRLN(w io.Writer, r *rln.Stats, now time.Time) {
	if r == nil {
		return
	}
	line := "rln: " + r.State
	if r.State == "" {
		line = "rln: membership not read yet"
	}
	if r.LeafIndex != 0 || r.RateLimit != 0 {
		line += fmt.Sprintf(" (leaf %d, rate %d)", r.LeafIndex, r.RateLimit)
	}
	if r.Remaining != nil {
		line += fmt.Sprintf(", %d left this epoch", *r.Remaining)
	}
	if !r.LastProof.IsZero() {
		line += fmt.Sprintf(", last proof %s ago (%d since start)", now.Sub(r.LastProof).Round(time.Second), r.Proofs)
	}
	fmt.Fprintln(w, "\n"+line)
	if !r.LastFail.IsZero() && r.LastFail.After(r.LastProof) {
		fmt.Fprintf(w, "!! rln: %s (%s ago, %d failures since start)\n", r.LastError, now.Sub(r.LastFail).Round(time.Second), r.Failures)
		fmt.Fprintln(w, "   Messages wait for proofs; peers on Edge may stop seeing this node.")
	}
}

// printDiscoveredRelays says, per mesh that uses them, which public blind
// relays service discovery gave it (ADR-090): the one this device is reached
// through, whether it answers, and how the search is going.
func printDiscoveredRelays(w io.Writer, st statusPayload, now time.Time) {
	for _, m := range st.Meshes {
		if m.RelayNamed == "" && len(m.RelayNamedByPeers) == 0 && m.RelayDiscover != "only" {
			continue
		}
		mode := ""
		if m.RelayDiscover == "only" {
			mode = "  (relay_discover = only: no other relays on this mesh)"
		}
		switch {
		case m.RelayNamed == "":
			fmt.Fprintf(w, "discovered %s\tnone yet\t%s\n", m.Label, mode)
		case m.RelayNamedAnswers:
			fmt.Fprintf(w, "discovered %s\t%s\treached through it, run by somebody else%s\n", m.Label, m.RelayNamed, mode)
		default:
			fmt.Fprintf(w, "discovered %s\t%s\tnot answering yet%s\n", m.Label, m.RelayNamed, mode)
		}
		for _, p := range m.RelayNamedByPeers {
			fmt.Fprintf(w, "  named by\t%s\n", p)
		}
	}
	if l := st.RelayLookups; l != nil {
		last := "never"
		if !l.LastFound.IsZero() {
			last = now.Sub(l.LastFound).Round(time.Second).String() + " ago"
		}
		fmt.Fprintf(w, "relay lookups\t%d of %d found one\tlast found %s%s\n", l.Found, l.Tried, last, errNote(l.LastError))
	}
}

func errNote(e string) string {
	if e == "" {
		return ""
	}
	return "  !! " + e
}
