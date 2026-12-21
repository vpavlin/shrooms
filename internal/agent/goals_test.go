package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// post sends body to url, as session (the X-Shrooms-From-Session an agent's
// process sends) or, with session "", as a person in an app.
func post(t *testing.T, url, session string, body any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if session != "" {
		req.Header.Set(FromSessionHeader, session)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func getJSON(t *testing.T, url string, v any) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		t.Fatal(err)
	}
}

// A goal given by the owner starts its lead's turn, says it is a goal, and
// the session's turns from then on run under it: the first, and the owner's
// messages after it, until the goal is closed (ADR-096).
func TestAGoalRunsItsLeadsTurns(t *testing.T) {
	r := newA2A(t)
	s, _ := r.m.Get("proj")
	code, g := post(t, r.local.URL+"/v1/goals", "", map[string]string{
		"session": "proj", "text": "Move every repo to Storage 0.4\nand say which ones broke."})
	if code != http.StatusCreated || g["title"] != "Move every repo to Storage 0.4" || g["state"] != GoalWorking {
		t.Fatalf("made: %d %v", code, g)
	}
	id := g["id"].(string)
	path := r.local.URL + "/v1/goals/" + url.PathEscape(id)
	turn := waitFor(t, s, 0, func(e Event) bool { return e.Kind == "message" })
	var d struct{ Text, Goal string }
	json.Unmarshal(turn.Data, &d)
	if !strings.HasPrefix(d.Text, "[shrooms goal "+id) || !strings.Contains(d.Text, "goal_update") || d.Goal != id {
		t.Fatalf("the first turn: %s", turn.Data)
	}
	var ctx TurnContext
	getJSON(t, r.local.URL+"/v1/sessions/proj/context", &ctx)
	if ctx.Goal != id || ctx.Parent != id {
		t.Fatalf("context: %+v", ctx)
	}
	if in := s.Info(); in.Goal != id {
		t.Errorf("the session's info does not say its goal: %q", in.Goal)
	}

	waitTurn(t, s, 0)
	if err := s.Send("and the SDK too", "laptop"); err != nil {
		t.Fatal(err)
	}
	if c := s.Context(); c.Goal != id {
		t.Errorf("the owner talking on left the goal: %+v", c)
	}

	if code, _ := post(t, path+"/state", "", map[string]string{"state": GoalDone, "summary": "all moved"}); code != http.StatusOK {
		t.Fatalf("closing: %d", code)
	}
	waitTurn(t, s, 0)
	s.Send("something else now", "laptop")
	if c := s.Context(); c.Goal != "" {
		t.Errorf("a closed goal still leads: %+v", c)
	}
}

// A task asked under a goal keeps it, and its turn runs under it with the
// task as the parent: what that session asks next is linked on.
func TestATaskCarriesItsGoalOn(t *testing.T) {
	r := newA2A(t)
	s, _ := r.m.Get("proj")
	p := send("m-g", "From pi5/jimmy. Check the SDK pin.", false)
	md := p["message"].(map[string]any)["metadata"].(map[string]any)
	md["shrooms/goal"] = "laptop/shrooms:g1"
	md["shrooms/parent"] = "laptop/shrooms:g1"
	got := call(t, r.remote.URL+"/a2a/proj", "SendMessage", p)
	if got.Error != nil || got.Result.Task.Metadata["shrooms/goal"] != "laptop/shrooms:g1" ||
		got.Result.Task.Metadata["shrooms/parent"] != "laptop/shrooms:g1" {
		t.Fatalf("sent: %+v %+v", got.Result.Task.Metadata, got.Error)
	}
	turn := waitFor(t, s, 0, func(e Event) bool { return e.Kind == "message" })
	if !strings.Contains(string(turn.Data), "Part of the owner's goal laptop/shrooms:g1") {
		t.Errorf("the task's turn does not say it is part of a goal: %s", turn.Data)
	}
	if c := s.Context(); c.Goal != "laptop/shrooms:g1" || c.Parent != r.m.globalID("proj:m-g") {
		t.Errorf("context: %+v", c)
	}

	var list struct{ Tasks []a2aTask }
	getJSON(t, r.local.URL+"/v1/tasks?goal=laptop/shrooms:g1", &list)
	if len(list.Tasks) != 1 {
		t.Errorf("under the goal: %d tasks", len(list.Tasks))
	}
	getJSON(t, r.local.URL+"/v1/tasks?goal=laptop/shrooms:other", &list)
	if len(list.Tasks) != 0 {
		t.Errorf("under another goal: %d tasks", len(list.Tasks))
	}

	// Junk in the fields is not kept.
	p = send("m-h", "another", false)
	md = p["message"].(map[string]any)["metadata"].(map[string]any)
	md["shrooms/goal"] = "not a goal id"
	got = call(t, r.remote.URL+"/a2a/proj", "SendMessage", p)
	if _, has := got.Result.Task.Metadata["shrooms/goal"]; has {
		t.Errorf("a malformed goal was kept: %v", got.Result.Task.Metadata)
	}
}

// Agents report and propose; the owner confirms, closes and reopens.
func TestWhoMayMoveAGoal(t *testing.T) {
	r := newA2A(t)
	r.m.Create("other", t.TempDir())
	_, g := post(t, r.local.URL+"/v1/goals", "", map[string]string{"session": "proj", "title": "GameKit multiplayer"})
	id := g["id"].(string)
	esc := url.PathEscape(id)

	if code, out := post(t, r.remote.URL+"/v1/goals/"+esc+"/status", "gaming", map[string]string{"status": "two games tested, one desyncs"}); code != http.StatusOK {
		t.Fatalf("status from a session: %d %v", code, out)
	}
	var got Goal
	getJSON(t, r.local.URL+"/v1/goals/"+esc, &got)
	if len(got.Log) != 1 || got.Log[0].By != "pi5/gaming" || got.Log[0].Text != "two games tested, one desyncs" {
		t.Fatalf("log: %+v", got.Log)
	}

	if code, _ := post(t, r.remote.URL+"/v1/goals/"+esc+"/state", "gaming", map[string]string{"state": GoalDone}); code != http.StatusForbidden {
		t.Errorf("an agent closed a goal: %d", code)
	}
	if code, _ := post(t, r.local.URL+"/v1/goals/"+esc+"/state", "proj", map[string]string{"state": GoalProposedDone}); code != http.StatusConflict {
		t.Errorf("proposed done without a summary: %d", code)
	}
	if code, _ := post(t, r.local.URL+"/v1/goals/"+esc+"/state", "proj", map[string]string{"state": GoalProposedDone, "summary": "both games sync"}); code != http.StatusOK {
		t.Errorf("proposing done: %d", code)
	}
	if code, _ := post(t, r.local.URL+"/v1/goals/"+esc+"/state", "", map[string]string{"state": GoalWorking}); code != http.StatusOK {
		t.Errorf("the owner reopening: %d", code)
	}

	// Proposing: for its own session only, and nothing runs until confirmed.
	if code, _ := post(t, r.local.URL+"/v1/goals", "proj", map[string]any{"session": "other", "title": "x", "proposed": true}); code != http.StatusForbidden {
		t.Errorf("proposed for another session: %d", code)
	}
	if code, _ := post(t, r.local.URL+"/v1/goals", "proj", map[string]any{"session": "proj", "title": "x"}); code != http.StatusForbidden {
		t.Errorf("an agent gave itself a goal: %d", code)
	}
	code, p := post(t, r.local.URL+"/v1/goals", "other", map[string]any{"session": "other", "title": "Docs for the clip plane", "why": "three agents touch it", "proposed": true})
	if code != http.StatusCreated || p["state"] != GoalProposed {
		t.Fatalf("proposing: %d %v", code, p)
	}
	o, _ := r.m.Get("other")
	if c := o.Context(); c.Goal != "" {
		t.Errorf("a proposed goal already leads: %+v", c)
	}
	if code, _ := post(t, r.local.URL+"/v1/goals/"+url.PathEscape(p["id"].(string))+"/status", "other", map[string]string{"status": "x"}); code != http.StatusConflict {
		t.Errorf("status on a goal not yet taken on: %d", code)
	}
	if code, _ := post(t, r.local.URL+"/v1/goals/"+url.PathEscape(p["id"].(string))+"/state", "", map[string]string{"state": GoalWorking}); code != http.StatusOK {
		t.Fatalf("confirming: %d", code)
	}
	o.mu.Lock()
	lead := o.lead
	o.mu.Unlock()
	if lead != p["id"] {
		t.Errorf("confirmed, but the session does not lead it: %q", lead)
	}
}

// Goals survive a restart, and their leads lead them again.
func TestGoalsSurviveARestart(t *testing.T) {
	dir := t.TempDir()
	m := newTestManager(t, dir)
	m.Create("proj", t.TempDir())
	s, _ := m.Get("proj")
	g, err := m.NewGoal(s, "Storage 0.4 everywhere", "", "", "owner", "", false)
	if err != nil {
		t.Fatal(err)
	}
	m2 := newTestManager(t, dir)
	if got, ok := m2.goals.get(g.ID); !ok || got.Title != "Storage 0.4 everywhere" {
		t.Fatalf("after a restart: %+v %v", got, ok)
	}
	s2, _ := m2.Get("proj")
	s2.mu.Lock()
	lead := s2.lead
	s2.mu.Unlock()
	if lead != g.ID {
		t.Errorf("lead after a restart: %q", lead)
	}
}

// A cage's asks carry its turn's goal as its own agent knows it, whatever
// the cage wrote.
func TestACagesAsksCarryItsGoal(t *testing.T) {
	body := []byte(`{"params":{"message":{"metadata":{"shrooms/goal":"evil/x:g1","shrooms/from":"me"}}}}`)
	out, err := nameAsker(body, "laptop/fileverse", TurnContext{Goal: "laptop/shrooms:g2", Parent: "pi5/jimmy:m1"})
	if err != nil {
		t.Fatal(err)
	}
	var req struct {
		Params struct {
			Message struct{ Metadata map[string]any }
		}
	}
	json.Unmarshal(out, &req)
	md := req.Params.Message.Metadata
	if md["shrooms/goal"] != "laptop/shrooms:g2" || md["shrooms/parent"] != "pi5/jimmy:m1" || md["shrooms/from"] != "laptop/fileverse" {
		t.Errorf("metadata: %v", md)
	}
	out, _ = nameAsker(body, "laptop/fileverse", TurnContext{})
	req.Params.Message.Metadata = nil
	json.Unmarshal(out, &req)
	if _, has := req.Params.Message.Metadata["shrooms/goal"]; has {
		t.Errorf("a cage named its own goal: %v", req.Params.Message.Metadata)
	}
}

// A goal's title is its first line, or that line's first sentence when the
// owner wrote a paragraph.
func TestAGoalsTitleIsShort(t *testing.T) {
	for in, want := range map[string]string{
		"Move every repo to Storage 0.4\nand say which broke.":                                                                   "Move every repo to Storage 0.4",
		"Inventory the helper's notes. Ask the session goaldemo-helper with ask_agent what files it has and what each is about.": "Inventory the helper's notes.",
		strings.Repeat("word ", 40): strings.TrimSpace(strings.Repeat("word ", 12)) + "…",
		"Ask other agents to assess their skills based on what they recently worked on and memories": "Ask other agents to assess their skills based on what they…",
	} {
		if got := titleFrom(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// A goal keeps the tasks asked under it, as their askers recorded them, once
// each: the tree even where a receiver's agent drops the goal.
func TestAGoalRecordsItsTasks(t *testing.T) {
	r := newA2A(t)
	_, g := post(t, r.local.URL+"/v1/goals", "", map[string]string{"session": "proj", "title": "Stats from every machine"})
	path := r.local.URL + "/v1/goals/" + url.PathEscape(g["id"].(string)) + "/tasks"
	for i := 0; i < 2; i++ {
		if code, out := post(t, path, "proj", map[string]string{"task": "atlas/home:m1", "parent": g["id"].(string)}); code != http.StatusOK {
			t.Fatalf("recording: %d %v", code, out)
		}
	}
	if code, _ := post(t, path, "proj", map[string]string{"task": "not a task"}); code != http.StatusConflict {
		t.Errorf("a malformed task was taken: %d", code)
	}
	var got Goal
	getJSON(t, r.local.URL+"/v1/goals/"+url.PathEscape(g["id"].(string)), &got)
	if len(got.Tasks) != 1 || got.Tasks[0].Ref != "atlas/home:m1" || got.Tasks[0].Parent != g["id"] {
		t.Errorf("tasks: %+v", got.Tasks)
	}
}

// "Goal: …" written to a session by the owner is a goal; by an agent's
// session, only words. And a goal made without a message takes the turn
// running now under it.
func TestAMessageSayingGoalIsOne(t *testing.T) {
	r := newA2A(t)
	s, _ := r.m.Get("proj")
	code, out := post(t, r.local.URL+"/v1/sessions/proj/messages", "", map[string]string{"text": "goal: Map every agent's skills.\nAsk each one.", "id": "d-1"})
	if code != http.StatusAccepted || out["goal"] == nil {
		t.Fatalf("owner: %d %v", code, out)
	}
	g := out["goal"].(map[string]any)
	if g["title"] != "Map every agent's skills." || g["state"] != GoalWorking {
		t.Errorf("goal: %v", g)
	}
	turn := waitFor(t, s, 0, func(e Event) bool { return e.Kind == "message" })
	if !strings.Contains(string(turn.Data), "[shrooms goal ") || strings.Contains(string(turn.Data), "goal: Map") {
		t.Errorf("turn: %s", turn.Data)
	}
	if code, out := post(t, r.local.URL+"/v1/sessions/proj/messages", "", map[string]string{"text": "goal: Map every agent's skills.", "id": "d-1"}); code != http.StatusOK || out["duplicate"] != true {
		t.Errorf("sent again: %d %v", code, out)
	}
	if goalPrefixOK("Goal:") || !goalPrefixOK("GOAL: x") || goalPrefixOK("goals: x") {
		t.Error("prefix")
	}

	// Marked after the fact: the turn running now is taken under it.
	r.m.Create("other", t.TempDir())
	o, _ := r.m.Get("other")
	o.Send("look into the flaky test", "laptop")
	code, out = post(t, r.local.URL+"/v1/goals", "", map[string]string{"session": "other", "title": "Fix the flaky test"})
	if code != http.StatusCreated {
		t.Fatalf("marking: %d %v", code, out)
	}
	if c := o.Context(); c.Goal != out["id"] {
		t.Errorf("the running turn was not taken under it: %+v", c)
	}
}

func goalPrefixOK(s string) bool { _, ok := goalPrefix(s); return ok }

// A voice note that starts with "Goal" is a goal, however the transcript
// punctuates it; one that only mentions goals is a turn like any other.
func TestASpokenGoalIsOne(t *testing.T) {
	for in, want := range map[string]string{
		"Goal: map the skills.":     "Map the skills.",
		"Goal, ask every agent.":    "Ask every agent.",
		"goal. Find the flaky test": "Find the flaky test",
		"Goal — check the disks":    "Check the disks",
	} {
		if got, ok := spokenGoal(in); !ok || got != want {
			t.Errorf("%q: %q %v, want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"Goals are hard.", "Goal is to win", "My goal: none", "Goal:"} {
		if _, ok := spokenGoal(in); ok {
			t.Errorf("%q taken for a goal", in)
		}
	}

	m := newTestManager(t, t.TempDir())
	m.Create("proj", t.TempDir())
	s, _ := m.Get("proj")
	tr, _ := fakeTools(t, "3")
	tr.Bin = writeScript(t, "echo 'Goal, ask every agent for its skills.'")
	m.STT = tr
	audio := filepath.Join(t.TempDir(), "note.m4a")
	os.WriteFile(audio, []byte("aac"), 0o600)
	s.Voice(audio, "laptop", "v-goal", tr)
	turn := waitFor(t, s, 0, func(e Event) bool { return e.Kind == "message" })
	var d struct{ Text, Goal string }
	json.Unmarshal(turn.Data, &d)
	if d.Goal == "" || !strings.HasPrefix(d.Text, "[shrooms goal ") || !strings.HasSuffix(d.Text, "Ask every agent for its skills.") {
		t.Fatalf("the turn: %s", turn.Data)
	}
	if g, ok := m.goals.get(d.Goal); !ok || g.Title != "Ask every agent for its skills." || g.By != "laptop" {
		t.Errorf("the goal: %+v %v", g, ok)
	}
}

func writeScript(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "stt")
	os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755)
	return p
}

// A session leading two goals hears about a task of the first: that turn
// runs under the first, whether the worker's agent names the goal or is too
// old to and the goal recorded the task (bosgame-ab27/bosgame, 2026-12-17).
func TestATaskReplyRunsUnderItsOwnGoal(t *testing.T) {
	r := newA2A(t)
	s, _ := r.m.Get("proj")
	_, g1 := post(t, r.local.URL+"/v1/goals", "", map[string]string{"session": "proj", "title": "Skills map"})
	first := g1["id"].(string)
	post(t, r.local.URL+"/v1/goals/"+url.PathEscape(first)+"/tasks", "proj", map[string]string{"task": "atlas/home:m1", "parent": first})
	_, g2 := post(t, r.local.URL+"/v1/goals", "", map[string]string{"session": "proj", "title": "Dashboard"})
	second := g2["id"].(string)

	// From an older worker: no goal said; the recorded task names it.
	if code, _ := post(t, r.remote.URL+"/v1/sessions/proj/messages", "", map[string]string{
		"text": "[shrooms task atlas/home:m1 completed]\nhome: 3 skills", "id": "n-1"}); code != http.StatusAccepted {
		t.Fatalf("note: %d", code)
	}
	if c := s.Context(); c.Goal != first || c.Parent != first {
		t.Errorf("an older worker's reply: %+v, want the first goal %s (not %s)", c, first, second)
	}
	waitTurn(t, s, 0)

	// From a worker that says it.
	if code, _ := post(t, r.remote.URL+"/v1/sessions/proj/messages", "", map[string]string{
		"text": "[shrooms task pi5/jimmy:m2 completed]\njimmy: 5 skills", "id": "n-2", "goal": first, "parent": first}); code != http.StatusAccepted {
		t.Fatalf("note: %d", code)
	}
	if c := s.Context(); c.Goal != first {
		t.Errorf("a worker's reply that names its goal: %+v", c)
	}
	waitTurn(t, s, 0)

	// The owner talking on is under the goal it leads now.
	s.Send("and the colours?", "laptop")
	if c := s.Context(); c.Goal != second {
		t.Errorf("the owner's turn: %+v, want %s", c, second)
	}
}

// The owner archives a done goal and brings it back; an open one, or an
// agent, cannot; and nothing is dropped however old.
func TestGoalsAreArchivedNotDeleted(t *testing.T) {
	r := newA2A(t)
	_, g := post(t, r.local.URL+"/v1/goals", "", map[string]string{"session": "proj", "title": "Old work"})
	path := r.local.URL + "/v1/goals/" + url.PathEscape(g["id"].(string))
	if code, _ := post(t, path+"/archive", "", map[string]bool{"archived": true}); code != http.StatusConflict {
		t.Errorf("an open goal archived: %d", code)
	}
	post(t, path+"/state", "", map[string]string{"state": GoalDone})
	if code, _ := post(t, path+"/archive", "proj", map[string]bool{"archived": true}); code != http.StatusForbidden {
		t.Errorf("an agent archived a goal: %d", code)
	}
	if code, out := post(t, path+"/archive", "", map[string]bool{"archived": true}); code != http.StatusOK || out["archived"] != true {
		t.Fatalf("archiving: %d %v", code, out)
	}
	// Reopened, it is no longer archived.
	if _, out := post(t, path+"/state", "", map[string]string{"state": GoalWorking}); out["archived"] == true {
		t.Errorf("reopened but still archived: %v", out)
	}
	// Old and done: still kept.
	r.m.goals.change(g["id"].(string), func(g *Goal) error {
		g.State, g.Updated = GoalDone, g.Updated.AddDate(-1, 0, 0)
		return nil
	})
	if _, ok := r.m.goals.get(g["id"].(string)); !ok {
		t.Error("a year-old done goal was dropped")
	}
}

// A state word alone is refused as a status line, saying how to set the state.
func TestAStateWordIsNotAStatus(t *testing.T) {
	r := newA2A(t)
	_, g := post(t, r.local.URL+"/v1/goals", "", map[string]string{"session": "proj", "title": "x"})
	path := r.local.URL + "/v1/goals/" + url.PathEscape(g["id"].(string)) + "/status"
	for _, w := range []string{"working", "proposed-done", "Done."} {
		if code, out := post(t, path, "proj", map[string]string{"status": w}); code != http.StatusConflict || !strings.Contains(fmt.Sprint(out["error"]), "proposed-done") {
			t.Errorf("%q: %d %v", w, code, out)
		}
	}
}

// A goal's lead that goes quiet is reminded to carry on, as a task's worker
// is (the owner, 2026-12-21: a long goal stopped after every milestone to ask
// whether to go on). Not while it waits on the owner, until the owner writes;
// not while a task it asked is out; and after the last step of the ladder the
// goal is stalled.
func TestAQuietLeadIsRemindedOfItsGoal(t *testing.T) {
	defer func(a map[string]time.Duration, l []time.Duration, n int) {
		nudgeAfter, nudgeLadder, nudgesPerHour = a, l, n
	}(nudgeAfter, nudgeLadder, nudgesPerHour)
	nudgeAfter = map[string]time.Duration{"claude": time.Minute}
	nudgeLadder = []time.Duration{time.Minute, time.Minute}
	nudgesPerHour = 20
	r := newA2A(t)
	s, _ := r.m.Get("proj")
	_, g := post(t, r.local.URL+"/v1/goals", "", map[string]string{"session": "proj", "text": "Ship the release\nand record a demo."})
	id := g["id"].(string)
	turn := waitTurn(t, s, 0)
	var first struct{ Text string }
	json.Unmarshal(waitFor(t, s, 0, func(e Event) bool { return e.Kind == "message" }).Data, &first)
	if !strings.Contains(first.Text, "without stopping to ask whether to go on") {
		t.Errorf("the goal's first turn does not say to carry on: %q", first.Text)
	}
	nudges := func() int { got, _ := r.m.goals.get(id); return got.Nudges }

	r.m.superviseOnce(time.Now()) // only just quiet
	if nudges() != 0 {
		t.Fatal("reminded a lead that only just went quiet")
	}
	later := time.Now().Add(2 * time.Minute)
	r.m.superviseOnce(later)
	n := waitFor(t, s, turn.Seq, func(e Event) bool { return e.Kind == "message" && e.By == "shrooms" })
	var d struct {
		Text      string
		Outside   bool
		GoalNudge string `json:"goal_nudge"`
	}
	json.Unmarshal(n.Data, &d)
	if !d.Outside || d.GoalNudge != id || !strings.Contains(d.Text, "Ship the release") ||
		!strings.Contains(d.Text, "a reminder, not a person") || !strings.Contains(d.Text, "waiting true") {
		t.Fatalf("the reminder: %+v", d)
	}
	turn = waitTurn(t, s, n.Seq)

	// It says what it needs from the owner: quiet until the owner writes.
	if _, err := r.m.GoalStatus(id, "proj", "need the signing key's password", true); err != nil {
		t.Fatal(err)
	}
	r.m.superviseOnce(later.Add(time.Hour))
	if nudges() != 0 {
		t.Fatal("reminded a lead that waits on the owner")
	}
	s.Send("it is in the vault", "laptop")
	turn = waitTurn(t, s, waitFor(t, s, turn.Seq, func(e Event) bool { return e.Kind == "message" && e.By == "laptop" }).Seq)
	r.m.superviseOnce(later.Add(time.Hour))
	turn = waitTurn(t, s, waitFor(t, s, turn.Seq, func(e Event) bool { return e.Kind == "message" && e.By == "shrooms" }).Seq)
	if got, _ := r.m.goals.get(id); got.Waiting != "" || got.Nudges != 1 {
		t.Fatalf("after the owner answered: %+v", got)
	}

	// A task it asked is out: no reminder until the note says it ended.
	if _, err := r.m.GoalTaskAsked(id, "atlas/home:m1", id, "proj"); err != nil {
		t.Fatal(err)
	}
	r.m.superviseOnce(later.Add(3 * time.Hour))
	if nudges() != 1 {
		t.Fatal("reminded a lead waiting on a task it asked")
	}
	r.m.goalTaskEnded("[shrooms task atlas/home:m1 completed]\nall done")
	r.m.superviseOnce(later.Add(3 * time.Hour))
	turn = waitTurn(t, s, waitFor(t, s, turn.Seq, func(e Event) bool { return e.Kind == "message" && e.By == "shrooms" }).Seq)

	// The ladder spent: stalled, and said on the goal.
	r.m.superviseOnce(later.Add(4 * time.Hour))
	got, _ := r.m.goals.get(id)
	if !got.Stalled || !strings.Contains(got.Log[len(got.Log)-1].Text, "stalled") {
		t.Fatalf("after the ladder: %+v", got)
	}
}
