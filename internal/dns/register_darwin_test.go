//go:build darwin

package dns

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDarwinRegisterAndUnregister(t *testing.T) {
	dir := t.TempDir()
	orig := resolverDir
	resolverDir = dir
	t.Cleanup(func() { resolverDir = orig })

	// Pre-existing user resolver file must not be touched by Unregister.
	keep := filepath.Join(dir, "corp.local")
	if err := os.WriteFile(keep, []byte("nameserver 10.0.0.1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	addr := netip.MustParseAddr("fd00::1")
	if err := Register(context.Background(), "utun4", addr, DefaultSuffix, LegacySuffix); err != nil {
		t.Fatalf("Register: %v", err)
	}

	for _, dom := range []string{DefaultSuffix, LegacySuffix} {
		b, err := os.ReadFile(filepath.Join(dir, dom))
		if err != nil {
			t.Fatalf("missing resolver file for %s: %v", dom, err)
		}
		if !strings.Contains(string(b), "nameserver fd00::1") {
			t.Errorf("%s: got %q", dom, string(b))
		}
	}

	Unregister("utun4")
	for _, dom := range []string{DefaultSuffix, LegacySuffix} {
		if _, err := os.Stat(filepath.Join(dir, dom)); !os.IsNotExist(err) {
			t.Errorf("%s should have been removed", dom)
		}
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("user resolver file %s was removed: %v", keep, err)
	}
}

func TestDarwinRegisterLeavesAForeignFile(t *testing.T) {
	dir := t.TempDir()
	orig := resolverDir
	resolverDir = dir
	t.Cleanup(func() { resolverDir = orig })

	foreign := filepath.Join(dir, DefaultSuffix)
	body := []byte("nameserver 10.1.2.3\n")
	if err := os.WriteFile(foreign, body, 0o644); err != nil {
		t.Fatal(err)
	}
	err := Register(context.Background(), "utun4", netip.MustParseAddr("fd00::1"), DefaultSuffix)
	if err == nil {
		t.Fatal("Register replaced a resolver file it did not write")
	}
	got, rerr := os.ReadFile(foreign)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if string(got) != string(body) {
		t.Errorf("foreign file changed to %q", got)
	}
	Unregister("utun4")
	if _, statErr := os.Stat(foreign); statErr != nil {
		t.Errorf("Unregister removed the foreign file: %v", statErr)
	}
}
