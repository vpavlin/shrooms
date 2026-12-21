package agent

// A cage reaches agents only through its own (ADR-044). The agent port is
// closed inside every cage (closeAgentPort), and each caged session gets a
// socket to this agent instead, mounted at /run/shrooms-agent/proxy.sock,
// which forwards what the shrooms tools need — the machines and their
// sessions, an agent's card, SendMessage, GetTask, AckTask, and task_update
// for the session's own tasks — and nothing that makes, deletes or
// reconfigures a session. It names the asker itself, from the session the
// socket belongs to, and says it is caged (cagedHeader), which a receiver can
// believe: no cage can reach an agent except through its own.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// cagedHeader carries the caged session a request comes from, set by its
// own agent's proxy and by nothing else.
const cagedHeader = "X-Shrooms-Caged"

// CageProxyDir is where a cage sees its socket.
const CageProxyDir = "/run/shrooms-agent"

// proxyLabel marks a container with how it was made; one of an older
// generation is made again on its next start. 1: with its socket to its
// agent (ADR-044). 2: without the shrooms daemon's control socket. 3: with
// an IPv4 address of its own (cageNetwork).
const (
	proxyLabel     = "xyz.vpavlin.shrooms.proxy"
	cageGeneration = "3"
	// sealedLabel marks a sealed cage with how it was sealed; 1: without
	// user namespaces (seccomp); 2: public resolvers only (sealedDNSArgs);
	// 3: its socket's directory read-only.
	sealedLabel      = "xyz.vpavlin.shrooms.sealed"
	sealedGeneration = "3"
	// sharedLabel names the shared folder's volume a cage was made with, or
	// is absent: a cage whose label is not what its session asks for now
	// (ticked later, or its meshes changed) is made again (ADR-057). Not a
	// generation: a cage without the folder that is not asked for it stays.
	sharedLabel = "xyz.vpavlin.shrooms.shared"
	// gatewayLabel marks a cage made with the gateway's files (ADR-059).
	gatewayLabel = "xyz.vpavlin.shrooms.gateway"
)

// Machine is one machine on the mesh with an agent's address: this one
// first, then its peers (cmd/shrooms-agent fills Manager.Machines).
type Machine struct {
	Name string     `json:"name"`
	Addr netip.Addr `json:"addr"`
}

// cageProxies are the proxies running, by container.
type cageProxies struct {
	mu sync.Mutex
	ls map[string]net.Listener
}

// proxyDir is the directory a cage's socket is in, on the machine: mounted
// as a directory, so a socket made again after the agent restarts is the one
// the cage sees.
func (m *Manager) proxyDir(container string) string {
	return filepath.Join(m.dir, "cages", container+".d")
}

// startCageProxy serves a caged session's socket, if it is not served yet.
func (m *Manager) startCageProxy(s *Session, container string) error {
	m.proxies.mu.Lock()
	defer m.proxies.mu.Unlock()
	if m.proxies.ls == nil {
		m.proxies.ls = map[string]net.Listener{}
	}
	if _, ok := m.proxies.ls[container]; ok {
		return nil
	}
	dir := m.proxyDir(container)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	sock := filepath.Join(dir, "proxy.sock")
	os.Remove(sock)
	l, err := net.Listen("unix", sock)
	if err != nil {
		return err
	}
	m.proxies.ls[container] = l
	srv := &http.Server{Handler: m.cageProxy(s), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10}
	go srv.Serve(l)
	return nil
}

// stopCageProxy stops serving a cage's socket, and removes it.
func (m *Manager) stopCageProxy(container string) {
	m.proxies.mu.Lock()
	l := m.proxies.ls[container]
	delete(m.proxies.ls, container)
	m.proxies.mu.Unlock()
	if l != nil {
		l.Close()
	}
	os.RemoveAll(m.proxyDir(container))
}

// proxyAllowed: what a cage may ask of an agent, by method and path, and for
// JSON-RPC the method in the body ("" for none).
func proxyAllowed(method, path, rpc string) bool {
	switch {
	case method == http.MethodGet && (path == "/v1/sessions" || path == "/.well-known/agent-card.json" ||
		strings.HasPrefix(path, "/a2a/") && strings.HasSuffix(path, "/.well-known/agent-card.json")):
		return true
	case method == http.MethodPost && (path == "/a2a" || strings.HasPrefix(path, "/a2a/") && !strings.Contains(path[5:], "/")):
		switch rpc {
		case "SendMessage", "SendStreamingMessage", "GetTask", "AckTask":
			return true
		}
	case method == http.MethodPost && isTaskUpdate(path):
		return true // its own machine and session only (cageProxy)
	case method == http.MethodPost && isDrop(path):
		return true // a file to another session, named as this one's (drop.go)
	case method == http.MethodPost && isPublish(path):
		return true // a file published, as its own session, on its own machine (publish.go)
	case isSchedule(path) && (method == http.MethodGet || method == http.MethodPost || method == http.MethodDelete):
		return true // its own schedule, on its own machine (cageProxy, ADR-064)
	}
	return false
}

// isSchedule is a session's schedule, /v1/sessions/{name}/schedule and one
// routine under it; the cage's proxy names its own session there whatever
// the cage wrote.
func isSchedule(path string) bool {
	rest, ok := strings.CutPrefix(path, "/v1/sessions/")
	if !ok {
		return false
	}
	_, tail, ok := strings.Cut(rest, "/")
	return ok && (tail == "schedule" || strings.HasPrefix(tail, "schedule/") && !strings.Contains(tail[len("schedule/"):], "/"))
}

// isTaskUpdate is task_update's path, /v1/tasks/{id}, and nothing under it:
// a cage finishes its own session's tasks, and does not answer, cancel or
// acknowledge anyone's (/answer, /cancel, /ack, /nudge).
func isTaskUpdate(path string) bool {
	id, ok := strings.CutPrefix(path, "/v1/tasks/")
	return ok && id != "" && !strings.Contains(id, "/")
}

// isDrop is a file sent to a session: /v1/sessions/{name}/drop.
func isDrop(path string) bool {
	rest, ok := strings.CutPrefix(path, "/v1/sessions/")
	name, tail, _ := strings.Cut(rest, "/")
	return ok && name != "" && tail == "drop"
}

// cageProxy is a caged session's socket.
func (m *Manager) cageProxy(s *Session) http.Handler {
	mux := http.NewServeMux()
	// Its model, through the agent, which holds the credentials (ADR-059).
	mux.HandleFunc("/llm/{upstream}/{path...}", m.gateway(s))
	mux.HandleFunc("GET /machines", func(w http.ResponseWriter, r *http.Request) {
		ms, err := m.machines()
		if err != nil {
			fail(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, ms)
	})
	// Goals (ADR-096): a status line or "proposed done" for the goal this
	// session's turn runs under, on whichever machine keeps it; a goal
	// proposed for this session. Never from a sealed cage, which finishes
	// its own tasks and nothing else (ADR-045).
	mux.HandleFunc("POST /goal/{op}", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		sealed := s.cage != nil && s.cage.Sealed
		s.mu.Unlock()
		if sealed {
			fail(w, http.StatusForbidden, errors.New("a sealed cage reports through task_update, not goals (ADR-045)"))
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		ms, err := m.machines()
		if err != nil || len(ms) == 0 {
			fail(w, http.StatusBadGateway, fmt.Errorf("the machines on the mesh: %v", err))
			return
		}
		switch op := r.PathValue("op"); op {
		case "propose":
			var req map[string]any
			json.Unmarshal(body, &req)
			if req == nil {
				req = map[string]any{}
			}
			req["session"], req["proposed"] = s.Name(), true
			body, _ = json.Marshal(req)
			m.forward(w, r, ms[0].Addr, "/v1/goals", body, s.Name())
		case "status", "state", "tasks":
			goal := s.Context().Goal
			// A goal named: one its turn runs under, or one it leads here.
			var named struct{ Goal string }
			json.Unmarshal(body, &named)
			if named.Goal != "" && named.Goal != goal {
				g, ok := m.goals.get(m.goalKey(named.Goal))
				if !ok || g.Session != s.Name() {
					fail(w, http.StatusForbidden, errors.New("a cage reports on the goal its turn runs under, or one its session leads"))
					return
				}
				goal = g.ID
			}
			if goal == "" {
				fail(w, http.StatusConflict, errors.New("this turn runs under no goal: there is nothing to update"))
				return
			}
			if op == "tasks" {
				// Its parent is what this turn runs under, as this agent knows it.
				var req map[string]any
				json.Unmarshal(body, &req)
				if req == nil {
					req = map[string]any{}
				}
				req["parent"] = s.Context().Parent
				body, _ = json.Marshal(req)
			}
			name, local, _ := strings.Cut(goal, "/")
			for _, mc := range ms {
				if n, _, _ := strings.Cut(mc.Name, "."); n == name {
					m.forward(w, r, mc.Addr, "/v1/goals/"+url.PathEscape(local)+"/"+op, body, s.Name())
					return
				}
			}
			fail(w, http.StatusBadGateway, fmt.Errorf("the machine that keeps goal %s is not on the mesh", goal))
		default:
			http.NotFound(w, r)
		}
	})
	mux.HandleFunc("/peer/{addr}/{path...}", func(w http.ResponseWriter, r *http.Request) {
		addr, err := netip.ParseAddr(r.PathValue("addr"))
		if err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		path := "/" + r.PathValue("path")
		limit := int64(16 << 20)
		if isDrop(path) || isPublish(path) {
			limit = max(MaxDrop, MaxPublish) + 1
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, limit))
		if err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		var rpc struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		json.Unmarshal(body, &rpc)
		s.mu.Lock()
		sealed := s.cage != nil && s.cage.Sealed
		s.mu.Unlock()
		// A sealed cage answers and asks nothing (ADR-045): it finishes its
		// own tasks, and a review poisoned by what it read cannot instruct
		// the owner's other agents.
		if sealed && !(r.Method == http.MethodPost && isTaskUpdate(path)) {
			// Said as what it is: a refusal, and the way that does exist.
			fail(w, http.StatusForbidden, fmt.Errorf("a sealed cage cannot do this (%s %s %s): it finishes its own tasks and nothing else; "+
				"its results leave through its outbox, /outbox in the cage, carried out by its machine's agent (docs/agents-files.md)", r.Method, path, rpc.Method))
			return
		}
		if !proxyAllowed(r.Method, path, rpc.Method) {
			fail(w, http.StatusForbidden, fmt.Errorf("a cage cannot do this: %s %s %s", r.Method, path, rpc.Method))
			return
		}
		ms, err := m.machines()
		if err != nil || len(ms) == 0 {
			fail(w, http.StatusBadGateway, fmt.Errorf("the machines on the mesh: %v", err))
			return
		}
		self := ms[0]
		switch {
		case isTaskUpdate(path):
			// task_update: on this machine, for this session's tasks.
			if addr != self.Addr {
				fail(w, http.StatusForbidden, errors.New("a cage updates only its own session's tasks, on its own machine"))
				return
			}
			var u map[string]any
			json.Unmarshal(body, &u)
			if u == nil {
				u = map[string]any{}
			}
			u["session"] = s.Name()
			body, _ = json.Marshal(u)
		case isPublish(path):
			// As its own session, through its own machine's agent.
			if addr != self.Addr {
				fail(w, http.StatusForbidden, errors.New("a cage publishes through its own machine's agent"))
				return
			}
			path = "/v1/sessions/" + url.PathEscape(s.Name()) + "/publish"
		case isSchedule(path):
			// Its own calendar only: on this machine, as its own session.
			if addr != self.Addr {
				fail(w, http.StatusForbidden, errors.New("a cage reaches only its own schedule, on its own machine"))
				return
			}
			rest := strings.TrimPrefix(path, "/v1/sessions/")
			_, tail, _ := strings.Cut(rest, "/")
			path = "/v1/sessions/" + url.PathEscape(s.Name()) + "/" + tail
		case rpc.Method == "SendMessage" || rpc.Method == "SendStreamingMessage":
			// The asker, as this agent knows it, not as the cage says.
			if body, err = nameAsker(body, self.Name+"/"+s.Name(), s.Context()); err != nil {
				fail(w, http.StatusBadRequest, err)
				return
			}
		}
		m.forward(w, r, addr, path, body, s.Name())
	})
	return mux
}

// nameAsker writes shrooms/from into a SendMessage's message metadata, and
// the goal and parent of the turn that asks (ADR-096), whatever the cage
// wrote there.
func nameAsker(body []byte, from string, ctx TurnContext) ([]byte, error) {
	var req map[string]any
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, err
	}
	params, _ := req["params"].(map[string]any)
	msg, _ := params["message"].(map[string]any)
	if msg == nil {
		return nil, errors.New("a message is needed")
	}
	meta, _ := msg["metadata"].(map[string]any)
	if meta == nil {
		meta = map[string]any{}
	}
	meta["shrooms/from"] = from
	delete(meta, "shrooms/goal")
	delete(meta, "shrooms/parent")
	if ctx.Goal != "" {
		meta["shrooms/goal"] = ctx.Goal
	}
	if ctx.Parent != "" {
		meta["shrooms/parent"] = ctx.Parent
	}
	msg["metadata"] = meta
	return json.Marshal(req)
}

// forward sends a cage's request to an agent and streams the answer back.
func (m *Manager) forward(w http.ResponseWriter, r *http.Request, addr netip.Addr, path string, body []byte, session string) {
	ctx, cancel := context.WithTimeout(r.Context(), 11*time.Minute) // a blocking send is held for at most 10
	defer cancel()
	u := m.agentURL(addr) + path
	if r.URL.RawQuery != "" {
		u += "?" + r.URL.RawQuery // a file's name and note (drop.go)
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, u, bytes.NewReader(body))
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	req.Header.Set("Content-Type", r.Header.Get("Content-Type"))
	req.Header.Set("Accept", r.Header.Get("Accept"))
	req.Header.Set(cagedHeader, session)
	resp, err := m.client(addr, 0).Do(req)
	if err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	defer resp.Body.Close()
	for _, h := range []string{"Content-Type", "Cache-Control"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	fl, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			w.Write(buf[:n])
			if fl != nil {
				fl.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

// agentURL is where an agent at addr is reached: its port on that address,
// or a test's server.
func (m *Manager) agentURL(addr netip.Addr) string {
	if m.agentAt != nil {
		return m.agentAt(addr)
	}
	return "http://" + net.JoinHostPort(addr.String(), fmt.Sprint(Port))
}

func (m *Manager) machines() ([]Machine, error) {
	if m.Machines == nil {
		return nil, errors.New("this agent does not know the mesh's machines")
	}
	return m.Machines()
}

// closeAgentPort closes the agent port inside a started cage's network
// namespace, from outside it: an nftables rule its root, without NET_ADMIN,
// cannot remove. On every start, since the namespace is made anew.
func (c *Cages) closeAgentPort(ctx context.Context, container string, sealed bool) error {
	pid, err := c.run(ctx, "inspect", "--format", "{{.State.Pid}}", container)
	if err != nil {
		return err
	}
	pid = strings.TrimSpace(pid)
	nft := c.Nft
	if nft == "" {
		if nft = findSbin("nft"); nft == "" {
			return errors.New("no nft on this machine to close the agent port in the cage with")
		}
	}
	cmd := exec.CommandContext(ctx, c.Podman, "unshare", "nsenter", "-t", pid, "-n", nft, "-f", "-")
	cmd.Stdin = strings.NewReader(cageRules(sealed))
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("closing the agent port in the cage: %v: %s", err, lastLine(strings.TrimSpace(string(out))))
	}
	return nil
}

// findSbin finds a system program on PATH or, failing that, where the system
// keeps it. An agent started by the Agents core in Basecamp (ADR-094) gets
// Basecamp's PATH, which need not have the sbin directories: a fresh machine's
// first cage would not start for want of nft, which was there all along in
// /usr/sbin (2026-12-16).
func findSbin(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, d := range []string{"/usr/sbin", "/sbin", "/usr/local/sbin"} {
		p := filepath.Join(d, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}
