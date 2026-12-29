package state

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Revocations are kept on disk, because a revocation that a restart forgets is
// not a revocation.
//
// The list used to live only in memory: a node learned a withdrawal, dropped
// the device, and then re-admitted it the next time the daemon started. That
// made the effective lifetime of a revocation "until this machine next reboots"
// while SECURITY.md described it as lasting until the credential expired.
//
// A separate file per mesh rather than a section of state.json, for two
// reasons. Each mesh instance owns its own file, so two meshes writing at once
// cannot lose each other's entries — the failure state.json needed a merge to
// survive. And the entries are self-authenticating: each one carries the
// admin-signed revocation, verified again on load, so a corrupt or hostile file
// costs nothing that an unverified one would not.

// revocationFile is the on-disk form: the signed wire bytes, base64, and
// nothing else. Everything else about a revocation — the device, the serial —
// is inside the signature and is re-derived on load rather than trusted here.
type revocationFile struct {
	Revocations []string `json:"revocations"`
}

// revocationPath is where one mesh's withdrawals live.
func (s *State) revocationPath(networkID string) string {
	return s.meshFile("revocations-", networkID)
}

// meshFile is a per-mesh file in the state directory.
func (s *State) meshFile(prefix, networkID string) string {
	// The id is lowercase base32 by construction, but this file name is built
	// from a value that arrives as a string, and a path separator in it would
	// write somewhere else entirely.
	safe := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '2' && r <= '7') {
			return r
		}
		return '-'
	}, networkID)
	if safe == "" {
		safe = "default"
	}
	return filepath.Join(s.dir, prefix+safe+".json")
}

// Revocations returns the stored withdrawals for one mesh, as signed wire
// bytes. The caller verifies them: this layer does not hold the authority and
// has no business deciding what is authentic.
//
// A missing or unreadable file is not an error. It means this node has learned
// nothing yet, which is the ordinary state of a mesh where nobody has been
// removed — and a node that cannot read its list is better off starting empty
// and being re-seeded by its peers than refusing to run.
func (s *State) Revocations(networkID string) [][]byte {
	raw, err := os.ReadFile(s.revocationPath(networkID))
	if err != nil {
		return nil
	}
	var f revocationFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil
	}
	out := make([][]byte, 0, len(f.Revocations))
	for _, e := range f.Revocations {
		b, err := base64.StdEncoding.DecodeString(e)
		if err != nil {
			continue // one bad entry must not cost the others
		}
		out = append(out, b)
	}
	return out
}

// SetRevocations replaces the stored withdrawals for one mesh.
//
// Written whole rather than appended: the list is small, it is derived from an
// in-memory set that already resolves duplicates and keeps the highest serial
// per device, and a rewrite cannot drift from that set the way an append can.
func (s *State) SetRevocations(networkID string, raws [][]byte) error {
	f := revocationFile{Revocations: make([]string, 0, len(raws))}
	for _, r := range raws {
		f.Revocations = append(f.Revocations, base64.StdEncoding.EncodeToString(r))
	}
	body, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal revocations: %w", err)
	}

	// A torn revocation list read at the next start would drop withdrawals
	// silently, which is the whole failure this file exists to prevent — and a
	// power cut zeroing it would bring every revoked device back.
	if err := writeFileAtomic(s.revocationPath(networkID), append(body, '\n'), 0o600); err != nil {
		return fmt.Errorf("write revocations: %w", err)
	}
	return nil
}

// ForgottenRevocation is a device that was revoked once, kept after the signed
// revocation itself was dropped (cred.Tombstone).
type ForgottenRevocation struct {
	DevicePub string `json:"device_pub"` // hex
	Serial    uint64 `json:"serial"`
	Forgotten int64  `json:"forgotten"` // unix seconds
}

type forgottenFile struct {
	Forgotten []ForgottenRevocation `json:"forgotten"`
}

func (s *State) forgottenPath(networkID string) string {
	return s.meshFile("revoked-once-", networkID)
}

// ForgottenRevocations returns one mesh's stored tombstones. A missing or
// unreadable file is none, as with Revocations.
func (s *State) ForgottenRevocations(networkID string) []ForgottenRevocation {
	raw, err := os.ReadFile(s.forgottenPath(networkID))
	if err != nil {
		return nil
	}
	var f forgottenFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil
	}
	return f.Forgotten
}

// SetForgottenRevocations replaces one mesh's stored tombstones.
//
// A file of its own, not a field beside the revocations: SetRevocations
// rewrites that file whole from the signed entries alone.
func (s *State) SetForgottenRevocations(networkID string, list []ForgottenRevocation) error {
	body, err := json.MarshalIndent(forgottenFile{Forgotten: list}, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal forgotten revocations: %w", err)
	}
	if err := writeFileAtomic(s.forgottenPath(networkID), append(body, '\n'), 0o600); err != nil {
		return fmt.Errorf("write forgotten revocations: %w", err)
	}
	return nil
}
