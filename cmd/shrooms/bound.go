package main

import (
	"flag"
	"fmt"
	"net/netip"
	"os"
	"text/tabwriter"

	"github.com/vpavlin/shrooms/internal/listeners"
	"github.com/vpavlin/shrooms/internal/mesh"
)

// cmdBound shows what would be announced if announce_bound were on.
//
// A disclosure setting deserves a way to see what it would disclose *before*
// switching it on. These ports are found rather than declared (ADR-026), so
// the honest question — "what exactly would my peers be told?" — cannot be
// answered by reading the config, which is the whole difference between this
// and `services`.
func cmdBound(args []string) error {
	fs := flag.NewFlagSet("bound", flag.ExitOnError)
	sock := fs.String("socket", DefaultSocket, "control socket of the local daemon")
	if err := fs.Parse(args); err != nil {
		return err
	}

	st, err := fetchStatus(*sock)
	if err != nil {
		return err
	}

	// This device's address on each mesh. Sockets on that address count, and
	// so does a common service on the wildcard: it answers on the mesh
	// address too. An unnamed port on :: does not.
	type addressed struct {
		label string
		addr  netip.Addr
	}
	var mine []addressed
	if len(st.Meshes) > 0 {
		for _, m := range st.Meshes {
			if a, err := netip.ParseAddr(m.Overlay); err == nil {
				mine = append(mine, addressed{m.Label, a})
			}
		}
	} else if a, err := netip.ParseAddr(st.Overlay); err == nil {
		mine = append(mine, addressed{"", a})
	}
	if len(mine) == 0 {
		return fmt.Errorf("no mesh address to look at")
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "MESH\tWOULD ANNOUNCE\tREACHED AS")
	found := 0
	for _, m := range mine {
		ls, err := listeners.On([]netip.Addr{m.addr})
		if err != nil {
			return err
		}
		for _, l := range ls {
			// The same exclusions the announcement makes, or this would
			// promise something it will not do.
			if l.Port == 80 || l.Port == 443 || l.Port == 53 {
				continue
			}
			// The name a peer would type: qualified by the mesh the port is
			// bound on, which is the only form that resolves. It once named
			// an address on the first mesh for a port bound on another, where
			// nothing was listening.
			name := boundName(st.Name, m.label)
			fmt.Fprintf(w, "%s\t%s\t%s:%d\n", m.label, l.Spec(), name, l.Port)
			found++
		}
	}
	w.Flush()

	if found == 0 {
		fmt.Println("\nNothing listening that this would announce.")
		fmt.Println("A service bound to the mesh address is announced, and so is a common")
		fmt.Println("program listening on every interface, such as Jellyfin on 8096.")
		return nil
	}
	fmt.Printf("\n%d would be announced with announce_bound = \"true\".\n", found)
	fmt.Println("They are already reachable by every member; this is about being told.")
	return nil
}

// boundName is the name a port bound on one mesh is reached as.
func boundName(device, label string) string {
	return mesh.QualifiedDNSName(device, label, "")
}
