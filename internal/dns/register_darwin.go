//go:build darwin

package dns

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
)

// resolverDir is where macOS mDNSResponder reads per-domain resolver configs
// (ADR-013). Overridden in tests.
var resolverDir = "/etc/resolver"

func resolverMarker(iface string) string {
	return fmt.Sprintf("# managed by shrooms (%s)\n", iface)
}

// Register writes /etc/resolver/<suffix> files so macOS routes queries for the
// mesh suffixes to our overlay DNS server while leaving all other domains on
// the system's normal resolvers.
func Register(_ context.Context, iface string, addr netip.Addr, suffix string, also ...string) error {
	if err := os.MkdirAll(resolverDir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", resolverDir, err)
	}
	content := resolverMarker(iface) + "nameserver " + addr.String() + "\n"
	for _, domain := range normalizedSuffixes(suffix, also) {
		p := filepath.Join(resolverDir, domain)
		// A file without our marker belongs to whoever wrote it: a corporate
		// resolver for the same suffix, a hand-written one. Replacing it would
		// make Unregister delete it, because the replacement carries the marker.
		// A file we wrote for another utun still has the marker and is replaced.
		if b, err := os.ReadFile(p); err == nil {
			if !strings.HasPrefix(string(b), "# managed by shrooms (") {
				return fmt.Errorf("%s exists and was not written by shrooms", p)
			}
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("read %s: %w", p, err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			return fmt.Errorf("write %s: %w", p, err)
		}
	}
	return nil
}

// RegisterCommand is what Register does, as a single line somebody can run.
func RegisterCommand(prefix, iface, addr, suffix string, also ...string) string {
	domains := normalizedSuffixes(suffix, also)
	parts := []string{fmt.Sprintf("%smkdir -p %s", prefix, resolverDir)}
	for _, d := range domains {
		p := filepath.Join(resolverDir, d)
		// Same refusal as Register: tee would replace a file that is not ours,
		// and the next unregister would then delete it.
		parts = append(parts, fmt.Sprintf(
			"{ %stest ! -e %s || %sgrep -q '^# managed by shrooms (' %s || { echo '%s exists and was not written by shrooms' >&2; exit 1; }; }",
			prefix, p, prefix, p, p))
		parts = append(parts, fmt.Sprintf("printf '%%s\\n' '# managed by shrooms (%s)' 'nameserver %s' | %stee %s >/dev/null",
			iface, addr, prefix, p))
	}
	return strings.Join(parts, " && ")
}

// Unregister removes only the /etc/resolver files written by Register for iface.
func Unregister(iface string) {
	entries, err := os.ReadDir(resolverDir)
	if err != nil {
		return
	}
	marker := resolverMarker(iface)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		p := filepath.Join(resolverDir, e.Name())
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if strings.HasPrefix(string(b), marker) {
			_ = os.Remove(p)
		}
	}
}
