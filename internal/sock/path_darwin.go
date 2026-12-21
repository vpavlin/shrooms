//go:build darwin

// Package sock holds the daemon's control socket paths so the CLI, the agent,
// and the tests share one definition per platform.
package sock

// Path is the daemon's control socket.
//
// macOS has a read-only root volume with no /run. /var/run is where a root
// daemon keeps a socket. One definition: the CLI, the agent and Basecamp's
// module all have to name this file, and a second copy is how they drifted.
const Path = "/var/run/shrooms/shrooms.sock"

// Legacy is where a pre-rename daemon listened.
const Legacy = "/var/run/logos-vpn/logos-vpn.sock"
