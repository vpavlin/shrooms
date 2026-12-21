//go:build !darwin

// Package sock holds the daemon's control socket paths so the CLI, the agent,
// and the tests share one definition per platform.
package sock

// Path is the daemon's control socket. The CLI is a thin client over it.
const Path = "/run/shrooms/shrooms.sock"

// Legacy is where the daemon listened before the rename. The CLI falls back
// to it so a running pre-rename daemon stays reachable from a new binary.
const Legacy = "/run/logos-vpn/logos-vpn.sock"
