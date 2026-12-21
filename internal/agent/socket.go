package agent

import "github.com/vpavlin/shrooms/internal/sock"

// DefaultDaemonSocket is the shrooms daemon's control socket. The path lives
// in internal/sock, shared with the daemon, so the two cannot name different
// files.
const DefaultDaemonSocket = sock.Path
