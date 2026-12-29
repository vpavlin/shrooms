package main

// An A2A client for agents (docs/agents-together.md): `shrooms-agent a2a`
// for those that would rather run a command, and the tools of
// `shrooms-agent mcp` (mcp.go) for those that take MCP. It asks sessions on
// other machines — or this one — over the mesh.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/vpavlin/shrooms/internal/agent"
)

const a2aUsage = `usage:
  shrooms-agent a2a list                                 the agents on the mesh: MACHINE/SESSION, harness, state
  shrooms-agent a2a send [--wait] [--title T] [--fresh] MACHINE/SESSION TEXT
                                                         ask a session: a new task. --wait prints its reply,
                                                         --title names the task in lists, --fresh starts it on a
                                                         fresh conversation where its owner allows that
  shrooms-agent a2a reply [--wait] TASK TEXT             more on a task you sent: the answer it asked for,
                                                         or a correction. Not a new task
  shrooms-agent a2a send-file [--note N] MACHINE/SESSION FILE
                                                         push a file to a session that takes files from this one
  shrooms-agent a2a get  TASK                            where a task stands, and its reply
  shrooms-agent a2a cancel TASK                          interrupt it
  shrooms-agent a2a ack TASK                             you have seen its result: it is closed for you
  shrooms-agent a2a update TASK done|blocked|failed SUMMARY
                                                         (the worker) finish a task given to this session

MACHINE is a peer's name as "shrooms status" shows it, or its overlay address.
TASK is what send printed: MACHINE/SESSION:MESSAGE-ID. SESSION:MESSAGE-ID works
too; the machine is then found by asking.

A task's state: submitted (queued: the session is busy and has not read it
yet), working, input-required (it asks you: answer with reply), auth-required
(from a cage: held until that session's owner allows or declines you),
completed, failed, rejected (refused, with why), canceled.`

// a2aClient reaches agents: machines found through the daemon's socket.
type a2aClient struct {
	sock string
	// dial, when set, is how every request goes: a cage's socket.
	dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// base is an agent's URL; the agent's port on its overlay address, but
	// a test's server in tests.
	base func(netip.Addr) string
	// peers lists the machines with agents: this one and the daemon's peers.
	peers func() ([]machine, error)
}

type machine struct {
	Name string
	Addr netip.Addr
}

func newA2AClient(sock string) a2aClient {
	// In a cage, agents are reached only through its own agent's socket
	// (ADR-044): the machines from it, and every request through it.
	if p := os.Getenv("SHROOMS_AGENT_PROXY"); p != "" {
		return newProxiedClient(p)
	}
	c := a2aClient{sock: sock, base: func(a netip.Addr) string {
		return "http://" + net.JoinHostPort(a.String(), fmt.Sprint(agent.Port))
	}}
	// This machine, as agent.LocalAddr or by its own mesh addresses, is
	// reached through the agent's own socket; every other address over the
	// mesh (ADR-056). Over its own mesh address it would be a caller like any
	// other device: the agent no longer takes that for its owner (audit
	// F-24, 2026-10-19).
	local := agent.SocketPath()
	self := func(a netip.Addr) bool {
		if a == agent.LocalAddr {
			return true
		}
		if st, err := fetchStatus(sock); err == nil {
			for _, m := range st.Meshes {
				if o, err := netip.ParseAddr(m.Overlay); err == nil && o == a {
					return true
				}
			}
		}
		return false
	}
	c.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if host, _, err := net.SplitHostPort(addr); err == nil {
			if a, err := netip.ParseAddr(host); err == nil && self(a) && agent.SocketUp(local) {
				return (&net.Dialer{}).DialContext(ctx, "unix", local)
			}
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	c.peers = func() ([]machine, error) {
		st, err := fetchStatus(sock)
		if err == nil && len(st.Meshes) > 0 {
			return st.machines(), nil
		}
		if agent.SocketUp(local) {
			host, _ := os.Hostname()
			return []machine{{host, agent.LocalAddr}}, nil
		}
		if err == nil {
			err = errors.New("this machine is in no mesh, and no agent answers on " + local)
		}
		return nil, err
	}
	return c
}

// machines is this device and its peers, each once — a peer on two meshes
// is one machine — by the names the mesh knows them by: this device as the
// daemon names it ("laptop"), not by its hostname.
func (st status) machines() []machine {
	var out []machine
	seen := map[string]bool{}
	self := st.Name
	if self == "" {
		self, _ = os.Hostname()
	}
	for _, m := range st.Meshes {
		if a, err := netip.ParseAddr(m.Overlay); err == nil {
			out = append(out, machine{self, a})
			seen[self] = true
			break
		}
	}
	for _, p := range st.Peers {
		if a, err := netip.ParseAddr(p.Overlay); err == nil && !seen[p.Name] {
			out = append(out, machine{p.Name, a})
			seen[p.Name] = true
		}
	}
	return out
}

func a2aMain(args []string) error {
	if len(args) == 0 {
		return errors.New(a2aUsage)
	}
	fs := flag.NewFlagSet("a2a "+args[0], flag.ContinueOnError)
	wait := fs.Bool("wait", false, "wait for the turn to end and print the reply")
	title := fs.String("title", "", "send: a few words saying what you ask, for lists of tasks")
	fresh := fs.Bool("fresh", false, "send: start the session on a fresh conversation for this task, where its owner allows it")
	note := fs.String("note", "", "send-file: what the file is and what to do with it")
	sock := fs.String("socket", agent.DefaultDaemonSocket, "the shrooms daemon's control socket, to find machines by name")
	if err := fs.Parse(flagsFirst(args[1:], "wait", "fresh")); err != nil {
		return err
	}
	c := newA2AClient(*sock)
	rest := fs.Args()
	var t cliTask
	var err error
	switch {
	case args[0] == "list":
		out, err := c.list()
		if err != nil {
			return err
		}
		fmt.Print(out)
		return nil
	case args[0] == "send" && len(rest) >= 2:
		t, err = c.send(rest[0], strings.Join(rest[1:], " "), *title, *wait, *fresh)
		// Printed as get, reply, ack and cancel take it: with its machine.
		if machine, _, _ := strings.Cut(rest[0], "/"); err == nil && t.ID != "" && !strings.Contains(t.ID, "/") {
			t.ID = machine + "/" + t.ID
		}
	case args[0] == "send-file" && len(rest) == 2:
		at, err := c.sendFile(rest[0], rest[1], *note, true)
		if err != nil {
			return err
		}
		fmt.Printf("sent %s to %s, kept there at %s\n", filepath.Base(rest[1]), rest[0], at)
		return nil
	case args[0] == "reply" && len(rest) >= 2:
		t, err = c.answer(rest[0], strings.Join(rest[1:], " "), *wait)
	case args[0] == "get" && len(rest) == 1:
		t, err = c.task(rest[0], "GetTask")
	case args[0] == "cancel" && len(rest) == 1:
		t, err = c.task(rest[0], "CancelTask")
	case args[0] == "ack" && len(rest) == 1:
		t, err = c.task(rest[0], "AckTask")
	case args[0] == "update" && len(rest) >= 2:
		t, err = c.update(rest[0], rest[1], strings.Join(rest[2:], " "))
	default:
		return errors.New(a2aUsage)
	}
	if err != nil {
		return err
	}
	fmt.Print(t.String())
	if t.State() == "failed" || t.State() == "rejected" {
		os.Exit(2)
	}
	return nil
}

type cliTask struct {
	ID       string         `json:"id"`
	Metadata map[string]any `json:"metadata"`
	Status   struct {
		State   string `json:"state"`
		Message *struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"message"`
	} `json:"status"`
}

func (t cliTask) State() string {
	return strings.ToLower(strings.TrimPrefix(t.Status.State, "TASK_STATE_"))
}

// String is the task as a person or a model reads it: its id and state, then
// what the session said.
func (t cliTask) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "task %s: %s\n", t.ID, strings.ReplaceAll(t.State(), "_", "-"))
	// The supervision (shrooms extension): what a quiet task is doing.
	var notes []string
	if q, _ := t.Metadata["shrooms/queued"].(bool); q {
		notes = append(notes, "queued: the session is busy and starts it when free")
	}
	if n, _ := t.Metadata["shrooms/nudges"].(float64); n > 0 {
		notes = append(notes, fmt.Sprintf("reminded %d times for going quiet", int(n)))
	}
	if s, _ := t.Metadata["shrooms/stalled"].(bool); s {
		notes = append(notes, "stalled: no progress after the reminders; its owner is told")
	}
	if a, _ := t.Metadata["shrooms/acknowledged"].(bool); a {
		notes = append(notes, "acknowledged")
	}
	for _, n := range notes {
		fmt.Fprintf(&b, "(%s)\n", n)
	}
	if t.Status.Message != nil {
		for _, p := range t.Status.Message.Parts {
			if p.Text != "" {
				fmt.Fprintf(&b, "\n%s\n", p.Text)
			}
		}
	}
	return b.String()
}

// send asks MACHINE/SESSION; with wait, the answer is the turn's end.
func (c a2aClient) send(to, text, title string, wait, fresh bool) (cliTask, error) {
	return c.message(to, "", text, title, wait, fresh)
}

// answer is more on a task already open — what it said it needs:
// MACHINE/SESSION:MESSAGE-ID.
func (c a2aClient) answer(ref, text string, wait bool) (cliTask, error) {
	name, id, err := c.taskRef(ref)
	if err != nil {
		return cliTask{}, err
	}
	session, _, _ := strings.Cut(id, ":")
	return c.message(name+"/"+session, id, text, "", wait, false)
}

// taskRef reads a task as MACHINE/SESSION:MESSAGE-ID or SESSION:MESSAGE-ID;
// for the second, the machine is the one whose agent knows the task.
func (c a2aClient) taskRef(ref string) (machine, id string, err error) {
	if name, rest, ok := strings.Cut(ref, "/"); ok {
		if !strings.Contains(rest, ":") || name == "" {
			return "", "", fmt.Errorf("%q: a task is MACHINE/SESSION:MESSAGE-ID (or SESSION:MESSAGE-ID), as send printed it", ref)
		}
		return name, rest, nil
	}
	if !strings.Contains(ref, ":") {
		return "", "", fmt.Errorf("%q: a task is MACHINE/SESSION:MESSAGE-ID (or SESSION:MESSAGE-ID), as send printed it", ref)
	}
	ms, err := c.peers()
	if err != nil {
		return "", "", fmt.Errorf("finding the machine of %s: %w", ref, err)
	}
	for _, m := range ms {
		if _, err := c.rpc(m.Addr, "/a2a", "GetTask", map[string]any{"id": ref}, false); err == nil {
			return m.Name, ref, nil
		}
	}
	return "", "", fmt.Errorf("no machine on the mesh knows task %s: give it as MACHINE/SESSION:MESSAGE-ID", ref)
}

func (c a2aClient) message(to, taskID, text, title string, wait, fresh bool) (cliTask, error) {
	name, session, ok := strings.Cut(to, "/")
	if !ok || session == "" {
		return cliTask{}, fmt.Errorf("%q: want MACHINE/SESSION", to)
	}
	addr, err := c.resolve(name)
	if err != nil {
		return cliTask{}, err
	}
	meta := map[string]any{}
	if me := os.Getenv("SHROOMS_AGENT_SESSION"); me != "" {
		// This machine by its mesh name, as the other side lists it.
		host, _ := os.Hostname()
		if ms, err := c.peers(); err == nil && len(ms) > 0 {
			host = ms[0].Name
		}
		meta["shrooms/from"] = host + "/" + me
	}
	if title != "" {
		meta["shrooms/title"] = title
	}
	// The goal this turn works under, and where the ask comes from
	// (ADR-096), as this session's agent knows them. In a cage its proxy
	// writes them instead.
	ctx := c.turnContext()
	if ctx.Goal != "" || ctx.Parent != "" {
		if ctx.Goal != "" {
			meta["shrooms/goal"] = ctx.Goal
		}
		if ctx.Parent != "" {
			meta["shrooms/parent"] = ctx.Parent
		}
	}
	// A new task on a fresh conversation (ADR-072): honoured only where
	// the receiver's owner allows it, refused with why elsewhere.
	if fresh && taskID == "" {
		meta["shrooms/fresh"] = true
	}
	msg := map[string]any{"messageId": newMessageID(), "role": "ROLE_USER",
		"parts": []any{map[string]any{"text": text}}, "metadata": meta}
	if taskID != "" {
		msg["taskId"] = taskID
	}
	params := map[string]any{"message": msg, "configuration": map[string]any{"blocking": wait}}
	t, err := c.rpc(addr, "/a2a/"+session, "SendMessage", params, wait)
	if err == nil && taskID == "" && t.ID != "" {
		c.recordUnderGoal(ctx, name+"/"+t.ID)
	}
	return t, err
}

// recordUnderGoal tells the goal this turn runs under about a task just asked,
// so the goal lists it even when the receiver's agent is too old to keep the
// goal on the task. Best effort: the ask has been made either way.
func (c a2aClient) recordUnderGoal(ctx agent.TurnContext, ref string) {
	if os.Getenv("SHROOMS_AGENT_PROXY") != "" {
		c.cagePost("/goal/tasks", map[string]string{"task": ref})
		return
	}
	if ctx.Goal == "" {
		return
	}
	c.goalPost(ctx.Goal, "/tasks", map[string]string{"task": ref, "parent": ctx.Parent})
}

// task calls method (GetTask, CancelTask, AckTask) on MACHINE/SESSION:MESSAGE-ID.
func (c a2aClient) task(ref, method string) (cliTask, error) {
	name, id, err := c.taskRef(ref)
	if err != nil {
		return cliTask{}, err
	}
	addr, err := c.resolve(name)
	if err != nil {
		return cliTask{}, err
	}
	return c.rpc(addr, "/a2a", method, map[string]any{"id": id}, false)
}

// update is a worker's word on a task given to its session on this machine:
// done, blocked (and what it needs) or failed.
func (c a2aClient) update(id, state, summary string) (cliTask, error) {
	// Its own machine's task: a MACHINE/ in front is this machine.
	if _, rest, ok := strings.Cut(id, "/"); ok {
		id = rest
	}
	// The shape first, as get and ack check it: without its SESSION: an id
	// is not found, and the 404 below then reads as "not your task" when the
	// id is only short (pi5/jimmy, 2026-10-15).
	if !strings.Contains(id, ":") {
		return cliTask{}, fmt.Errorf("%q: a task is MACHINE/SESSION:MESSAGE-ID (or SESSION:MESSAGE-ID), as send printed it", id)
	}
	ms, err := c.peers()
	if err != nil || len(ms) == 0 {
		return cliTask{}, fmt.Errorf("this machine's agent: %v", err)
	}
	body, _ := json.Marshal(map[string]string{"state": state, "summary": summary, "session": os.Getenv("SHROOMS_AGENT_SESSION")})
	resp, err := c.http(30*time.Second).Post(c.base(ms[0].Addr)+"/v1/tasks/"+url.PathEscape(id),
		"application/json", bytes.NewReader(body))
	if err != nil {
		return cliTask{}, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusNotFound {
		return cliTask{}, fmt.Errorf("no task %s given to this session here: update is for the worker, the session a task was sent to. "+
			"To answer or correct a task you sent, use: a2a reply MACHINE/SESSION:MESSAGE-ID TEXT", id)
	}
	if resp.StatusCode != http.StatusOK {
		return cliTask{}, fmt.Errorf("task_update: %s: %.300s", resp.Status, b)
	}
	var t cliTask
	return t, json.Unmarshal(b, &t)
}

// list is every agent session on the mesh, one line each, from each
// machine's agent; machines without one, or away, are left out.
func (c a2aClient) list() (string, error) {
	ms, err := c.peers()
	if err != nil {
		return "", fmt.Errorf("the machines on the mesh: %w", err)
	}
	var mu sync.Mutex
	var lines []string
	var wg sync.WaitGroup
	hc := c.http(4 * time.Second)
	for _, m := range ms {
		wg.Add(1)
		go func(m machine) {
			defer wg.Done()
			resp, err := hc.Get(c.base(m.Addr) + "/v1/sessions")
			if err != nil {
				return
			}
			defer resp.Body.Close()
			var d struct {
				Sessions []struct {
					Name, State, Harness, Dir string
					Skills                    []agent.Skill
					Responsibilities          []string
				}
			}
			if json.NewDecoder(resp.Body).Decode(&d) != nil {
				return
			}
			mu.Lock()
			for _, s := range d.Sessions {
				line := fmt.Sprintf("%s/%s\t%s, %s, in %s", m.Name, s.Name, s.Harness, s.State, s.Dir)
				// What it is for, as its owner set it (ADR-063).
				if len(s.Skills) > 0 {
					var names []string
					for _, sk := range s.Skills {
						names = append(names, sk.Name)
					}
					line += "; good at: " + strings.Join(names, ", ")
				}
				if len(s.Responsibilities) > 0 {
					line += "; responsible for: " + strings.Join(s.Responsibilities, "; ")
				}
				lines = append(lines, line)
			}
			mu.Unlock()
		}(m)
	}
	wg.Wait()
	sort.Strings(lines)
	if len(lines) == 0 {
		if len(ms) == 1 && ms[0].Addr == agent.LocalAddr {
			return "no sessions on this machine yet (no mesh: this machine only)\n", nil
		}
		return "no agents found on the mesh\n", nil
	}
	return strings.Join(lines, "\n") + "\n", nil
}

func (c a2aClient) rpc(addr netip.Addr, path, method string, params any, long bool) (cliTask, error) {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	timeout := 30 * time.Second
	if long {
		timeout = 11 * time.Minute // the agent holds a blocking send for at most 10
	}
	hc := c.http(timeout)
	resp, err := hc.Post(c.base(addr)+path, "application/json", bytes.NewReader(body))
	if err != nil {
		return cliTask{}, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	var out struct {
		Result struct {
			Task cliTask `json:"task"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return cliTask{}, fmt.Errorf("%s answered %s: %.200s", addr, resp.Status, b)
	}
	if out.Error != nil {
		return cliTask{}, fmt.Errorf("%s: %s (%d)", method, out.Error.Message, out.Error.Code)
	}
	return out.Result.Task, nil
}

// resolve is a machine's overlay address: given as one, or found by name
// among the machines on the mesh, or by a name the resolver knows
// ("proteus.office.mesh").
func (c a2aClient) resolve(name string) (netip.Addr, error) {
	if a, err := netip.ParseAddr(strings.Trim(name, "[]")); err == nil {
		return a, nil
	}
	ms, err := c.peers()
	for _, m := range ms {
		if m.Name == name || name == "localhost" && m == ms[0] {
			return m.Addr, nil
		}
	}
	if ips, lerr := net.LookupIP(name); lerr == nil {
		for _, ip := range ips {
			if a, ok := netip.AddrFromSlice(ip); ok && a.Is6() {
				return a, nil
			}
		}
	}
	if err != nil {
		return netip.Addr{}, fmt.Errorf("no machine %q (and the daemon's socket: %v)", name, err)
	}
	return netip.Addr{}, fmt.Errorf("no machine called %q on the mesh (shrooms-agent a2a list shows them)", name)
}

func newMessageID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return "cli-" + time.Now().UTC().Format("20060102T150405") + "-" + hex.EncodeToString(b)
}

// http is a client with the timeout given, through the cage's socket when
// there is one.
func (c a2aClient) http(timeout time.Duration) *http.Client {
	hc := &http.Client{Timeout: timeout}
	if c.dial != nil {
		hc.Transport = &http.Transport{DialContext: c.dial}
	}
	return hc
}

// newProxiedClient is the client inside a cage: everything through its own
// agent's socket at path.
func newProxiedClient(path string) a2aClient {
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}
	c := a2aClient{sock: path, dial: dial, base: func(a netip.Addr) string {
		return "http://cage/peer/" + a.String()
	}}
	c.peers = func() ([]machine, error) {
		resp, err := c.http(10 * time.Second).Get("http://cage/machines")
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		var ms []agent.Machine
		if err := json.NewDecoder(resp.Body).Decode(&ms); err != nil {
			return nil, err
		}
		out := make([]machine, len(ms))
		for i, m := range ms {
			out[i] = machine{m.Name, m.Addr}
		}
		return out, nil
	}
	return c
}

// flagsFirst moves this command's flags ahead of its words, wherever they
// were written: `a2a send pi5/jimmy "the text" --title "…"` put the title in
// the message, because Go's flags stop at the first word. Only names that
// start with "--" or "-" and are followed by a value move, except the
// booleans named, which take none; after "--" nothing moves.
func flagsFirst(args []string, booleans ...string) []string {
	isBool := func(name string) bool {
		for _, b := range booleans {
			if name == b {
				return true
			}
		}
		return false
	}
	var flags, words []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			words = append(words, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			words = append(words, a)
			continue
		}
		name := strings.TrimLeft(a, "-")
		if strings.Contains(name, "=") || isBool(name) || i+1 >= len(args) {
			flags = append(flags, a)
			continue
		}
		flags = append(flags, a, args[i+1])
		i++
	}
	return append(flags, words...)
}

// schedule is the schedule tool: this session's own routines, through its
// own machine's agent (in a cage, its socket names this session whatever is
// written here).
func (c a2aClient) schedule(a mcpArgs) (string, error) {
	me := os.Getenv("SHROOMS_AGENT_SESSION")
	if me == "" {
		return "", fmt.Errorf("schedule is for a session's own routines, and this is not run by one")
	}
	ms, err := c.peers()
	if err != nil || len(ms) == 0 {
		return "", fmt.Errorf("this machine's agent: %v", err)
	}
	base := c.base(ms[0].Addr) + "/v1/sessions/" + url.PathEscape(me) + "/schedule"
	hc := c.http(30 * time.Second)
	var req *http.Request
	switch a.Action {
	case "list":
		req, _ = http.NewRequest(http.MethodGet, base, nil)
	case "add", "change":
		if a.Action == "change" && a.ID == "" {
			return "", fmt.Errorf("change needs the routine's id (from list)")
		}
		start, err := time.Parse(time.RFC3339, a.Start)
		if err != nil {
			return "", fmt.Errorf("start %q: RFC 3339, e.g. 2026-10-20T08:00:00+02:00", a.Start)
		}
		id := a.ID
		if a.Action == "add" {
			id = ""
		}
		body, _ := json.Marshal(agent.Routine{ID: id, Title: a.Title, Start: start, Freq: a.Freq, Interval: a.Interval,
			Prompt: a.Prompt, Checks: a.Checks, Enabled: a.Enabled})
		req, _ = http.NewRequest(http.MethodPost, base, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	case "remove":
		if a.ID == "" {
			return "", fmt.Errorf("remove needs the routine's id (from list)")
		}
		req, _ = http.NewRequest(http.MethodDelete, base+"/"+url.PathEscape(a.ID), nil)
	default:
		return "", fmt.Errorf("schedule: action is list, add, change or remove")
	}
	// As the session, so a routine it adds is known as its own (ADR-099).
	req.Header.Set(agent.FromSessionHeader, me)
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("schedule: %s: %.300s", resp.Status, b)
	}
	switch a.Action {
	case "list":
		var d struct {
			Routines []agent.CalEvent
			Paused   string
		}
		json.Unmarshal(b, &d)
		var out strings.Builder
		if d.Paused != "" {
			out.WriteString("NOT RUNNING: " + d.Paused + "\n")
		}
		if len(d.Routines) == 0 {
			out.WriteString("no routines yet\n")
		}
		for _, e := range d.Routines {
			every := "once"
			if e.Recur != nil {
				every = fmt.Sprintf("%s every %d", e.Recur.Freq, e.Recur.Interval)
			}
			p, _ := e.Fields["prompt"].(string)
			fmt.Fprintf(&out, "%s\t%s — from %s, %s: %s\n", e.ID, e.Title, e.Start.Format(time.RFC3339), every, p)
		}
		return out.String(), nil
	case "remove":
		return "removed; your owner is told", nil
	}
	var d struct{ ID string }
	json.Unmarshal(b, &d)
	return "set: " + d.ID + "; your owner is told", nil
}

// turnContext is what this session's current turn runs under, from its own
// agent (ADR-096); nothing in a cage, whose proxy fills it in, or when the
// agent does not say.
func (c a2aClient) turnContext() agent.TurnContext {
	me := os.Getenv("SHROOMS_AGENT_SESSION")
	if me == "" || os.Getenv("SHROOMS_AGENT_PROXY") != "" {
		return agent.TurnContext{}
	}
	ms, err := c.peers()
	if err != nil || len(ms) == 0 {
		return agent.TurnContext{}
	}
	resp, err := c.http(5 * time.Second).Get(c.base(ms[0].Addr) + "/v1/sessions/" + url.PathEscape(me) + "/context")
	if err != nil {
		return agent.TurnContext{}
	}
	defer resp.Body.Close()
	var ctx agent.TurnContext
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&ctx) != nil {
		return agent.TurnContext{}
	}
	return ctx
}

// goalPost posts body to path on the machine that keeps goal id
// (MACHINE/SESSION:gID), as this session.
func (c a2aClient) goalPost(id, path string, body any) ([]byte, error) {
	name, local, ok := strings.Cut(id, "/")
	if !ok {
		return nil, fmt.Errorf("%q: a goal is MACHINE/SESSION:ID", id)
	}
	addr, err := c.resolve(name)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, c.base(addr)+"/v1/goals/"+url.PathEscape(local)+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if me := os.Getenv("SHROOMS_AGENT_SESSION"); me != "" {
		req.Header.Set(agent.FromSessionHeader, me)
	}
	resp, err := c.http(30 * time.Second).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("%s: %.300s", resp.Status, out)
	}
	return out, nil
}

// goalUpdate adds a status line to the goal this turn runs under, or, with
// state proposed-done, proposes it done.
func (c a2aClient) goalUpdate(status, state, summary, goal string, waiting bool) (string, error) {
	post := func(op string, body map[string]string) error {
		if os.Getenv("SHROOMS_AGENT_PROXY") != "" {
			// In a cage its proxy knows the turn's goal and where it is kept,
			// and whether a goal named is one this session may report on.
			if goal != "" {
				body["goal"] = goal
			}
			_, err := c.cagePost("/goal/"+op, body)
			return err
		}
		if goal == "" {
			goal = c.turnContext().Goal
		}
		if goal == "" {
			return errors.New("this turn runs under no goal: there is nothing to update (goals are the owner's requests, ADR-096)")
		}
		_, err := c.goalPost(goal, "/"+op, body)
		return err
	}
	if strings.TrimSpace(status) != "" {
		body := map[string]string{"status": status}
		if waiting {
			body["waiting"] = "true"
		}
		if err := post("status", body); err != nil {
			return "", err
		}
	}
	if state != "" {
		if err := post("state", map[string]string{"state": state, "summary": summary}); err != nil {
			return "", err
		}
		return "proposed done; the owner closes it or says what is missing", nil
	}
	return "status added to the goal", nil
}

// cagePost posts to the cage's own proxy.
func (c a2aClient) cagePost(path string, body any) ([]byte, error) {
	b, _ := json.Marshal(body)
	resp, err := c.http(30*time.Second).Post("http://cage"+path, "application/json", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("%s: %.300s", resp.Status, out)
	}
	return out, nil
}

// goalPropose proposes a goal led by this session, for the owner to confirm.
func (c a2aClient) goalPropose(title, why string) (string, error) {
	me := os.Getenv("SHROOMS_AGENT_SESSION")
	if me == "" || strings.TrimSpace(title) == "" {
		return "", errors.New("goal_propose needs a title, from an agent's session")
	}
	var out []byte
	var err error
	if os.Getenv("SHROOMS_AGENT_PROXY") != "" {
		out, err = c.cagePost("/goal/propose", map[string]any{"title": title, "why": why})
	} else {
		ms, perr := c.peers()
		if perr != nil || len(ms) == 0 {
			return "", fmt.Errorf("this machine's agent: %v", perr)
		}
		b, _ := json.Marshal(map[string]any{"session": me, "title": title, "why": why, "proposed": true})
		req, _ := http.NewRequest(http.MethodPost, c.base(ms[0].Addr)+"/v1/goals", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(agent.FromSessionHeader, me)
		resp, derr := c.http(30 * time.Second).Do(req)
		if derr != nil {
			return "", derr
		}
		defer resp.Body.Close()
		out, _ = io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if resp.StatusCode/100 != 2 {
			err = fmt.Errorf("%s: %.300s", resp.Status, out)
		}
	}
	if err != nil {
		return "", err
	}
	var g agent.Goal
	json.Unmarshal(out, &g)
	return "proposed as goal " + g.ID + "; the owner confirms it or not", nil
}
