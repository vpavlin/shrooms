package main

import "github.com/vpavlin/shrooms/internal/sock"

// DefaultSocket and LegacySocket are the paths in internal/sock, named here
// so the call sites in this package stay as they were.
const (
	DefaultSocket = sock.Path
	LegacySocket  = sock.Legacy
)
