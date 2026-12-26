package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// A daily routine keeps its wall time across a change to summer time, and a
// monthly one on the 31st comes back to the 31st after a short month.
func TestRoutinesKeepTheirWallTime(t *testing.T) {
	prague, err := time.LoadLocation("Europe/Prague")
	if err != nil {
		t.Skip("no zone database")
	}
	daily := CalEvent{ID: "d", Start: time.Date(2027, 3, 26, 7, 30, 0, 0, prague), Recur: &Recur{Freq: "daily", Interval: 1}}
	got := occurrences(daily, time.Date(2027, 3, 26, 0, 0, 0, 0, prague), time.Date(2027, 3, 30, 0, 0, 0, 0, prague), prague)
	if len(got) != 4 {
		t.Fatalf("four mornings, got %v", got)
	}
	for _, at := range got {
		if at.Hour() != 7 || at.Minute() != 30 {
			t.Errorf("%v: not at 07:30 local", at)
		}
	}
	monthly := CalEvent{ID: "m", Start: time.Date(2027, 1, 31, 9, 0, 0, 0, prague), Recur: &Recur{Freq: "monthly", Interval: 1}}
	got = occurrences(monthly, time.Date(2027, 2, 1, 0, 0, 0, 0, prague), time.Date(2027, 4, 1, 0, 0, 0, 0, prague), prague)
	if len(got) != 2 || got[1].Day() != 31 {
		t.Errorf("after February, back on the 31st: %v", got)
	}
	once := CalEvent{ID: "o", Start: time.Date(2027, 5, 1, 9, 0, 0, 0, prague)}
	if got := occurrences(once, once.Start.Add(-time.Hour), once.Start.Add(time.Hour), prague); len(got) != 1 {
		t.Errorf("a routine without a recurrence is due once: %v", got)
	}
}

// Without Scala every session has routines (ADR-099): the owner adds one from
// the apps, it runs when due with what its checks found, and its runs are
// kept for the apps to show.
func TestEverySessionHasRoutinesWithoutScala(t *testing.T) {
	m := newTestManager(t, t.TempDir())
	m.Create("proj", t.TempDir())
	s, _ := m.Get("proj")
	m.Schedules = LocalSchedules(t.TempDir())
	m.Schedules.TZ = "UTC"
	m.checkRunner = func(context.Context, *Session, string) (string, error) { return "PR #7: a new review comment", nil }

	srv := httptest.NewServer(Handler(slog.New(slog.DiscardHandler), m, func(netip.Addr) string { return "laptop.default" }))
	defer srv.Close()
	start := time.Date(2027, 1, 4, 7, 30, 0, 0, time.UTC)
	body, _ := json.Marshal(Routine{Title: "PRs", Start: start, Freq: "daily", Prompt: "Act on what changed.", Checks: "./check.sh"})
	resp, err := http.Post(srv.URL+"/v1/sessions/proj/schedule", "application/json", bytes.NewReader(body))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("owner adds a routine: %v %v", err, resp.Status)
	}

	m.ScheduleTick(start.Add(-time.Minute))
	m.ScheduleTick(start.Add(time.Minute))
	got := messages(s)
	if len(got) != 1 || !strings.Contains(got[0], "[scheduled: PRs]") || !strings.Contains(got[0], "a new review comment") {
		t.Fatalf("woken once with what its checks found: %q", got)
	}

	resp, err = http.Get(srv.URL + "/v1/sessions/proj/schedule")
	if err != nil {
		t.Fatal(err)
	}
	var list struct {
		Routines []RoutineView `json:"routines"`
		Paused   string        `json:"paused"`
	}
	json.NewDecoder(resp.Body).Decode(&list)
	if len(list.Routines) != 1 || list.Paused != "" {
		t.Fatalf("one routine, running: %+v", list)
	}
	r := list.Routines[0]
	if len(r.Runs) != 1 || !r.Runs[0].Woke || r.ChecksOff || r.Next == nil {
		t.Errorf("its run kept, its checks on (the owner wrote them), its next run said: %+v", r)
	}
}

// A routine the session adds with its tool is its own: its checks do not run
// outside a cage until the owner saves the routine himself.
func TestASessionsOwnRoutineWaitsForTheOwnerToRunItsChecks(t *testing.T) {
	m := newTestManager(t, t.TempDir())
	m.Create("proj", t.TempDir())
	m.Schedules = LocalSchedules(t.TempDir())
	srv := httptest.NewServer(Handler(slog.New(slog.DiscardHandler), m, func(netip.Addr) string { return "laptop.default" }))
	defer srv.Close()

	add := func(r Routine, asSession bool) string {
		body, _ := json.Marshal(r)
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/sessions/proj/schedule", bytes.NewReader(body))
		if asSession {
			req.Header.Set(FromSessionHeader, "proj")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("%v %v", err, resp.Status)
		}
		var out struct{ ID string }
		json.NewDecoder(resp.Body).Decode(&out)
		return out.ID
	}
	checksOff := func() bool {
		resp, _ := http.Get(srv.URL + "/v1/sessions/proj/schedule")
		var list struct{ Routines []RoutineView }
		json.NewDecoder(resp.Body).Decode(&list)
		return list.Routines[0].ChecksOff
	}
	start := time.Now().Add(time.Hour)
	id := add(Routine{Title: "issues", Start: start, Freq: "daily", Prompt: "look", Checks: "gh issue list"}, true)
	if !checksOff() {
		t.Fatal("the session's own checks would run outside a cage")
	}
	add(Routine{ID: id, Title: "issues", Start: start, Freq: "daily", Prompt: "look", Checks: "gh issue list"}, false)
	if checksOff() {
		t.Error("saved by the owner, its checks should run")
	}
}

// isResultNo is the end of the nth turn.
func isResultNo(n int) func(Event) bool {
	return func(e Event) bool {
		if isResult(e) {
			n--
		}
		return n == 0
	}
}

// "Run now" wakes the session whatever its checks print, and is kept as a
// run; a cage cannot ask for it.
func TestRunNowWakesItWhateverItsChecksPrint(t *testing.T) {
	m := newTestManager(t, t.TempDir())
	m.Create("proj", t.TempDir())
	s, _ := m.Get("proj")
	m.Schedules = LocalSchedules(t.TempDir())
	m.checkRunner = func(context.Context, *Session, string) (string, error) { return "the same every time", nil }
	id, err := m.ScheduleSet(s, Routine{Title: "PRs", Start: time.Now().Add(24 * time.Hour), Freq: "daily", Prompt: "look", Checks: "./check.sh"}, false)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		rec, err := m.ScheduleRunNow(s, id)
		if err != nil || !rec.Woke {
			t.Fatalf("run %d: %+v %v", i, rec, err)
		}
		// The next one is not to find it still answering this one: it would be queued.
		waitFor(t, s, 0, isResultNo(i+1))
	}
	if got := messages(s); len(got) != 2 || !strings.Contains(got[1], "the same every time") {
		t.Errorf("both runs woke it, with what the check printed: %q", got)
	}
	if runs := m.Schedules.Cal.(*LocalCalendar).Runs("proj", id); len(runs) != 2 {
		t.Errorf("both kept: %+v", runs)
	}
	if isSchedule("/v1/sessions/proj/schedule/" + id + "/run") {
		t.Error("a cage could run its routines now")
	}
}
