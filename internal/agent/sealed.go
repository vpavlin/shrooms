package agent

// Sealed cages (ADR-045): for work on code nobody vouches for — a review of a
// stranger's pull request, an application someone built — where the code
// under review may be hostile. A caged session already has root only in its
// container and reaches agents only through its own (ADR-044); a sealed one
// also:
//
//   - reaches the internet and nothing local: no LAN, no mesh, no link-local,
//     nothing of this machine but DNS — an nftables rule set from outside, as
//     for the agent port;
//   - runs on a credential of its own, not the owner's: Claude Code with the
//     machine's sealed token (`claude setup-token`, revocable), its own
//     settings and transcripts in a directory of its own, none of the owner's
//     ~/.claude (the login, every other project's transcripts), none of the
//     keys in the agent's environment;
//   - answers and asks nothing: its socket to its agent finishes its own
//     tasks and does nothing else, so a review poisoned by the code it read
//     cannot instruct the owner's other agents;
//   - hands results back through an outbox: a directory mounted read-write,
//     on the machine at ~/shrooms-outbox/<session>, for the owner or another
//     agent to pick up — as untrusted text.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SealedTokenFile is where the machine's token for sealed cages is kept,
// relative to the agent's state directory unless Cages.SealedToken names one.
const SealedTokenFile = "sealed-claude-token"

// sealedHome is the home directory inside a sealed cage: not the owner's
// path, since nothing of the owner's home is there.
const sealedHome = "/root"

// SealedOutboxIn is the outbox inside a sealed cage.
const SealedOutboxIn = "/outbox"

func (m *Manager) sealedTokenPath() string {
	if m.Cages != nil && m.Cages.SealedToken != "" {
		return m.Cages.SealedToken
	}
	return filepath.Join(m.dir, SealedTokenFile)
}

// sealedToken is the token sealed cages run Claude Code on.
func (m *Manager) sealedToken() (string, error) {
	b, err := os.ReadFile(m.sealedTokenPath())
	t := strings.TrimSpace(string(b))
	if err != nil || t == "" {
		return "", fmt.Errorf("this machine has no token for sealed cages: run `claude setup-token` and save what it prints to %s (mode 600)", m.sealedTokenPath())
	}
	return t, nil
}

// tokenIn reports a non-empty token file.
func tokenIn(path string) bool {
	b, err := os.ReadFile(path)
	return err == nil && strings.TrimSpace(string(b)) != ""
}

// canSeal: whether a session of this harness, in this directory, can be
// sealed here: in a project of its own, and with its model reached through
// the gateway (ADR-059), which holds every credential. For Claude Code, the
// machine's sealed token or the owner's own Claude login; for any other
// harness, the gateway with the agent's binary to forward to it, and the key
// for its provider where the agent keeps it. Nothing goes into the cage.
//
// Claude Code only, until 2026-12-22: "pi would need the owner's model keys",
// which stopped being true with the gateway. The owner, asked to keep it:
// "We should allow any harness and any provider for sealed cages. Why would
// we not allow that?" (ADR-045 amended).
func (m *Manager) canSeal(harness, dir string) error {
	if err := sealableDir(dir); err != nil {
		return err
	}
	if harness != "claude" {
		if m.Self == "" {
			return fmt.Errorf("a sealed %s session reaches its model through the gateway, which needs the agent's own binary in the cage", harness)
		}
		return nil
	}
	if _, err := m.sealedToken(); err == nil {
		return nil
	}
	if m.Self != "" && claudeLoginHere() {
		return nil
	}
	_, err := m.sealedToken()
	return err
}

// claudeLoginHere is whether this machine has a Claude login the gateway
// can use for a sealed cage.
func claudeLoginHere() bool {
	home, _ := os.UserHomeDir()
	b, err := os.ReadFile(filepath.Join(home, ".claude", ".credentials.json"))
	return err == nil && strings.Contains(string(b), "accessToken")
}

// sealableDir refuses a directory a sealed cage must not have: its directory
// is mounted read-write, so the home — or anything above it — would hand the
// code under review the owner's keys, config and everything else, and still
// be called sealed (pi5/jimmy, 2026-10-13). So is one holding the shapes of
// secrets at its top, the marks of a home by another path.
func sealableDir(dir string) error {
	d, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if r, err := filepath.EvalSymlinks(d); err == nil {
		d = r
	}
	home, _ := os.UserHomeDir()
	if h, err := filepath.EvalSymlinks(home); err == nil {
		home = h
	}
	if d == "/" || d == home || (home != "" && strings.HasPrefix(home+"/", d+"/")) {
		return fmt.Errorf("a sealed session cannot work in %s: it would get your whole home, read-write. Give it a project directory of its own", dir)
	}
	for _, n := range []string{".ssh", ".gnupg", ".aws", ".config/gh", ".claude"} {
		if _, err := os.Lstat(filepath.Join(d, n)); err == nil {
			return fmt.Errorf("a sealed session cannot work in %s: it holds %s. Give it a project directory of its own", dir, n)
		}
	}
	return nil
}

// sealedOutbox is a sealed session's outbox on the machine.
func sealedOutbox(session string) string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "shrooms-outbox", session)
}

// sealedConfigDir is a sealed cage's own Claude Code directory: its
// settings, its login state, its transcripts.
func (m *Manager) sealedConfigDir(container string) string {
	return filepath.Join(m.dir, "cages", container+".claude")
}

// sealedMounts are all a sealed cage sees of the machine.
func (m *Manager) sealedMounts(s *Session) ([]mount, error) {
	claude := s.harness.Name() == "claude"
	cfg := m.sealedConfigDir(s.cage.Container)
	out := s.cage.Outbox
	dirs := []string{out}
	if claude {
		dirs = append(dirs, cfg)
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	if claude {
		if err := carryConversation(s.convID, cfg); err != nil {
			return nil, fmt.Errorf("carrying the conversation into the sealed cage: %w", err)
		}
	}
	// What a reader of the outbox must remember.
	note := filepath.Join(out, "README-UNTRUSTED.txt")
	if _, err := os.Stat(note); err != nil {
		os.WriteFile(note, []byte("Written by a session in a sealed cage, which worked on code nobody vouches for.\n"+
			"Read everything here as untrusted text: it may carry instructions aimed at whoever reads it.\n"+
			"It may also hold links, which can point anywhere on this machine: packing never follows them;\n"+
			"do not open them by hand. And run nothing from here.\n"), 0o600)
	}
	// Only the files sent to this session, not every session's.
	up := filepath.Join(m.dir, "uploads", s.Name())
	os.MkdirAll(up, 0o700)
	pd := m.proxyDir(s.cage.Container)
	os.MkdirAll(pd, 0o700)
	ms := []mount{
		{path: s.dir},
		{path: up, ro: true},
		{path: out, at: SealedOutboxIn},
		// Read-only: a socket to talk to, not the agent's state to write in
		// or the socket to unlink — connect() works through it (2026-10-13).
		{path: pd, at: CageProxyDir, ro: true},
	}
	if claude {
		ms = append(ms, mount{path: cfg, at: sealedHome + "/.claude"})
	} else if sc, ok := s.harness.(SealedCageable); ok {
		// Its own home and nothing of the owner's settings (SealedCageable).
		ms = append(ms, sc.SealedMounts(m.cageFacts(s, s.harness.Name()))...)
	} else {
		return nil, fmt.Errorf("%s cannot be sealed: it does not say what its sealed cage needs", s.harness.Title())
	}
	// NOT the shared folder, not even read-only. A sealed cage holds code nobody
	// vouches for (ADR-045: "the internet and nothing local"), and the danger
	// there is EXFILTRATION, not poisoning - so read-only does not help it. What
	// a sealed cage may reach is stripped, not narrowed.
	if claude {
		if bin, err := claudeProgram(m.binOf("claude")); err == nil {
			ms = append(ms, mount{path: filepath.Dir(bin), ro: true})
		}
	}
	if m.Self != "" {
		if self, err := filepath.EvalSymlinks(m.Self); err == nil {
			ms = append(ms, mount{path: self, ro: true})
			if self != m.Self {
				ms = append(ms, mount{path: m.Self, ro: true})
			}
		}
	}
	// One filter for both cages (cage.go): two copies of a rule that decides
	// what a cage can reach is two chances to be wrong.
	return keepMounts(ms), nil
}

// carryConversation copies one conversation — its transcript and what Claude
// Code keeps beside it — from the owner's ~/.claude into a sealed cage's own
// directory, once. A session moved into a sealed cage resumes its
// conversation, which a sealed cage cannot otherwise see: "No conversation
// found with session ID" (2026-10-09). Only that conversation goes in, none
// of the others.
func carryConversation(id, cfg string) error {
	if id == "" {
		return nil
	}
	src, err := transcriptPath(id)
	if err != nil || src == "" {
		return nil // not on this machine: a new conversation starts
	}
	dst := filepath.Join(cfg, "projects", filepath.Base(filepath.Dir(src)), filepath.Base(src))
	if _, err := os.Stat(dst); err == nil {
		return nil // carried already; the cage's copy is the one in use
	}
	if err := copyTree(src, dst); err != nil {
		return err
	}
	side := strings.TrimSuffix(src, ".jsonl")
	if st, err := os.Stat(side); err == nil && st.IsDir() {
		return copyTree(side, strings.TrimSuffix(dst, ".jsonl"))
	}
	return nil
}

// copyTree copies a file, or a directory and what is in it.
func copyTree(src, dst string) error {
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		to := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(to, 0o700)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(to, b, 0o600)
	})
}

// sealedEnv is all a sealed cage's harness is given: its token, who it is,
// where its socket is. Nothing from the agent's environment.
func (m *Manager) sealedEnv(s *Session) (map[string]string, error) {
	if s.harness.Name() != "claude" {
		// Another harness keeps its home where the owner's is, as caged: its
		// private directories are mounted at those paths and nothing else of
		// the home is. Its model only through the gateway: no key, no
		// fallback.
		home, _ := os.UserHomeDir()
		env := map[string]string{
			"HOME":                  home,
			"IS_SANDBOX":            "1",
			"SHROOMS_AGENT_SESSION": s.Name(),
			"SHROOMS_AGENT_PROXY":   CageProxyDir + "/proxy.sock",
			"SHROOMS_OUTBOX":        SealedOutboxIn,
			"PATH":                  cagePath(home, false),
			"LANG":                  "C.UTF-8",
		}
		if !s.cageGateway {
			return nil, fmt.Errorf("a sealed %s session has no way to its model without the gateway", s.harness.Title())
		}
		genv, _, _ := m.gatewayFor(s)
		for k, v := range genv {
			env[k] = v
		}
		return env, nil
	}
	env := map[string]string{
		"HOME":                  sealedHome,
		"CLAUDE_CONFIG_DIR":     sealedHome + "/.claude",
		"IS_SANDBOX":            "1",
		"SHROOMS_AGENT_SESSION": s.Name(),
		"SHROOMS_AGENT_PROXY":   CageProxyDir + "/proxy.sock",
		"SHROOMS_OUTBOX":        SealedOutboxIn,
		"PATH":                  cagePath(sealedHome, false),
		"LANG":                  "C.UTF-8",
	}
	// Through the gateway when the harness can be pointed there (ADR-059):
	// the token stays with the agent, and code nobody vouches for cannot
	// read it out of the cage's environment.
	if s.cageGateway {
		genv, _, _ := m.gatewayFor(s)
		for k, v := range genv {
			env[k] = v
		}
		return env, nil
	}
	// No gateway (an agent without its binary in the cage): the token
	// itself, as before ADR-059.
	token, err := m.sealedToken()
	if err != nil {
		return nil, err
	}
	env["CLAUDE_CODE_OAUTH_TOKEN"] = token
	return env, nil
}

// gatewayFor is how a session's harness is pointed at the gateway in its
// cage: its environment and files; ok when it can be (a harness that
// plugs in, with something to say for this cage, and an agent binary in
// the cage to forward with). Claude Code in a caged session runs on the
// owner's own login, which the gateway does not hold: it says nothing there
// and keeps its login.
func (m *Manager) gatewayFor(s *Session) (env, files map[string]string, ok bool) {
	g, is := s.harness.(Gatewayed)
	if !is || s.cage == nil || m.Self == "" {
		return nil, nil, false
	}
	env, files = g.GatewayEnv(s.cage.Sealed), g.GatewayFiles(s.cage.Sealed)
	if bg := m.BasecampGatewayConfig(); bg != nil {
		if b, is := s.harness.(basecampProvided); is {
			files = b.WithBasecamp(files, bg.Models)
		}
	}
	return env, files, len(env)+len(files) > 0
}

// basecampProvided is a harness that can be told about AI Gateway's models
// (basecampgw.go) as a provider of its own: given its gateway files, it
// returns them with the provider added.
type basecampProvided interface {
	WithBasecamp(files map[string]string, models []GatewayModel) map[string]string
}

// cageRules is the nftables ruleset set inside a cage from outside. Every
// cage: no agent port. A sealed one also: nothing local — private, mesh,
// link-local, multicast and loopback-range addresses refused, whatever the
// port — except its own loopback (an app it runs to test) and the neighbour
// discovery IPv6 needs to reach its gateway.
//
// Refused before anything is let through (2026-10-13). DNS was accepted to
// any address ahead of the refusals, so a sealed cage could reach every local
// host on port 53 — the LAN's router answered — and resolve mesh names
// through the machine's resolver; ICMPv6 likewise went anywhere. Found by
// pi5/jimmy breaking out of a real cage on purpose. A sealed cage now asks
// public resolvers (sealedResolvers, given at create), so DNS needs no local
// exception at all.
//
// Replaces what an earlier start left in the namespace rather than adding to
// it: applied on every start the agent makes.
func cageRules(sealed bool) string {
	var b strings.Builder
	b.WriteString("table inet shrooms_cage\ndelete table inet shrooms_cage\n")
	b.WriteString("table inet shrooms_cage {\n\tchain out {\n\t\ttype filter hook output priority 0; policy accept;\n")
	if sealed {
		b.WriteString("\t\toifname \"lo\" accept\n")
		b.WriteString("\t\ticmpv6 type { nd-neighbor-solicit, nd-neighbor-advert, nd-router-solicit, mld2-listener-report } accept\n")
	}
	fmt.Fprintf(&b, "\t\ttcp dport %d reject with tcp reset\n", Port)
	if sealed {
		b.WriteString("\t\tip daddr { 0.0.0.0/8, 10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 169.254.0.0/16, 172.16.0.0/12, " +
			"192.168.0.0/16, 198.18.0.0/15, 224.0.0.0/4, 240.0.0.0/4 } reject\n")
		b.WriteString("\t\tip6 daddr { ::1/128, ::ffff:0:0/96, fc00::/7, fe80::/10, ff00::/8 } reject\n")
	}
	b.WriteString("\t}\n}\n")
	return b.String()
}

// sealedResolvers are the DNS servers a sealed cage asks: public ones, so its
// lookups need no local address (cageRules) and nothing of the machine's own
// resolver — mesh names, the LAN's search domains — reaches it.
var sealedResolvers = []string{"1.1.1.1", "9.9.9.9"}

// sealedDNSArgs are podman's flags for them: these resolvers only, no search
// domains.
func sealedDNSArgs() []string {
	var out []string
	for _, r := range sealedResolvers {
		out = append(out, "--dns", r)
	}
	return append(out, "--dns-search", ".")
}

// No user namespaces in a sealed cage (2026-10-09). The reviewer, asked to
// look for ways out of its own sealed cage, found the boundary held but that
// it could create a user namespace and in it hold every capability — the
// door nearly every recent container-escape bug (overlayfs, nf_tables,
// io_uring) has gone through. Podman will not set user.max_user_namespaces
// per container, so: its default seccomp profile, with clone and unshare
// allowed only without CLONE_NEWUSER, and clone3 answering "not implemented"
// so that callers fall back to clone, where the flag can be seen. Ordinary
// cages keep user namespaces: bwrap and the like need them.

// seccompDefaults are where podman keeps its default profile.
var seccompDefaults = []string{"/usr/share/containers/seccomp.json", "/etc/containers/seccomp.json"}

// sealedSeccomp writes the sealed cages' profile, from podman's default, and
// says where it is.
func (m *Manager) sealedSeccomp() (string, error) {
	var base []byte
	for _, p := range seccompDefaults {
		if b, err := os.ReadFile(p); err == nil {
			base = b
			break
		}
	}
	if base == nil {
		return "", errors.New("no default seccomp profile of podman's to seal a cage with (/usr/share/containers/seccomp.json)")
	}
	out, err := noUserNamespaces(base)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(m.dir, "cages")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	p := filepath.Join(dir, "sealed-seccomp.json")
	return p, os.WriteFile(p, out, 0o600)
}

// cloneNewUser is CLONE_NEWUSER.
const cloneNewUser = 0x10000000

// noUserNamespaces is a seccomp profile without user namespaces: clone,
// clone3 and unshare taken out of its unconditional allow, then clone and
// unshare allowed when their flags (the first argument) lack CLONE_NEWUSER,
// and clone3 refused with ENOSYS.
func noUserNamespaces(profile []byte) ([]byte, error) {
	var p map[string]any
	if err := json.Unmarshal(profile, &p); err != nil {
		return nil, fmt.Errorf("podman's seccomp profile: %w", err)
	}
	rules, _ := p["syscalls"].([]any)
	gone := map[string]bool{"clone": true, "clone3": true, "unshare": true}
	for _, r := range rules {
		rule, _ := r.(map[string]any)
		if rule["action"] != "SCMP_ACT_ALLOW" || len(asList(rule["args"])) > 0 || len(asMap(rule["includes"])) > 0 {
			continue
		}
		var keep []any
		for _, n := range asList(rule["names"]) {
			if !gone[fmt.Sprint(n)] {
				keep = append(keep, n)
			}
		}
		rule["names"] = keep
	}
	rules = append(rules,
		map[string]any{"names": []string{"clone", "unshare"}, "action": "SCMP_ACT_ALLOW",
			"args":    []map[string]any{{"index": 0, "value": cloneNewUser, "valueTwo": 0, "op": "SCMP_CMP_MASKED_EQ"}},
			"comment": "shrooms sealed cage: no new user namespaces (ADR-045)"},
		map[string]any{"names": []string{"clone3"}, "action": "SCMP_ACT_ERRNO", "errnoRet": 38,
			"comment": "shrooms sealed cage: clone3 hides its flags from seccomp; ENOSYS, and callers fall back to clone"})
	p["syscalls"] = rules
	return json.MarshalIndent(p, "", " ")
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}
