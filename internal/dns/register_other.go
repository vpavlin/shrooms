//go:build !linux && !darwin

package dns

import (
	"context"
	"fmt"
	"net/netip"
	"runtime"
)

// Register has nothing to register with on this OS. Linux uses resolvectl and
// macOS writes /etc/resolver. Anywhere else the daemon still serves DNS; the
// host is not pointed at it.
func Register(context.Context, string, netip.Addr, string, ...string) error {
	return fmt.Errorf("registering a resolver is not supported on %s", runtime.GOOS)
}

// RegisterCommand is the line status prints when Register could not.
func RegisterCommand(string, string, string, string, ...string) string {
	return "echo resolver registration is not supported on " + runtime.GOOS
}

// Unregister has nothing to undo.
func Unregister(string) {}
