package agent

// Goals (ADR-096): a request of the owner's, kept as an object, with every
// task it leads to linked to it. A goal lives with its lead session's agent,
// in goals.json; tasks anywhere on the mesh carry its id (shrooms/goal) and
// the task or goal they were asked from (shrooms/parent), set by the agents,
// so the tree builds itself without the sessions remembering anything.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Goal states. Waiting on the owner is not one: the apps work it out from
// what is under the goal (permission prompts, held tasks, questions).
const (
	GoalProposed     = "proposed"      // an agent's suggestion, until the owner confirms it
	GoalWorking      = "working"       //
	GoalProposedDone = "proposed-done" // the lead says it is done; the owner decides
	GoalDone         = "done"          //
)

// Goal is one request and its progress.
type Goal struct {
	ID      string `json:"id"` // MACHINE/SESSION:gID, as task ids are named
	Session string `json:"session"`
	Title   string `json:"title"`
	State   string `json:"state"`
	Why     string `json:"why,omitempty"`     // a proposed goal's reason
	Brief   string `json:"brief,omitempty"`   // what the owner asked, whole: the title is short
	Summary string `json:"summary,omitempty"` // with proposed-done and done
	// Archived is a done goal put away by the owner: kept, not shown among
	// the others. Goals are never deleted by the agent.
	Archived bool       `json:"archived,omitempty"`
	By       string     `json:"by,omitempty"` // who made it
	Created  time.Time  `json:"created"`
	Updated  time.Time  `json:"updated"`
	Log      []GoalLine `json:"log,omitempty"`
	// Tasks are the tasks asked under it, as their askers recorded them: the
	// tree, even where a receiver's agent is too old to keep shrooms/goal on
	// the task (2026-12-17: the first real goal fanned out to four machines
	// and showed none of their tasks).
	Tasks []GoalTask `json:"tasks,omitempty"`
	// Waiting is what the lead said it cannot go on without from the owner
	// (goal_update with waiting): reminders stop until someone writes to
	// the session after WaitingAt.
	Waiting   string    `json:"waiting,omitempty"`
	WaitingAt time.Time `json:"waiting_at,omitzero"`
	// The reminders (supervise.go): how many since the lead last moved it
	// on, when the last was sent, and that they ran out. Paused while the
	// owner has stopped the session.
	Nudges    int       `json:"nudges,omitempty"`
	LastNudge time.Time `json:"last_nudge,omitzero"`
	Stalled   bool      `json:"stalled,omitempty"`
	Paused    time.Time `json:"paused,omitzero"`
}

// GoalTask is one task asked under a goal: MACHINE/SESSION:ID, and the task
// or goal it was asked from.
type GoalTask struct {
	Ref    string    `json:"ref"`
	Parent string    `json:"parent,omitempty"`
	By     string    `json:"by,omitempty"`
	At     time.Time `json:"at"`
	// Ended: the note that it finished reached its asker here. Its lead is
	// not reminded while a task it asked is still out.
	Ended bool `json:"ended,omitempty"`
}

// GoalLine is a status line, newest last.
type GoalLine struct {
	At   time.Time `json:"at"`
	By   string    `json:"by"`
	Text string    `json:"text"`
}

// open is a goal still being worked or waiting to be.
func (g *Goal) open() bool { return g.State != GoalDone }

// maxGoalLog bounds a goal's log: status lines, not a transcript.
const maxGoalLog = 200

type goalStore struct {
	mu    sync.Mutex
	path  string
	goals map[string]*Goal
}

func openGoalStore(dir string) (*goalStore, error) {
	st := &goalStore{path: filepath.Join(dir, "goals.json"), goals: map[string]*Goal{}}
	b, err := os.ReadFile(st.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		var gs []*Goal
		if err := json.Unmarshal(b, &gs); err != nil {
			return nil, fmt.Errorf("%s: %w", st.path, err)
		}
		for _, g := range gs {
			st.goals[g.ID] = g
		}
	}
	return st, nil
}

// save writes the store. Called with st.mu held. Nothing is dropped: a
// finished goal is the record of what was asked and what came of it, and the
// owner archives what they no longer want to see (2026-12-17; it was dropped
// 30 days after it was done).
func (st *goalStore) save() error {
	var gs []*Goal
	for _, g := range st.goals {
		gs = append(gs, g)
	}
	sort.Slice(gs, func(i, j int) bool { return gs[i].Created.Before(gs[j].Created) })
	b, err := json.MarshalIndent(gs, "", "  ")
	if err != nil {
		return err
	}
	tmp := st.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, st.path)
}

func (st *goalStore) get(id string) (Goal, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	g, ok := st.goals[id]
	if !ok {
		return Goal{}, false
	}
	return copyGoal(g), true
}

func copyGoal(g *Goal) Goal {
	out := *g
	out.Log = append([]GoalLine(nil), g.Log...)
	out.Tasks = append([]GoalTask(nil), g.Tasks...)
	return out
}

// maxGoalTasks bounds the tasks a goal records.
const maxGoalTasks = 500

// GoalTaskAsked records a task asked under a goal, once.
func (m *Manager) GoalTaskAsked(id, ref, parent, by string) (Goal, error) {
	ok := func(s string) bool {
		return len(s) <= 200 && strings.Contains(s, "/") && strings.Contains(s, ":") && !strings.ContainsAny(s, " \n\t")
	}
	if !ok(ref) || (parent != "" && !ok(parent)) {
		return Goal{}, errors.New("a task is MACHINE/SESSION:ID, and so is its parent")
	}
	return m.goals.change(m.goalKey(id), func(g *Goal) error {
		for _, t := range g.Tasks {
			if t.Ref == ref {
				return nil
			}
		}
		if len(g.Tasks) >= maxGoalTasks {
			return errors.New("goal " + g.ID + " has as many tasks as it keeps")
		}
		g.Tasks = append(g.Tasks, GoalTask{Ref: ref, Parent: parent, By: by, At: time.Now()})
		return nil
	})
}

func (st *goalStore) change(id string, f func(*Goal) error) (Goal, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	g, ok := st.goals[id]
	if !ok {
		return Goal{}, fmt.Errorf("no goal %s", id)
	}
	if err := f(g); err != nil {
		return copyGoal(g), err
	}
	g.Updated = time.Now()
	return copyGoal(g), st.save()
}

// list is the goals, newest first.
func (st *goalStore) list() []Goal {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]Goal, 0, len(st.goals))
	for _, g := range st.goals {
		out = append(out, copyGoal(g))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out
}

// globalID is a local id (SESSION:ID) as the mesh names it.
func (m *Manager) globalID(local string) string {
	self, _, _ := strings.Cut(m.selfName(), ".")
	if self == "" {
		return local
	}
	return self + "/" + local
}

func newGoalID(session string) string {
	b := make([]byte, 4)
	rand.Read(b)
	return session + ":g" + time.Now().UTC().Format("20060102T150405") + "-" + hex.EncodeToString(b)
}

// goalKey is a goal's id as goals.json keys it: the global id, whatever
// shape the caller gave ("MACHINE/SESSION:gID" or this machine's
// "SESSION:gID").
func (m *Manager) goalKey(id string) string {
	if strings.Contains(id, "/") {
		return id
	}
	return m.globalID(id)
}

// NewGoal makes a goal led by s and starts it: text is its first turn, sent
// as by, with the device's message id (msgID) when it came from an outbox. A
// proposed goal (an agent's) is kept and nothing is sent: the owner confirms
// it first. Without text the goal is made of the work already going: the
// turn running now, if it runs under no goal, is taken under this one, so
// what it asks from here on is linked (a goal marked after the fact).
func (m *Manager) NewGoal(s *Session, title, text, why, by, msgID string, proposed bool) (Goal, error) {
	g, err := m.storeGoal(s.Name(), title, text, why, by, proposed)
	if err != nil {
		return Goal{}, err
	}
	s.mu.Lock()
	s.record("goal", by, map[string]string{"id": g.ID, "title": g.Title, "state": g.State})
	s.mu.Unlock()
	if !proposed {
		s.leadGoal(g.ID)
		if strings.TrimSpace(text) != "" {
			if err := s.SendTurn(goalHeader(*g)+text, by, msgID, g.ID, g.ID); err != nil {
				return copyGoal(g), err
			}
		} else {
			s.mu.Lock()
			if s.turn.Goal == "" {
				s.turn = TurnContext{Goal: g.ID, Parent: g.ID}
			}
			s.mu.Unlock()
		}
	}
	return copyGoal(g), nil
}

// storeGoal keeps a new goal led by session, and nothing else: no turn, no
// event. A voice note's goal is made this way while the session is locked
// for its queue.
func (m *Manager) storeGoal(session, title, text, why, by string, proposed bool) (*Goal, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		title = titleFrom(text)
	}
	if title == "" {
		return nil, errors.New("a goal needs a title or a first message")
	}
	if r := []rune(title); len(r) > 200 {
		title = string(r[:200])
	}
	now := time.Now()
	brief := strings.TrimSpace(text)
	if r := []rune(brief); len(r) > 4000 {
		brief = string(r[:4000]) + "…"
	}
	g := &Goal{ID: m.globalID(newGoalID(session)), Session: session, Title: title, State: GoalWorking,
		Why: strings.TrimSpace(why), Brief: brief, By: by, Created: now, Updated: now}
	if proposed {
		g.State = GoalProposed
	}
	m.goals.mu.Lock()
	m.goals.goals[g.ID] = g
	err := m.goals.save()
	m.goals.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return g, nil
}

// spokenGoal is goalPrefix for a voice note: "Goal" said first comes out of
// speech-to-text as "Goal," or "Goal." as often as "Goal:", so any of them
// (the owner, 2026-12-17: "when I use a voice note, will it also work?").
// "Goals are…" or "Goal is…" are only words.
var spokenGoalRe = regexp.MustCompile(`(?is)^\s*goal\s*[:,.;!—–-]\s*(.+)$`)

func spokenGoal(text string) (string, bool) {
	m := spokenGoalRe.FindStringSubmatch(text)
	if m == nil || strings.TrimSpace(m[1]) == "" {
		return "", false
	}
	rest := strings.TrimSpace(m[1])
	// "Goal. Ask …": the sentence after it starts the request; up-case its
	// first letter when the transcript left it small after a comma.
	if r := []rune(rest); len(r) > 0 {
		r[0] = []rune(strings.ToUpper(string(r[0])))[0]
		rest = string(r)
	}
	return rest, true
}

// noteRef is the task a note about one names: "[shrooms task REF …]".
var noteRef = regexp.MustCompile(`^\[shrooms task ([^\s\]]+) `)

// noteGoal is the goal a message to s about one of its tasks runs under: as
// the worker's agent said it, else the goal that recorded the task when s
// asked it. Nothing for any other message.
func (m *Manager) noteGoal(s *Session, text string, said TurnContext) TurnContext {
	mm := noteRef.FindStringSubmatch(text)
	if mm == nil {
		return TurnContext{}
	}
	ref := mm[1]
	var recorded TurnContext
	for _, g := range m.goals.list() {
		for _, t := range g.Tasks {
			if t.Ref == ref {
				recorded = TurnContext{Goal: g.ID, Parent: t.Parent}
			}
		}
	}
	if said.Goal != "" {
		if said.Parent == "" || said.Parent == ref {
			said.Parent = recorded.Parent
		}
		if said.Parent == "" {
			said.Parent = said.Goal
		}
		return said
	}
	if recorded.Parent == "" {
		recorded.Parent = recorded.Goal
	}
	return recorded
}

// goalPrefix is how the owner says a message is a goal without the apps'
// button: "Goal: …" at its start, whatever the case. The owner wrote exactly
// that to a session on 2026-12-17 and expected a goal.
func goalPrefix(text string) (string, bool) {
	t := strings.TrimSpace(text)
	if len(t) < 5 || !strings.EqualFold(t[:5], "goal:") {
		return "", false
	}
	rest := strings.TrimSpace(t[5:])
	return rest, rest != ""
}

// titleFrom is a goal's title from its first message: the first line, or,
// when that is a paragraph, its first sentence. The first goal made from the
// apps was titled with all 200 characters of a one-paragraph request
// (2026-12-17).
func titleFrom(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = strings.TrimSpace(line)
	for i, r := range line {
		if (r == '.' || r == '?' || r == '!') && i+1 < len(line) && line[i+1] == ' ' && i >= 10 {
			line = line[:i+1]
			break
		}
	}
	// Short enough to read at a glance in a list (ui-ux's review: 60).
	if r := []rune(line); len(r) > 60 {
		cut := string(r[:60])
		if sp := strings.LastIndex(cut, " "); sp > 30 {
			cut = cut[:sp]
		}
		return strings.TrimRight(cut, " ,;:") + "…"
	}
	return line
}

// GoalStatus adds a status line to a goal.
func (m *Manager) GoalStatus(id, by, text string, waiting bool) (Goal, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Goal{}, errors.New("an empty status")
	}
	if len(text) > 2000 {
		text = text[:2000]
	}
	// A state word alone is not news: agents wrote "working" and
	// "proposed-done" as status lines, and the panel showed them as updates
	// (2026-12-17). Said what to do instead.
	switch strings.ToLower(strings.Trim(text, " .")) {
	case GoalWorking, GoalProposedDone, GoalDone, "proposed done", "in progress":
		return Goal{}, errors.New("a status line says what changed, not the goal's state; to propose the goal done, " +
			"call goal_update with state \"proposed-done\" and a summary")
	}
	return m.goals.change(m.goalKey(id), func(g *Goal) error {
		if g.State == GoalProposed {
			return errors.New("goal " + g.ID + " is only proposed: the owner has not taken it on yet")
		}
		now := time.Now()
		g.Log = append(g.Log, GoalLine{At: now, By: by, Text: text})
		if len(g.Log) > maxGoalLog {
			g.Log = g.Log[len(g.Log)-maxGoalLog:]
		}
		// News is progress: the reminders start over. Waiting on the owner
		// stops them until someone writes to the lead.
		g.Nudges, g.Stalled = 0, false
		if waiting {
			g.Waiting, g.WaitingAt = text, now
		}
		return nil
	})
}

// endedNote is a note that one of a session's tasks finished.
var endedNote = regexp.MustCompile(`^\[shrooms task ([^\s\]]+) (completed|failed|canceled|rejected|expired)\]`)

// goalTaskEnded marks a task recorded under a goal as finished, from the note
// its asker got about it, so the goal's lead is reminded again once nothing
// it asked is still out.
func (m *Manager) goalTaskEnded(text string) {
	mm := endedNote.FindStringSubmatch(text)
	if mm == nil {
		return
	}
	for _, g := range m.goals.list() {
		for _, t := range g.Tasks {
			if t.Ref == mm[1] && !t.Ended {
				m.goals.change(g.ID, func(g *Goal) error {
					for i := range g.Tasks {
						if g.Tasks[i].Ref == mm[1] {
							g.Tasks[i].Ended = true
						}
					}
					return nil
				})
			}
		}
	}
}

// pauseGoals stops reminders for the goals a session leads: its owner
// interrupted it.
func (m *Manager) pauseGoals(session string) {
	for _, g := range m.goals.list() {
		if g.Session == session && g.State == GoalWorking {
			m.goals.change(g.ID, func(g *Goal) error { g.Paused = time.Now(); return nil })
		}
	}
}

// SetGoalState moves a goal. The owner confirms a proposed goal (working),
// closes one (done) or reopens it (working); a session may only propose it
// done, with a summary. owner says which is asking.
func (m *Manager) SetGoalState(id, state, summary, by string, owner bool) (Goal, error) {
	g, err := m.goals.change(m.goalKey(id), func(g *Goal) error {
		switch {
		case state == GoalProposedDone:
			if g.State != GoalWorking {
				return fmt.Errorf("goal %s is %s, not being worked", g.ID, g.State)
			}
			if strings.TrimSpace(summary) == "" {
				return errors.New("say what was done: a summary")
			}
		case !owner:
			return errors.New("only the owner confirms, closes or reopens a goal; propose it done instead (proposed-done)")
		case state == GoalWorking, state == GoalDone:
		default:
			return fmt.Errorf("state %q: working, proposed-done or done", state)
		}
		g.State = state
		if state != GoalDone {
			g.Archived = false
		}
		if summary = strings.TrimSpace(summary); summary != "" {
			g.Summary = summary
		}
		g.Log = append(g.Log, GoalLine{At: time.Now(), By: by, Text: "→ " + state + ifSummary(summary)})
		return nil
	})
	if err != nil {
		return g, err
	}
	if s, ok := m.Get(g.Session); ok {
		switch g.State {
		case GoalWorking:
			s.leadGoal(g.ID)
		case GoalDone:
			s.leadGoal("")
		}
		s.mu.Lock()
		s.record("goal", by, map[string]string{"id": g.ID, "title": g.Title, "state": g.State})
		s.mu.Unlock()
	}
	return g, nil
}

// goalHeader is what a goal's first turn starts with: that it is one, and
// what the owner expects back. Written by the agent, not a model.
func goalHeader(g Goal) string {
	return fmt.Sprintf("[shrooms goal %s: %s]\n[This is a goal of the owner's and you lead it. Tasks you give other agents "+
		"while working on it are linked to it by themselves. When something changes — a step done, a finding, a blocker — "+
		"post a line or two with the shrooms tool goal_update; the owner reads those instead of this conversation. When it "+
		"is finished, call goal_update with state \"proposed-done\" and a summary; the owner closes it. Carry it through to "+
		"the end without stopping to ask whether to go on; stop only for what you cannot do without the owner, and say "+
		"what with goal_update and waiting true.]\n\n", g.ID, g.Title)
}

// ArchiveGoal puts a done goal away, or brings it back.
func (m *Manager) ArchiveGoal(id string, archived bool, by string) (Goal, error) {
	return m.goals.change(m.goalKey(id), func(g *Goal) error {
		if archived && g.State != GoalDone {
			return fmt.Errorf("goal %s is %s: close it before archiving it", g.ID, g.State)
		}
		g.Archived = archived
		word := "archived"
		if !archived {
			word = "unarchived"
		}
		g.Log = append(g.Log, GoalLine{At: time.Now(), By: by, Text: "→ " + word})
		return nil
	})
}

func ifSummary(s string) string {
	if s == "" {
		return ""
	}
	return ": " + s
}

// TurnContext is what a session's current turn works under: the goal, and
// the task or goal it was asked from. Tasks the session asks carry both.
type TurnContext struct {
	Goal   string `json:"goal,omitempty"`
	Parent string `json:"parent,omitempty"`
}

// leadGoal sets or clears the goal this session leads: the owner's own
// messages to it run under it, as turns after a goal's first one do.
func (s *Session) leadGoal(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == "" {
		s.lead = ""
		if s.turn.Goal != "" && s.turn.Goal == s.turn.Parent {
			s.turn = TurnContext{}
		}
		return
	}
	s.lead = id
}

// Context is what the session's current turn runs under.
func (s *Session) Context() TurnContext {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turn
}

// SendTurn is SendID for a turn that runs under a goal: the goal and the task
// or goal it came from. Empty for neither.
func (s *Session) SendTurn(text, by, id, goal, parent string) error {
	s.mu.Lock()
	s.next = &TurnContext{Goal: goal, Parent: parent}
	s.mu.Unlock()
	_, err := s.SendID(text, by, id)
	return err
}

// takeTurn sets what the turn being sent runs under: what SendTurn said, else
// the goal the session leads (the owner talking on), else nothing. Called
// with s.mu held, as the turn is written.
func (s *Session) takeTurn() {
	switch {
	case s.next != nil:
		s.turn, s.next = *s.next, nil
	case s.lead != "":
		s.turn = TurnContext{Goal: s.lead, Parent: s.lead}
	default:
		s.turn = TurnContext{}
	}
}

// linkFrom is a task's goal and parent from its metadata, each kept only in
// the shape the mesh writes them: MACHINE/SESSION:ID, bounded.
func linkFrom(md map[string]any) TurnContext {
	ok := func(v any) string {
		s, _ := v.(string)
		if len(s) > 200 || !strings.Contains(s, "/") || !strings.Contains(s, ":") || strings.ContainsAny(s, " \n\t") {
			return ""
		}
		return s
	}
	return TurnContext{Goal: ok(md["shrooms/goal"]), Parent: ok(md["shrooms/parent"])}
}

// goalsHandler: GET the goals here; POST a new one {session, title, text,
// why, proposed}. A session's own process makes a proposed one, for its own
// session only.
func (h *handler) goalsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{"goals": h.m.goals.list()})
		return
	}
	var req struct {
		Session, Title, Text, Why string
		Proposed                  bool
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	s, ok := h.m.Get(req.Session)
	if !ok {
		fail(w, http.StatusNotFound, fmt.Errorf("no session %q", req.Session))
		return
	}
	by, agentAsks := h.goalCaller(r)
	if agentAsks {
		// An agent proposes, and only for its own session; the owner gives.
		_, session, _ := strings.Cut(by, "/")
		if !req.Proposed || session != s.Name() {
			fail(w, http.StatusForbidden, errors.New("an agent may only propose a goal, for its own session (goal_propose); the owner gives goals"))
			return
		}
	}
	g, err := h.m.NewGoal(s, req.Title, req.Text, req.Why, by, "", req.Proposed)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, g)
}

// goalCaller is who asks about a goal, and whether it is an agent's session
// (which says so) rather than a person in an app.
func (h *handler) goalCaller(r *http.Request) (string, bool) {
	if sender, _ := h.sender(r); sender != "" {
		return sender, true
	}
	by := h.caller(r)
	if by == "" {
		by = "owner"
	}
	return by, false
}

// goal: GET one goal.
func (h *handler) goal(w http.ResponseWriter, r *http.Request) {
	g, ok := h.m.goals.get(h.m.goalKey(r.PathValue("id")))
	if !ok {
		fail(w, http.StatusNotFound, fmt.Errorf("no goal %s here", r.PathValue("id")))
		return
	}
	writeJSON(w, http.StatusOK, g)
}

// goalStatus: POST {status}, a line in the goal's log, from a session working
// under it or from the owner.
func (h *handler) goalStatus(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Status string
		// Waiting: the status says what the lead cannot go on without from
		// the owner. A string, as the cage's tool sends one; "true" or "1".
		Waiting string
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	by, _ := h.goalCaller(r)
	g, err := h.m.GoalStatus(r.PathValue("id"), by, req.Status, req.Waiting == "true" || req.Waiting == "1")
	if err != nil {
		fail(w, goalErrCode(err), err)
		return
	}
	writeJSON(w, http.StatusOK, g)
}

// goalTask: POST {task, parent}: a task its asker asked under the goal.
func (h *handler) goalTask(w http.ResponseWriter, r *http.Request) {
	var req struct{ Task, Parent string }
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	by, _ := h.goalCaller(r)
	g, err := h.m.GoalTaskAsked(r.PathValue("id"), req.Task, req.Parent, by)
	if err != nil {
		fail(w, goalErrCode(err), err)
		return
	}
	writeJSON(w, http.StatusOK, g)
}

// goalArchive: POST {archived}: the owner puts a done goal away or back.
func (h *handler) goalArchive(w http.ResponseWriter, r *http.Request) {
	var req struct{ Archived bool }
	if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	by, agentAsks := h.goalCaller(r)
	if agentAsks {
		fail(w, http.StatusForbidden, errors.New("only the owner archives a goal"))
		return
	}
	g, err := h.m.ArchiveGoal(r.PathValue("id"), req.Archived, by)
	if err != nil {
		fail(w, goalErrCode(err), err)
		return
	}
	writeJSON(w, http.StatusOK, g)
}

// goalState: POST {state, summary}: the owner confirms, closes or reopens; a
// session proposes it done.
func (h *handler) goalState(w http.ResponseWriter, r *http.Request) {
	var req struct{ State, Summary string }
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	by, agentAsks := h.goalCaller(r)
	g, err := h.m.SetGoalState(r.PathValue("id"), req.State, req.Summary, by, !agentAsks)
	if err != nil {
		fail(w, goalErrCode(err), err)
		return
	}
	writeJSON(w, http.StatusOK, g)
}

func goalErrCode(err error) int {
	if strings.HasPrefix(err.Error(), "no goal ") {
		return http.StatusNotFound
	}
	if strings.HasPrefix(err.Error(), "only the owner") {
		return http.StatusForbidden
	}
	return http.StatusConflict
}

// sessionContext: GET what the session's current turn runs under, for its own
// process to put on the tasks it asks.
func (h *handler) sessionContext(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.Context())
}
