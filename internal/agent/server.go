package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

// Port is where shrooms-agent listens on each mesh address. Fixed, so a phone
// finds agents by looking for it among the ports peers announce (ADR-026).
const Port = 7387

// Who names the device a request came from, by its source address.
//
// On the mesh the source address is the overlay address, which is derived
// from the device's key — so this is attribution, not a claim the caller
// makes. Unknown addresses get "" and are still served: only members can
// reach the address this listens on at all (docs/agents.md).
type Who func(netip.Addr) string

// Handler serves the agent API.
func Handler(log *slog.Logger, m *Manager, who Who) http.Handler {
	h := &handler{log: log, m: m, who: who}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/sessions", gzipped(h.list))
	mux.HandleFunc("GET /v1/meshes", h.meshList)
	// What the model did, turn by turn, by day, session, the device that asked
	// and model (usage.go); ?since=2006-01-02 limits it.
	// For Prometheus, beside the daemon's own (metrics.go).
	mux.HandleFunc("GET /metrics", h.metrics)
	mux.HandleFunc("GET /v1/usage", gzipped(func(w http.ResponseWriter, r *http.Request) {
		host, _ := os.Hostname()
		// Rows first: reading them is what brings the limits up to date.
		rows := m.Usage(r.URL.Query().Get("since"))
		writeJSON(w, http.StatusOK, map[string]any{"machine": host, "rows": rows, "limits": m.Limits(), "credits": m.Credits()})
	}))
	mux.HandleFunc("GET /v1/harnesses", func(w http.ResponseWriter, r *http.Request) {
		// With whether sessions can be caged here, for "+ session".
		// And whether Claude Code is logged in here, so "+ session" can offer
		// to log it in rather than start a session that cannot answer.
		writeJSON(w, http.StatusOK, map[string]any{"harnesses": m.Harnesses(), "cage": m.Cages.Status(),
			"claude_login": m.ClaudeLogin(r.Context(), false)})
	})
	// AI Gateway as a model upstream (basecampgw.go, ADR-094): over the
	// agent's socket only.
	mux.HandleFunc("GET /v1/llm/basecamp", h.basecampGateway)
	mux.HandleFunc("PUT /v1/llm/basecamp", h.basecampGateway)
	mux.HandleFunc("DELETE /v1/llm/basecamp", h.basecampGateway)
	// Logging this machine's Claude Code in from the apps (login.go, ADR-081).
	mux.HandleFunc("GET /v1/claude/login", h.claudeLogin)
	mux.HandleFunc("POST /v1/claude/login", h.claudeLoginStart)
	mux.HandleFunc("POST /v1/claude/login/{id}/code", h.claudeLoginCode)
	mux.HandleFunc("DELETE /v1/claude/login", h.claudeLoginCancel)
	mux.HandleFunc("POST /v1/sessions", h.create)
	mux.HandleFunc("DELETE /v1/sessions/{name}", h.remove)
	mux.HandleFunc("PATCH /v1/sessions/{name}", h.update)
	// The same, for clients that cannot send PATCH (Android's HttpURLConnection).
	mux.HandleFunc("POST /v1/sessions/{name}/settings", h.update)
	// Its schedule: its own Scala calendar (schedule.go, ADR-064).
	mux.HandleFunc("GET /v1/sessions/{name}/schedule", h.scheduleList)
	// Every session's, for the apps' overview of what runs when (ADR-099).
	mux.HandleFunc("GET /v1/schedule", h.scheduleAll)
	mux.HandleFunc("POST /v1/sessions/{name}/schedule", h.scheduleSet)
	mux.HandleFunc("DELETE /v1/sessions/{name}/schedule/{id}", h.scheduleRemove)
	mux.HandleFunc("POST /v1/sessions/{name}/schedule/{id}/run", h.scheduleRunNow)
	mux.HandleFunc("GET /v1/sessions/{name}/history", gzipped(h.history))
	mux.HandleFunc("GET /v1/sessions/{name}/search", gzipped(h.search))
	mux.HandleFunc("POST /v1/sessions/{name}/files", h.upload)
	// A file from another agent's session, if this one takes them (drop.go).
	mux.HandleFunc("POST /v1/sessions/{name}/drop", h.drop)
	mux.HandleFunc("GET /v1/sessions/{name}/drop", h.dropped)
	// A file put where people read it, and what this agent serves of them
	// when the machine has no file server (publish.go, ADR-079).
	mux.HandleFunc("POST /v1/sessions/{name}/publish", h.publish)
	mux.HandleFunc("GET /files/{path...}", h.published)
	// A sealed session's outbox, sent on by hand (sealedoutbox.go).
	mux.HandleFunc("POST /v1/sessions/{name}/outbox/send", h.outboxSend)
	mux.HandleFunc("DELETE /v1/sessions/{name}/drop", h.removeDropped)
	mux.HandleFunc("POST /v1/sessions/{name}/transcribe", h.transcribe)
	mux.HandleFunc("POST /v1/sessions/{name}/voice", h.voice)
	mux.HandleFunc("POST /v1/sessions/{name}/voice/{id}/retry", h.retryVoice)
	mux.HandleFunc("GET /v1/conversations", gzipped(h.conversations))
	mux.HandleFunc("POST /v1/terminals/{pid}/stop", h.stopTerminal)
	mux.HandleFunc("GET /v1/sessions/{name}/events", h.events)
	mux.HandleFunc("POST /v1/sessions/{name}/messages", h.message)
	mux.HandleFunc("POST /v1/sessions/{name}/prompts/{id}", h.answer)
	mux.HandleFunc("POST /v1/sessions/{name}/interrupt", h.interrupt)
	mux.HandleFunc("POST /v1/sessions/{name}/restart", h.restart)
	mux.HandleFunc("POST /v1/sessions/{name}/new", h.newConversation)
	mux.HandleFunc("POST /v1/sessions/{name}/rename", h.rename)
	mux.HandleFunc("POST /v1/sessions/{name}/cage", h.cage)
	mux.HandleFunc("POST /v1/sessions/{name}/cage/limits", h.cageLimits)
	// A2A (a2a.go): the machine's card, each session's, and JSON-RPC.
	mux.HandleFunc("GET /.well-known/agent-card.json", h.machineCard)
	mux.HandleFunc("GET /a2a/{name}/.well-known/agent-card.json", h.a2aCard)
	mux.HandleFunc("POST /a2a/{name}", h.a2a)
	mux.HandleFunc("POST /a2a", h.a2a)
	// Tasks (tasks.go): the apps' list, and the worker's word on one.
	mux.HandleFunc("GET /v1/tasks", gzipped(h.tasksList))
	mux.HandleFunc("POST /v1/tasks/{id}", h.taskUpdate)
	mux.HandleFunc("GET /v1/goals", h.goalsHandler)
	mux.HandleFunc("POST /v1/goals", h.goalsHandler)
	mux.HandleFunc("GET /v1/goals/{id}", h.goal)
	mux.HandleFunc("POST /v1/goals/{id}/status", h.goalStatus)
	mux.HandleFunc("POST /v1/goals/{id}/state", h.goalState)
	mux.HandleFunc("POST /v1/goals/{id}/tasks", h.goalTask)
	mux.HandleFunc("POST /v1/goals/{id}/archive", h.goalArchive)
	mux.HandleFunc("GET /v1/sessions/{name}/context", h.sessionContext)
	// The asker's acknowledgement, as A2A's AckTask, for apps whose way to an
	// agent is the /v1 API (Basecamp's core forwards nothing else).
	mux.HandleFunc("POST /v1/tasks/{id}/ack", h.taskAck)
	// What the apps do about a task waiting on its asker (asker.go): answer
	// it in the asker's place, remind the asker, or call it off.
	mux.HandleFunc("POST /v1/tasks/{id}/answer", h.taskAnswer)
	mux.HandleFunc("POST /v1/tasks/{id}/nudge", h.taskNudge)
	mux.HandleFunc("POST /v1/tasks/{id}/cancel", h.taskCancel)
	// Only two kinds of caller are served: this machine's user, through the
	// socket, and a device the mesh names. A request from this machine's own
	// mesh address is refused: any local user can make one, so it says
	// nothing about who asks; this machine's user reaches the agent through
	// its socket, as its own tools, its cages' proxy and Foray do (audit F-24,
	// 2026-10-19). So is one from an address no mesh names. It was served
	// every session not kept to a mesh, the default, and a local process can
	// make one: it binds loopback, or the machine's LAN or underlay address,
	// and dials the agent's mesh address from there (auditor, 2026-10-19 and
	// 2026-10-20). Refusing local addresses one at a time missed each next one.
	return Gate(m, who, mux)
}

// Gate refuses every caller but this machine's user, over the socket, and a
// device a mesh names (Handler); for what is served beside the Handler, such
// as the agent's /v1/peers (auditor, 2026-10-20).
func Gate(m *Manager, who Who, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !overSocket(r) {
			host, _, err := net.SplitHostPort(r.RemoteAddr)
			a, perr := netip.ParseAddr(host)
			switch {
			case err != nil || perr != nil:
				fail(w, http.StatusForbidden, errors.New("a caller with no address"))
				return
			case m.isSelf(a.Unmap()) || a.Unmap().IsLoopback() && (who == nil || who(a.Unmap()) == ""):
				fail(w, http.StatusForbidden, errors.New("a request from this machine: on this machine, use the agent's socket ("+SocketPath()+")"))
				return
			case who == nil || who(a.Unmap()) == "":
				fail(w, http.StatusForbidden, errors.New("a caller that is not a device on this machine's meshes"))
				return
			}
		}
		h.ServeHTTP(w, r)
	})
}

type handler struct {
	log *slog.Logger
	m   *Manager
	who Who
}

func (h *handler) caller(r *http.Request) string {
	if overSocket(r) {
		// This machine's own user (ADR-056): named as the machine, so a
		// session's claim beside it is kept and the board can link it.
		return h.m.selfName()
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return ""
	}
	a, err := netip.ParseAddr(host)
	if err != nil || h.who == nil {
		return ""
	}
	return h.who(a.Unmap())
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func (h *handler) session(w http.ResponseWriter, r *http.Request) (*Session, bool) {
	s, ok := h.get(r, r.PathValue("name"))
	if !ok {
		fail(w, http.StatusNotFound, fmt.Errorf("no session called %q", r.PathValue("name")))
	}
	return s, ok
}

func (h *handler) list(w http.ResponseWriter, r *http.Request) {
	// With where the subscription stands, so an app shows it at a glance
	// without asking for usage (Limits).
	// Only the sessions there for the mesh the request came from (meshes.go).
	var list []Info
	for _, in := range h.m.List() {
		if h.visible(r, in.Name) {
			list = append(list, in)
		}
	}
	if n, err := strconv.Atoi(r.URL.Query().Get("tail")); err == nil && n > 0 {
		for i := range list {
			if s, ok := h.m.Get(list[i].Name); ok {
				list[i].Tail = s.Tail(n)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": list, "limits": h.m.Limits(), "credits": h.m.Credits(),
		"machine": h.m.selfName()})
}

func (h *handler) create(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        string `json:"name"`
		Dir         string `json:"dir"`
		AutoApprove *bool  `json:"auto_approve"`
		// Resume names an existing conversation to continue — one started in
		// a terminal, say (GET /v1/conversations).
		Resume string `json:"resume"`
		// Harness runs it: "claude" (the default), "pi", … (GET /v1/harnesses).
		Harness string `json:"harness"`
		// KeepRunning: never stopped as idle, and started again if it ends.
		KeepRunning *bool `json:"keep_running"`
		// Cage runs it in a container of its own (cage.go): {} for the
		// machine's image, {"image": …} for another.
		Cage *Cage `json:"cage"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	var in Info
	var err error
	switch {
	case req.Resume != "":
		in, err = h.m.AdoptCaged(req.Name, req.Dir, req.Resume, req.Harness, req.Cage)
	default:
		in, err = h.m.CreateCaged(req.Name, req.Dir, req.Harness, req.Cage)
	}
	if err == nil && req.AutoApprove != nil {
		if s, ok := h.m.Get(in.Name); ok {
			err = s.SetAutoApprove(*req.AutoApprove, h.caller(r))
			in = s.Info()
		}
	}
	if err == nil && req.KeepRunning != nil {
		if s, ok := h.m.Get(in.Name); ok {
			err = s.SetKeepRunning(*req.KeepRunning, h.caller(r))
			in = s.Info()
		}
	}
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	h.log.Info("session created", "session", in.Name, "dir", in.Dir, "by", h.caller(r))
	writeJSON(w, http.StatusCreated, in)
}

func (h *handler) remove(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.session(w, r); !ok {
		return
	}
	if err := h.m.Remove(r.PathValue("name")); err != nil {
		fail(w, http.StatusNotFound, err)
		return
	}
	h.log.Info("session removed", "session", r.PathValue("name"), "by", h.caller(r))
	w.WriteHeader(http.StatusNoContent)
}

// update changes a session's settings: for now, whether it asks.
func (h *handler) update(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	var req struct {
		AutoApprove *bool `json:"auto_approve"`
		Starred     *bool `json:"starred"`
		KeepRunning *bool `json:"keep_running"`
		AcceptCaged *bool `json:"accept_caged"`
		// Who it takes files from, the whole list (drop.go).
		AcceptFilesFrom *[]string `json:"accept_files_from"`
		// The meshes it is there for, the whole list; empty is all (meshes.go).
		Meshes *[]string `json:"meshes"`
		// A refused sender's request, set aside without allowing it.
		IgnoreFileRequest *string `json:"ignore_file_request"`
		// AcceptCagedFrom replaces the caged agents the session takes tasks
		// from; DeclineTasksFrom rejects the tasks held from one (ADR-070).
		AcceptCagedFrom  *[]string `json:"accept_caged_from"`
		DeclineTasksFrom *string   `json:"decline_tasks_from"`
		// The model it runs on; "" for its harness's default (SetModel).
		Model *string `json:"model"`
		// What it is for (ADR-063): its skills, and what it may do without asking.
		Skills           *[]Skill  `json:"skills"`
		Responsibilities *[]string `json:"responsibilities"`
		// Whether other agents may start it fresh (ADR-072).
		FreshByAgents *bool `json:"fresh_by_agents"`
		// What a message sent while it works does: steer or queue (ADR-097).
		WhileWorking *string `json:"while_working"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	// Not from a cage (ADR-044): a caged agent does not choose who it
	// takes work from on the owner's behalf. Its proxy forwards none of
	// this, and the header says so for anyone who asks the way around.
	if r.Header.Get(cagedHeader) != "" {
		fail(w, http.StatusForbidden, errors.New("a caged agent cannot change a session's settings"))
		return
	}
	if req.Meshes != nil {
		if err := s.SetMeshes(*req.Meshes, h.m.meshes(), h.caller(r)); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		h.log.Info("meshes changed", "session", s.Name(), "meshes", *req.Meshes, "by", h.caller(r))
	}
	if req.Skills != nil || req.Responsibilities != nil {
		if err := s.SetRoles(req.Skills, req.Responsibilities, h.caller(r)); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		h.log.Info("roles set", "session", s.Name(), "by", h.caller(r))
	}
	if req.FreshByAgents != nil {
		if err := s.SetFreshByAgents(*req.FreshByAgents, h.caller(r)); err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
		h.log.Info("fresh by agents", "session", s.Name(), "on", *req.FreshByAgents, "by", h.caller(r))
	}
	if req.WhileWorking != nil {
		if err := s.SetWhileWorking(*req.WhileWorking, h.caller(r)); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		h.log.Info("while working", "session", s.Name(), "how", *req.WhileWorking, "by", h.caller(r))
	}
	if req.Model != nil {
		if err := s.SetModel(*req.Model, h.caller(r)); err != nil {
			fail(w, http.StatusConflict, err)
			return
		}
		h.log.Info("model changed", "session", s.Name(), "model", *req.Model, "by", h.caller(r))
	}
	if req.IgnoreFileRequest != nil {
		s.IgnoreFileAsk(*req.IgnoreFileRequest)
	}
	if req.AcceptFilesFrom != nil {
		if err := s.SetAcceptFiles(*req.AcceptFilesFrom, h.caller(r)); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		h.log.Info("files accepted from", "session", s.Name(), "from", *req.AcceptFilesFrom, "by", h.caller(r))
	}
	if req.AcceptCaged != nil {
		if err := s.SetAcceptCaged(*req.AcceptCaged, h.caller(r)); err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
		if *req.AcceptCaged {
			h.m.releaseCaged(s)
		}
	}
	if req.DeclineTasksFrom != nil {
		n := h.m.DeclineCaged(s, *req.DeclineTasksFrom, h.caller(r))
		h.log.Info("caged tasks declined", "session", s.Name(), "from", *req.DeclineTasksFrom, "tasks", n, "by", h.caller(r))
	}
	if req.AcceptCagedFrom != nil {
		if err := s.SetAcceptCagedFrom(*req.AcceptCagedFrom, h.caller(r)); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		h.log.Info("caged agents accepted", "session", s.Name(), "from", *req.AcceptCagedFrom, "by", h.caller(r))
	}
	if req.AutoApprove != nil {
		if err := s.SetAutoApprove(*req.AutoApprove, h.caller(r)); err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
		h.log.Info("auto-approve changed", "session", s.Name(), "on", *req.AutoApprove, "by", h.caller(r))
	}
	if req.Starred != nil {
		if err := s.SetStarred(*req.Starred); err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
	}
	if req.KeepRunning != nil {
		if err := s.SetKeepRunning(*req.KeepRunning, h.caller(r)); err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
		h.log.Info("keep running changed", "session", s.Name(), "on", *req.KeepRunning, "by", h.caller(r))
	}
	writeJSON(w, http.StatusOK, s.Info())
}

// MaxUpload bounds one uploaded file: photos, screenshots, logs and PDFs, not
// disk images.
const MaxUpload = 50 << 20

// upload keeps a file sent from a device on this machine, for the session to
// read: ?name=<original name>, the bytes as the body. Returns {"path"}, which
// the device puts in its next message — Claude Code reads images, PDFs and
// text from a path like any other file.
func (h *handler) upload(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	path, err := s.Upload(r.URL.Query().Get("name"), http.MaxBytesReader(w, r.Body, MaxUpload))
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	h.log.Info("file received", "session", s.Name(), "path", path, "by", h.caller(r))
	writeJSON(w, http.StatusCreated, map[string]string{"path": path})
}

// readAway reads an upload this handler is refusing or does not need, up to
// MaxUpload, so its sender is answered. net/http reads on past an unread body
// only so far, then closes the connection under the sender, who is still
// writing: the apps saw "Connection reset by peer" for a voice note sent to a
// machine without speech-to-text, and for one sent twice, instead of the
// answer (bosgame-ab27, 2026-12-17).
func readAway(r *http.Request) {
	io.Copy(io.Discard, io.LimitReader(r.Body, MaxUpload))
}

// transcribe keeps a voice note like any other file and returns its text,
// transcribed on this machine: ?name=<file name>&lang=<code or auto>. The
// phone puts the text in the message box, to be read and corrected first.
func (h *handler) transcribe(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	if h.m.STT == nil {
		readAway(r)
		fail(w, http.StatusNotImplemented, fmt.Errorf("no speech-to-text on this machine: see shrooms-agent --help (-stt-model)"))
		return
	}
	path, err := s.Upload(r.URL.Query().Get("name"), http.MaxBytesReader(w, r.Body, MaxUpload))
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	start := time.Now()
	text, err := h.m.STT.Transcribe(r.Context(), path, r.URL.Query().Get("lang"))
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	h.log.Info("voice note transcribed", "session", s.Name(), "took", time.Since(start).Round(time.Millisecond),
		"words", len(strings.Fields(text)), "by", h.caller(r))
	writeJSON(w, http.StatusOK, map[string]string{"path": path, "text": text})
}

// conversations lists this machine's Claude Code conversations, newest first,
// with any terminal claude open in the same directory: ?limit=N (default 30).
func (h *handler) conversations(w http.ResponseWriter, r *http.Request) {
	limit := 30
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = min(n, 200)
		}
	}
	cs, err := h.m.Conversations(limit)
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"conversations": cs})
}

// stopTerminal ends a terminal's claude so a session can take its conversation
// over. Only processes Terminals reports: Claude Code run by this user, by hand.
func (h *handler) stopTerminal(w http.ResponseWriter, r *http.Request) {
	pid, err := strconv.Atoi(r.PathValue("pid"))
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	if err := StopTerminal(pid); err != nil {
		fail(w, http.StatusNotFound, err)
		return
	}
	h.log.Info("terminal claude stopped", "pid", pid, "by", h.caller(r))
	w.WriteHeader(http.StatusNoContent)
}

// history is the conversation before this agent's own events, from Claude
// Code's transcript: ?before=<RFC 3339>&limit=N (default 30, at most 200).
func (h *handler) history(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	limit := 30
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			fail(w, http.StatusBadRequest, fmt.Errorf("limit: %q", v))
			return
		}
		limit = min(n, 200)
	}
	var before time.Time
	if v := r.URL.Query().Get("before"); v != "" {
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			fail(w, http.StatusBadRequest, fmt.Errorf("before: %w", err))
			return
		}
		before = t
	}
	said, err := s.History(before, limit)
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	if said == nil {
		said = []Said{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"history": said})
}

func (h *handler) search(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			fail(w, http.StatusBadRequest, fmt.Errorf("limit: %q", v))
			return
		}
		limit = min(n, 200)
	}
	found, err := s.Search(r.URL.Query().Get("q"), limit)
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	if found == nil {
		found = []Found{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"found": found})
}

func (h *handler) message(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	// ID, from the device's outbox, makes sending again harmless: one
	// already taken answers 200 {"duplicate":true} and is not sent twice.
	var req struct{ Text, ID, Goal, Parent string }
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	// "Goal: …" from the owner is a goal (ADR-096), from any app; from an
	// agent's session it is only words.
	if rest, ok := goalPrefix(req.Text); ok {
		if sender, _ := h.sender(r); sender == "" {
			s.mu.Lock()
			dup := s.seen(req.ID)
			s.mu.Unlock()
			if dup {
				writeJSON(w, http.StatusOK, map[string]bool{"duplicate": true})
				return
			}
			g, err := h.m.NewGoal(s, "", rest, "", h.caller(r), req.ID, false)
			if err != nil {
				fail(w, http.StatusConflict, err)
				return
			}
			writeJSON(w, http.StatusAccepted, map[string]any{"goal": g})
			return
		}
	}
	// A note about a task this session asked runs under the goal that task
	// served (ADR-096): said by the worker's agent, or, from an older one,
	// found among the tasks this machine's goals recorded. Under the goal the
	// session leads now, a reply to an earlier goal's task was reported to the
	// wrong goal (bosgame-ab27/bosgame, 2026-12-17).
	h.m.goalTaskEnded(req.Text)
	if link := h.m.noteGoal(s, req.Text, linkFrom(map[string]any{"shrooms/goal": req.Goal, "shrooms/parent": req.Parent})); link.Goal != "" {
		s.mu.Lock()
		dup := s.seen(req.ID)
		s.mu.Unlock()
		if dup {
			writeJSON(w, http.StatusOK, map[string]bool{"duplicate": true})
			return
		}
		if err := s.SendTurn(req.Text, h.caller(r), req.ID, link.Goal, link.Parent); err != nil {
			fail(w, http.StatusConflict, err)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}
	dup, err := s.SendID(req.Text, h.caller(r), req.ID)
	if err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	if dup {
		writeJSON(w, http.StatusOK, map[string]bool{"duplicate": true})
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// retryVoice transcribes a failed voice note again, from its kept recording.
func (h *handler) retryVoice(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	if h.m.STT == nil {
		fail(w, http.StatusNotImplemented, fmt.Errorf("no speech-to-text on this machine"))
		return
	}
	if err := s.RetryVoice(r.PathValue("id"), h.caller(r), h.m.STT); err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// voice takes a voice note as a turn: ?name=<file name>&id=<the device's id>,
// the audio as the body. It is kept like any upload and answered at once
// (202, {"path"}); the transcription and the turn follow in the background
// (Session.Voice). The same id again answers 200 {"duplicate":true}.
func (h *handler) voice(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	if h.m.STT == nil {
		readAway(r)
		fail(w, http.StatusNotImplemented, fmt.Errorf("no speech-to-text on this machine: see shrooms-agent --help (-stt-model)"))
		return
	}
	id := r.URL.Query().Get("id")
	s.mu.Lock()
	dup := s.seen(id)
	s.mu.Unlock()
	if dup {
		readAway(r)
		writeJSON(w, http.StatusOK, map[string]bool{"duplicate": true})
		return
	}
	path, err := s.Upload(r.URL.Query().Get("name"), http.MaxBytesReader(w, r.Body, MaxUpload))
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	if s.Voice(path, h.caller(r), id, h.m.STT) {
		os.Remove(path) // the same note arrived twice at once
		writeJSON(w, http.StatusOK, map[string]bool{"duplicate": true})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"path": path})
}

func (h *handler) answer(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	var req struct {
		Allow   bool              `json:"allow"`
		Message string            `json:"message"`
		Answers map[string]string `json:"answers"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	if err := s.Answer(r.PathValue("id"), req.Allow, req.Message, req.Answers, h.caller(r)); err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) interrupt(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	if err := s.Interrupt(h.caller(r)); err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	// The owner stopped it: its tasks are not to be pushed on behind their
	// back, until someone writes to the session again.
	h.m.pauseTasks(s.Name())
	h.m.pauseGoals(s.Name())
	w.WriteHeader(http.StatusAccepted)
}

func (h *handler) rename(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.session(w, r); !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	in, err := h.m.Rename(r.PathValue("name"), strings.TrimSpace(req.Name), h.caller(r))
	if err != nil {
		code := http.StatusConflict
		if _, ok := h.m.Get(r.PathValue("name")); !ok {
			code = http.StatusNotFound
		}
		fail(w, code, err)
		return
	}
	h.log.Info("session renamed", "from", r.PathValue("name"), "to", in.Name, "by", h.caller(r))
	writeJSON(w, http.StatusOK, in)
}

// newConversation starts a session fresh (ADR-072), the owner's way. Not
// from a cage: a caged agent asks with a task marked shrooms/fresh, which
// the session's owner must have allowed.
func (h *handler) newConversation(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	if r.Header.Get(cagedHeader) != "" {
		fail(w, http.StatusForbidden, errors.New("a caged agent cannot start a session fresh; send a task marked fresh, if its owner allows that"))
		return
	}
	archived, err := h.m.NewConversation(s, h.caller(r))
	if err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	h.log.Info("new conversation", "session", s.Name(), "by", h.caller(r), "archived", archived)
	writeJSON(w, http.StatusOK, map[string]any{"session": s.Info(), "archived": archived})
}

func (h *handler) restart(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	if err := s.Restart(h.caller(r)); err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// events is the session's history after ?after=N, then everything that
// follows, as server-sent events: one `data:` line of JSON per event, with
// the sequence number as its id. A comment is sent every 20 seconds so a
// phone on mobile data notices a dead connection.
func (h *handler) events(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	after := uint64(0)
	if v := r.URL.Query().Get("after"); v != "" {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			fail(w, http.StatusBadRequest, fmt.Errorf("after: %w", err))
			return
		}
		after = n
	}
	// The standard reconnect header wins over the query: it is what an SSE
	// client sends on its own after a drop.
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		if n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64); err == nil {
			after = n
		}
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		fail(w, http.StatusInternalServerError, fmt.Errorf("streaming unsupported"))
		return
	}
	backlog, ch := s.Since(after)
	defer s.Unsubscribe(ch)
	// ?tail=N on a first connection: only the last N events of the backlog.
	// A long session holds thousands — this conversation passed 1,500 in a
	// day, much of it tool output — and a client that replays them all
	// scrolls through its own history for seconds (the phone) or receives
	// megabytes in one message (Basecamp). The client says what it skipped
	// and can ask for everything. A reconnect (after > 0) is never trimmed:
	// it is catching up, and must not lose anything.
	if v := r.URL.Query().Get("tail"); v != "" && after == 0 {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && len(backlog) > n {
			backlog = backlog[len(backlog)-n:]
		}
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	send := func(e Event) error {
		b, _ := json.Marshal(e)
		_, err := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", e.Seq, b)
		return err
	}
	last := after
	for _, e := range backlog {
		if err := send(e); err != nil {
			return
		}
		last = e.Seq
	}
	flusher.Flush()

	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case e, open := <-ch:
			if !open {
				// Fell behind: end the stream; the client reconnects with
				// Last-Event-ID and loses nothing.
				return
			}
			if e.Kind == "partial" {
				// Live only and unnumbered: no id, so a reconnect does not
				// resume from it.
				b, _ := json.Marshal(e)
				if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
					return
				}
				flusher.Flush()
				continue
			}
			if e.Seq <= last {
				continue // already in the backlog
			}
			if err := send(e); err != nil {
				return
			}
			last = e.Seq
			flusher.Flush()
		case <-tick.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// cage moves a session into a cage, changes it, or takes it out:
// {"cage": {image?, nix?, github?}} or {"cage": null}.
// cageLimits sets a caged session's memory and CPUs, without making its cage
// again: {"memory":"16g","cpus":"8"}, "" for the machine's.
func (h *handler) cageLimits(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Memory string `json:"memory"`
		CPUs   string `json:"cpus"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	// Not from a cage: a caged agent does not give itself more of the machine.
	if r.Header.Get(cagedHeader) != "" {
		fail(w, http.StatusForbidden, errors.New("a caged agent cannot change a cage's limits"))
		return
	}
	if _, ok := h.session(w, r); !ok {
		return
	}
	in, err := h.m.SetCageLimits(r.PathValue("name"), req.Memory, req.CPUs, h.caller(r))
	if err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	h.log.Info("cage limits changed", "session", in.Name, "memory", req.Memory, "cpus", req.CPUs, "by", h.caller(r))
	writeJSON(w, http.StatusOK, in)
}

func (h *handler) cage(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Cage *Cage `json:"cage"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	if _, ok := h.session(w, r); !ok {
		return
	}
	in, err := h.m.SetCage(r.PathValue("name"), req.Cage, h.caller(r))
	if err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, in)
}

func (h *handler) scheduleList(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	evs, paused, err := h.m.ScheduleList(s)
	if err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"routines": evs, "paused": paused})
}

// scheduleAll is every session's routines that the asker may see, with the
// machine's name: one call per machine for the overview.
func (h *handler) scheduleAll(w http.ResponseWriter, r *http.Request) {
	type sessionRoutines struct {
		Session  string        `json:"session"`
		Routines []RoutineView `json:"routines"`
		Paused   string        `json:"paused,omitempty"`
	}
	out := []sessionRoutines{}
	for _, in := range h.m.List() {
		if !h.visible(r, in.Name) {
			continue
		}
		s, ok := h.m.Get(in.Name)
		if !ok {
			continue
		}
		evs, paused, err := h.m.ScheduleList(s)
		if err != nil || len(evs) == 0 {
			continue
		}
		out = append(out, sessionRoutines{Session: in.Name, Routines: evs, Paused: paused})
	}
	writeJSON(w, http.StatusOK, map[string]any{"machine": h.m.selfName(), "sessions": out})
}

func (h *handler) scheduleSet(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	var rt Routine
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&rt); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	// The session's own schedule tool says so, and a cage's proxy says so for
	// it; the apps do not (ADR-099).
	bySession := r.Header.Get(FromSessionHeader) == s.Name() || r.Header.Get(cagedHeader) != ""
	id, err := h.m.ScheduleSet(s, rt, bySession)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	h.log.Info("routine set", "session", s.Name(), "routine", rt.Title, "by", h.caller(r))
	writeJSON(w, http.StatusOK, map[string]string{"id": id})
}

// scheduleRunNow is the owner's "run now": the routine runs at once, woken
// whatever its checks print (ADR-099).
func (h *handler) scheduleRunNow(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	rec, err := h.m.ScheduleRunNow(s, r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	h.log.Info("routine run now", "session", s.Name(), "id", r.PathValue("id"), "by", h.caller(r), "result", rec.Result)
	writeJSON(w, http.StatusOK, rec)
}

func (h *handler) scheduleRemove(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	if err := h.m.ScheduleRemove(s, r.PathValue("id")); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	h.log.Info("routine removed", "session", s.Name(), "id", r.PathValue("id"), "by", h.caller(r))
	w.WriteHeader(http.StatusNoContent)
}
