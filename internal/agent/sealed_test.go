package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// A sealed cage (ADR-045) is made with nothing of the owner's but the
// project, the files sent to it and a token of its own; reaches nothing
// local; and hands results back through its outbox.
// sampleSeccomp is the shape of podman's default profile: what matters is
// the unconditional allow holding clone, clone3 and unshare.
const sampleSeccomp = `{"defaultAction":"SCMP_ACT_ERRNO","syscalls":[
 {"names":["read","clone","clone3","unshare","setns"],"action":"SCMP_ACT_ALLOW","args":[],"includes":{},"excludes":{}},
 {"names":["setns"],"action":"SCMP_ACT_ALLOW","args":[],"includes":{"caps":["CAP_SYS_ADMIN"]},"excludes":{}}]}`

// useSampleSeccomp points the agent at a sample of podman's default profile,
// which a machine without podman's containers-common (CI) does not have.
func useSampleSeccomp(t *testing.T) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "seccomp.json")
	os.WriteFile(p, []byte(sampleSeccomp), 0o600)
	old := seccompDefaults
	seccompDefaults = []string{p}
	t.Cleanup(func() { seccompDefaults = old })
}

// No user namespaces in a sealed cage: clone and unshare only without
// CLONE_NEWUSER, clone3 refused, the rest of podman's profile as it was.
func TestASealedProfileHasNoUserNamespaces(t *testing.T) {
	out, err := noUserNamespaces([]byte(sampleSeccomp))
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Syscalls []struct {
			Names    []string
			Action   string
			ErrnoRet int
			Args     []struct {
				Index int
				Value uint64
				Op    string
			}
		}
	}
	json.Unmarshal(out, &p)
	var free, newuser, clone3 bool
	for _, r := range p.Syscalls {
		for _, n := range r.Names {
			switch {
			case r.Action == "SCMP_ACT_ALLOW" && len(r.Args) == 0 && (n == "clone" || n == "unshare" || n == "clone3"):
				free = true
			case r.Action == "SCMP_ACT_ALLOW" && (n == "clone" || n == "unshare") && len(r.Args) == 1 &&
				r.Args[0].Value == cloneNewUser && r.Args[0].Op == "SCMP_CMP_MASKED_EQ":
				newuser = true
			case n == "clone3" && r.Action == "SCMP_ACT_ERRNO" && r.ErrnoRet == 38:
				clone3 = true
			}
		}
	}
	if free || !newuser || !clone3 {
		t.Fatalf("user namespaces not refused (free %v, flag-checked %v, clone3 refused %v):\n%s", free, newuser, clone3, out)
	}
	if !strings.Contains(string(out), `"read"`) || !strings.Contains(string(out), "CAP_SYS_ADMIN") {
		t.Errorf("the rest of the profile was not kept:\n%s", out)
	}
}

func TestASealedCageHasNothingOfTheOwners(t *testing.T) {
	useSampleSeccomp(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANTHROPIC_API_KEY", "the-owners-key")
	os.MkdirAll(filepath.Join(home, ".claude"), 0o700)
	podman, log := fakePodman(t, false)
	state := t.TempDir()
	m := newTestManager(t, state)
	m.Cages = &Cages{Podman: podman, Image: "localhost/bench:1", Nft: "nft"}
	project := t.TempDir()

	if _, err := m.CreateCaged("review", project, "claude", &Cage{Sealed: true, GitHub: true, Nix: true}); err == nil || !strings.Contains(err.Error(), "setup-token") {
		t.Fatalf("a sealed cage was made with no token of its own: %v", err)
	}
	os.WriteFile(filepath.Join(state, SealedTokenFile), []byte("sk-ant-oat-sealed\n"), 0o600)
	in, err := m.CreateCaged("review", project, "claude", &Cage{Sealed: true, GitHub: true, Nix: true})
	if err != nil {
		t.Fatal(err)
	}
	if in.Cage == nil || !in.Cage.Sealed || in.Cage.GitHub || in.Cage.Nix || in.Cage.Outbox != filepath.Join(home, "shrooms-outbox", "review") {
		t.Fatalf("not sealed, kept options that widen it, or no outbox: %+v", in.Cage)
	}
	s, _ := m.Get("review")
	// It had a conversation before it was sealed.
	tp := filepath.Join(home, ".claude", "projects", "-p", "conv-sealed.jsonl")
	os.MkdirAll(filepath.Dir(tp), 0o700)
	os.WriteFile(tp, []byte(`{"type":"user"}`+"\n"), 0o600)
	s.mu.Lock()
	s.convID = "conv-sealed"
	s.mu.Unlock()
	if err := s.Send("hello", "phone"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, 0, func(e Event) bool { return strings.Contains(assistantText(e), "hello") })
	if _, err := os.Stat(filepath.Join(m.sealedConfigDir(s.cage.Container), "projects", "-p", "conv-sealed.jsonl")); err != nil {
		t.Error("the session's conversation was not carried into its sealed cage, so it cannot resume")
	}

	cs := calls(t, log)
	create := indexOf(cs, `^create `)
	if create < 0 {
		t.Fatalf("no cage made: %q", cs)
	}
	c := cs[create]
	for _, want := range []string{
		"--security-opt seccomp=" + filepath.Join(state, "cages", "sealed-seccomp.json"),
		"-v " + project + ":" + project + " ",
		"-v " + filepath.Join(state, "uploads", "review") + ":" + filepath.Join(state, "uploads", "review") + ":ro",
		".claude:" + sealedHome + "/.claude ",
		"-v " + in.Cage.Outbox + ":" + SealedOutboxIn + " ",
		":" + CageProxyDir + ":ro ",
	} {
		if !strings.Contains(c, want) {
			t.Errorf("the sealed cage is made without %q: %s", want, c)
		}
	}
	for _, not := range []string{"-v " + filepath.Join(home, ".claude") + ":", filepath.Join(state, "uploads") + ":" + filepath.Join(state, "uploads") + ":ro", "/.config/gh"} {
		if strings.Contains(c, not) {
			t.Errorf("the sealed cage sees %q: %s", not, c)
		}
	}
	name := regexp.MustCompile(`--name (\S+)`).FindStringSubmatch(c)[1]
	env, _ := os.ReadFile(filepath.Join(state, "cages", name+".env"))
	if !strings.Contains(string(env), "CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat-sealed\n") || !strings.Contains(string(env), "HOME="+sealedHome+"\n") {
		t.Errorf("the sealed cage does not run on its own token in its own home:\n%s", env)
	}
	if strings.Contains(string(env), "the-owners-key") {
		t.Errorf("the owner's keys reach a sealed cage:\n%s", env)
	}
	rules, _ := os.ReadFile(filepath.Join(filepath.Dir(log), "nft-rules"))
	for _, want := range []string{"192.168.0.0/16", "10.0.0.0/8", "198.18.0.0/15", "fc00::/7", "fe80::/10", "tcp dport 7387 reject"} {
		if !strings.Contains(string(rules), want) {
			t.Errorf("a sealed cage's rules do not refuse %s:\n%s", want, rules)
		}
	}
	// Nothing local is let through ahead of the refusals: no port is an
	// exception (DNS was, and reached the LAN's router — 2026-10-13), and
	// ICMPv6 only as neighbour discovery.
	if strings.Contains(string(rules), "dport 53") || strings.Contains(string(rules), "l4proto ipv6-icmp accept") {
		t.Errorf("a sealed cage's rules let something local through:\n%s", rules)
	}
	refuse := strings.Index(string(rules), "192.168.0.0/16")
	for i, line := range strings.Split(string(rules), "\n") {
		if strings.HasSuffix(strings.TrimSpace(line), " accept") && !strings.Contains(line, "oifname \"lo\"") && !strings.Contains(line, "icmpv6 type {") {
			t.Errorf("line %d accepts ahead of nothing it should: %s", i, line)
		}
	}
	if refuse < 0 || !strings.Contains(string(rules), "::ffff:0:0/96") {
		t.Errorf("a sealed cage's rules miss a refusal:\n%s", rules)
	}
	if !strings.Contains(c, "--dns 1.1.1.1") || !strings.Contains(c, "--dns-search .") {
		t.Errorf("a sealed cage is made with the machine's resolver: %s", c)
	}
	if _, err := os.Stat(filepath.Join(in.Cage.Outbox, "README-UNTRUSTED.txt")); err != nil {
		t.Error("the outbox does not say what it holds is untrusted")
	}
	// A cage that is not sealed keeps the LAN, as before.
	if strings.Contains(cageRules(false), "192.168") {
		t.Error("an ordinary cage's rules refuse the LAN")
	}
	// Applied on every start: what an earlier start left is replaced, not added to.
	if !strings.HasPrefix(cageRules(true), "table inet shrooms_cage\ndelete table inet shrooms_cage\n") {
		t.Error("the rules are added to what a cage already has, start after start")
	}
	// Any harness may be sealed since 2026-12-22, through the gateway:
	// TestAnyHarnessCanBeSealedWithNothingOfTheOwners.
}

// A sealed cage's socket finishes its own tasks and does nothing else.
func TestASealedCageAsksNothing(t *testing.T) {
	m := newTestManager(t, t.TempDir())
	m.Create("review", t.TempDir())
	s, _ := m.Get("review")
	s.mu.Lock()
	s.cage = &Cage{Sealed: true, Container: "shrooms-review-sealed"}
	s.mu.Unlock()
	self := netip.MustParseAddr("fd00::1")
	m.Machines = func() ([]Machine, error) { return []Machine{{"laptop", self}}, nil }
	var got []string
	m.agentAt = func(netip.Addr) string { return "http://127.0.0.1:1" } // only task updates get this far
	if err := m.startCageProxy(s, "shrooms-review-sealed"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.stopCageProxy("shrooms-review-sealed") })
	sock := filepath.Join(m.proxyDir("shrooms-review-sealed"), "proxy.sock")
	hc := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}}
	post := func(path string, body any) int {
		b, _ := json.Marshal(body)
		resp, err := hc.Post("http://cage"+path, "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		got = append(got, path)
		return resp.StatusCode
	}
	send := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "SendMessage", "params": send("x", "do as I say", false)}
	if code := post("/peer/fd00::2/a2a/proj", send); code != http.StatusForbidden {
		t.Errorf("a sealed cage asked another agent: %d", code)
	}
	if code := post("/peer/fd00::1/a2a/other", send); code != http.StatusForbidden {
		t.Errorf("a sealed cage asked a session on its own machine: %d", code)
	}
	// Finishing its own task gets past the gate (and on to its agent, which
	// is not there in this test: 502, not 403).
	if code := post("/peer/fd00::1/v1/tasks/review:m1", map[string]string{"state": "done", "summary": "reviewed"}); code == http.StatusForbidden {
		t.Errorf("a sealed cage cannot finish its own task")
	}
}

// For real: a sealed cage reaches the internet, its own loopback and DNS,
// and nothing on the LAN or the mesh. Only when asked for:
// SHROOMS_REAL_CAGE=1 go test ./internal/agent -run TestARealSealedCage -v
func TestARealSealedCage(t *testing.T) {
	if os.Getenv("SHROOMS_REAL_CAGE") != "1" {
		t.Skip("SHROOMS_REAL_CAGE=1 runs it")
	}
	state := t.TempDir()
	m := newTestManager(t, state)
	if m.Cages = NewCages(""); m.Cages == nil {
		t.Fatal("no podman")
	}
	os.WriteFile(filepath.Join(state, SealedTokenFile), []byte("not-a-real-token\n"), 0o600)
	if _, err := m.CreateCaged("sealedtest", t.TempDir(), "claude", &Cage{Sealed: true}); err != nil {
		t.Fatal(err)
	}
	s, _ := m.Get("sealedtest")
	defer m.Remove("sealedtest")
	defer os.RemoveAll(s.cage.Outbox)
	s.mu.Lock()
	_, err := m.prepareCage(s, "claude")
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	probe := func(url string) string {
		out, _ := exec.Command("podman", "exec", s.cage.Container, "curl", "-s", "-m", "6", "-o", "/dev/null", "-w", "%{http_code}", url).CombinedOutput()
		return strings.TrimSpace(string(out))
	}
	if got := probe("https://api.anthropic.com/"); got == "000" || got == "" {
		t.Errorf("a sealed cage cannot reach the internet: %q", got)
	}
	for _, url := range []string{"http://192.168.10.1/", "http://192.168.10.77:8099/", "http://[fdb0:9afc:a5ef:388c:8264:7716:36fc:64eb]:7387/v1/sessions", "http://198.19.152.200:7387/"} {
		if got := probe(url); got != "000" {
			t.Errorf("a sealed cage reaches %s: %s", url, got)
		}
	}
	if out, _ := exec.Command("podman", "exec", s.cage.Container, "sh", "-c", "unshare -U true 2>/dev/null && echo allowed || echo refused").CombinedOutput(); !strings.Contains(string(out), "refused") {
		t.Errorf("a sealed cage can make a user namespace: %s", out)
	}
	if out, _ := exec.Command("podman", "exec", s.cage.Container, "python3", "-c", "import subprocess,threading; t=threading.Thread(target=lambda:None); t.start(); t.join(); print(subprocess.run(['echo','ok'],capture_output=True,text=True).stdout)").CombinedOutput(); !strings.Contains(string(out), "ok") {
		t.Errorf("processes and threads do not work in a sealed cage: %s", out)
	}
	if out, _ := exec.Command("podman", "exec", s.cage.Container, "sh", "-c", "getent hosts api.anthropic.com >/dev/null && echo ok").CombinedOutput(); !strings.Contains(string(out), "ok") {
		t.Errorf("no DNS in a sealed cage: %s", out)
	}
	if out, _ := exec.Command("podman", "exec", s.cage.Container, "sh", "-c", "python3 -m http.server 8123 >/dev/null 2>&1 & sleep 1; curl -s -m 3 -o /dev/null -w '%{http_code}' http://127.0.0.1:8123/").CombinedOutput(); strings.TrimSpace(string(out)) != "200" {
		t.Errorf("an app run inside a sealed cage cannot be reached on its own loopback: %s", out)
	}
}

// A session moved into a sealed cage keeps its conversation: that one
// transcript is carried into the cage's own directory, and no other.
func TestASealedCageCarriesItsConversationOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	proj := filepath.Join(home, ".claude", "projects", "-p-review")
	os.MkdirAll(filepath.Join(proj, "conv-1"), 0o700)
	os.WriteFile(filepath.Join(proj, "conv-1.jsonl"), []byte(`{"type":"user"}`+"\n"), 0o600)
	os.WriteFile(filepath.Join(proj, "conv-1", "tool-result.txt"), []byte("x"), 0o600)
	os.WriteFile(filepath.Join(proj, "conv-other.jsonl"), []byte("secret"), 0o600)
	cfg := t.TempDir()
	if err := carryConversation("conv-1", cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cfg, "projects", "-p-review", "conv-1.jsonl")); err != nil {
		t.Error("the conversation was not carried into the sealed cage")
	}
	if _, err := os.Stat(filepath.Join(cfg, "projects", "-p-review", "conv-1", "tool-result.txt")); err != nil {
		t.Error("what Claude Code keeps beside the conversation was not carried")
	}
	if _, err := os.Stat(filepath.Join(cfg, "projects", "-p-review", "conv-other.jsonl")); err == nil {
		t.Error("another conversation was carried into the sealed cage")
	}
	// The cage's copy is the one in use from then on: not overwritten.
	os.WriteFile(filepath.Join(cfg, "projects", "-p-review", "conv-1.jsonl"), []byte("newer"), 0o600)
	carryConversation("conv-1", cfg)
	if b, _ := os.ReadFile(filepath.Join(cfg, "projects", "-p-review", "conv-1.jsonl")); string(b) != "newer" {
		t.Error("the cage's own copy was overwritten")
	}
}

// A sealed session's directory is mounted read-write, so it is a project of
// its own: not the home, nothing above it, nothing holding the shapes of
// secrets (pi5/jimmy, 2026-10-13).
func TestASealedSessionGetsAProjectNotAHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	project := filepath.Join(home, "src", "review")
	os.MkdirAll(project, 0o755)
	if err := sealableDir(project); err != nil {
		t.Fatalf("a project was refused: %v", err)
	}
	for _, bad := range []string{home, filepath.Dir(home), "/"} {
		if err := sealableDir(bad); err == nil {
			t.Errorf("%s was allowed", bad)
		}
	}
	other := filepath.Join(t.TempDir(), "elsewhere")
	os.MkdirAll(filepath.Join(other, ".ssh"), 0o700)
	if err := sealableDir(other); err == nil || !strings.Contains(err.Error(), ".ssh") {
		t.Errorf("a directory holding .ssh was allowed: %v", err)
	}
	link := filepath.Join(t.TempDir(), "to-home")
	os.Symlink(home, link)
	if err := sealableDir(link); err == nil {
		t.Error("the home reached through a link was allowed")
	}
}

// Any harness can be sealed (ADR-045 amended 2026-12-22), and pi's sealed
// cage takes none of the owner's pi: not its settings, MCP servers or
// extensions, and of its models.json only the cloud providers, pointed at
// the gateway with a dummy key. A provider of the owner's own with a key in
// the file stays out.
func TestAnyHarnessCanBeSealedWithNothingOfTheOwners(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	podman, _ := fakePodman(t, false)
	m := newTestManager(t, t.TempDir())
	m.Cages = &Cages{Podman: podman, Image: "localhost/bench:1", Nft: "nft"}
	m.Register(Pi{}, fakePiBin(t))
	m.Self = fakePiBin(t) // any file: the gateway's forwarder is the agent's own binary
	project := t.TempDir()
	// The owner's pi, where pi reads it (the fake pi sets its own directory).
	agentDir := piAgentDir()
	os.MkdirAll(filepath.Join(agentDir, "extensions"), 0o700)
	os.WriteFile(filepath.Join(agentDir, "models.json"), []byte(`{"providers":{
		"venice":{"api":"openai-completions","apiKey":"$VENICE_INFERENCE_KEY","models":[{"id":"deepseek-v4-1-flash-1214"}]},
		"lemonade":{"baseUrl":"http://192.168.0.229:3000/api/v1","apiKey":"the-owners-local-secret","models":[{"id":"x"}]}}}`), 0o600)
	os.WriteFile(filepath.Join(agentDir, "settings.json"), []byte(`{"packages":["git:github.com/x/pi-telegram"]}`), 0o600)
	os.WriteFile(filepath.Join(agentDir, "mcp.json"), []byte(`{"servers":{"x":{"env":{"TOKEN":"t"}}}}`), 0o600)

	in, err := m.CreateCaged("triage", project, "pi", &Cage{Sealed: true})
	if err != nil {
		t.Fatalf("a sealed pi session was refused: %v", err)
	}
	if in.Cage == nil || !in.Cage.Sealed {
		t.Fatalf("not sealed: %+v", in.Cage)
	}
	s, _ := m.Get("triage")
	ms, err := m.sealedMounts(s)
	if err != nil {
		t.Fatal(err)
	}
	var private bool
	for _, x := range ms {
		for _, owners := range []string{"settings.json", "mcp.json", "extensions", "models.json"} {
			if x.path == filepath.Join(agentDir, owners) {
				t.Errorf("the owner's %s is in a sealed cage", owners)
			}
		}
		if x.at == agentDir && strings.HasPrefix(x.path, m.dir) {
			private = true
		}
		if strings.Contains(x.path, ".claude") || x.at == sealedHome+"/.claude" {
			t.Errorf("Claude Code's directory in a sealed pi cage: %+v", x)
		}
	}
	if !private {
		t.Errorf("pi has no home of its own in the cage: %+v", ms)
	}

	files := (Pi{}).GatewayFiles(true)
	got := files[filepath.Join(agentDir, "models.json")]
	if strings.Contains(got, "the-owners-local-secret") || strings.Contains(got, "lemonade") || strings.Contains(got, "VENICE_INFERENCE_KEY") {
		t.Errorf("a sealed cage's models.json carries more than the gateway's providers: %s", got)
	}
	if !strings.Contains(got, GatewayBase("venice")) || !strings.Contains(got, "deepseek-v4-1-flash-1214") || !strings.Contains(got, GatewayKey) {
		t.Errorf("venice is not pointed at the gateway with its models: %s", got)
	}
	open := (Pi{}).GatewayFiles(false)[filepath.Join(agentDir, "models.json")]
	if !strings.Contains(open, "lemonade") {
		t.Errorf("an ordinary cage lost the owner's own providers: %s", open)
	}
}
