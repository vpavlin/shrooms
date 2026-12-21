package agent

// A session's schedule (ADR-064): its own Scala calendar, which the owner and
// that session co-own. The agent reads it, runs what is due for the session,
// writes each run back on its event, and tells the owner of every change he
// did not make. It keeps no schedule of its own: what runs is what the
// calendar says, and nothing else.
//
// Scala is reached through Calendar; scalactl.go speaks to a scala core over
// logosctl, and the tests use a fake with the same shapes.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// CalEvent is one routine as the calendar's folded state has it.
type CalEvent struct {
	ID     string         `json:"id"`
	Title  string         `json:"title"`
	Author string         `json:"author"` // who last wrote it, its signed address
	Start  time.Time      `json:"start"`  // the first time it is due
	Recur  *Recur         `json:"recur,omitempty"`
	Fields map[string]any `json:"fields"` // the schema's fields: prompt, checks, …
}

// Recur is Scala's recurrence: every Interval Freq, until Until.
type Recur struct {
	Freq     string    `json:"freq"` // daily, weekly, monthly, yearly
	Interval int       `json:"interval"`
	Until    time.Time `json:"until,omitzero"`
}

func (e CalEvent) text(k string) string {
	v, _ := e.Fields[k].(string)
	return strings.TrimSpace(v)
}

func (e CalEvent) number(k string) float64 {
	switch v := e.Fields[k].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	}
	return 0
}

// enabled: on unless the field says off.
func (e CalEvent) enabled() bool {
	v, ok := e.Fields["enabled"].(bool)
	return !ok || v
}

// CalState is a calendar's folded state: what Scala's fold leaves on every
// device, never the raw log.
type CalState struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Owner      string            `json:"owner"`
	Open       bool              `json:"open"`
	Collab     bool              `json:"collab"`
	MetaAuthor string            `json:"meta_author"` // who last changed its name, fields or flags; "" unknown
	Meta       string            `json:"meta"`        // its name, flags and fields, to see that they changed
	Roles      map[string]string `json:"roles"`       // address → editor or viewer; the owner is not here
	Invites    []string          `json:"invites"`     // the roles of invites not yet claimed
	Events     []CalEvent        `json:"events"`
}

// Occurrence is one time an event is due.
type Occurrence struct {
	EventID string    `json:"eventId"`
	At      time.Time `json:"occ"`
}

// RunRecord is a run written back on its event (an ext item, ns xyz.shrooms).
type RunRecord struct {
	Occ     time.Time `json:"occ"`
	Ran     time.Time `json:"ran"`
	Changed bool      `json:"changed"` // its checks saw something new; true when it has none
	Woke    bool      `json:"woke"`    // the model was asked
	Result  string    `json:"result"`  // one line
}

// Calendar is Scala, as the runner needs it.
type Calendar interface {
	State(calID string) (CalState, error)
	Due(calID string, from, to time.Time, tz string) ([]Occurrence, error)
	PostRun(calID, eventID string, r RunRecord) error
	// Put writes an event, signed as the session (a new one when e.ID is
	// ""), and returns its id; Delete removes one.
	Put(calID string, e CalEvent) (string, error)
	Delete(calID, eventID string) error
}

// Routine is what a session (its schedule tool) or the owner (the apps) asks
// for: an event in the session's calendar.
type Routine struct {
	ID         string    `json:"id,omitempty"`
	Title      string    `json:"title"`
	Start      time.Time `json:"start"`
	Freq       string    `json:"freq,omitempty"` // daily, weekly, monthly, yearly; "" for once
	Interval   int       `json:"interval,omitempty"`
	Prompt     string    `json:"prompt,omitempty"`
	Checks     string    `json:"checks,omitempty"`
	Enabled    *bool     `json:"enabled,omitempty"`
	MaxCost    float64   `json:"maxCost,omitempty"`
	TimeoutMin int       `json:"timeoutMin,omitempty"`
}

func (r Routine) event() (CalEvent, error) {
	e := CalEvent{ID: r.ID, Title: strings.TrimSpace(r.Title), Start: r.Start, Fields: map[string]any{}}
	switch {
	case e.Title == "":
		return e, errors.New("a routine needs a title")
	case r.Start.IsZero():
		return e, errors.New("a routine needs a start: when it is first due")
	case strings.TrimSpace(r.Prompt) == "" && strings.TrimSpace(r.Checks) == "":
		return e, errors.New("a routine needs a prompt, checks, or both")
	}
	if r.Freq != "" {
		switch r.Freq {
		case "daily", "weekly", "monthly", "yearly":
		default:
			return e, fmt.Errorf("%q: every is daily, weekly, monthly or yearly", r.Freq)
		}
		iv := r.Interval
		if iv < 1 {
			iv = 1
		}
		e.Recur = &Recur{Freq: r.Freq, Interval: iv}
	}
	e.Fields["prompt"] = strings.TrimSpace(r.Prompt)
	e.Fields["checks"] = strings.TrimSpace(r.Checks)
	e.Fields["enabled"] = r.Enabled == nil || *r.Enabled
	if r.MaxCost > 0 {
		e.Fields["maxCost"] = r.MaxCost
	}
	if r.TimeoutMin > 0 {
		e.Fields["timeoutMin"] = float64(r.TimeoutMin)
	}
	return e, nil
}

// calendarOf is a session's calendar, or why it has none.
func (m *Manager) calendarOf(s *Session) (SessionCalendar, error) {
	sc := m.Schedules
	if sc == nil || sc.Cal == nil {
		return SessionCalendar{}, errors.New("this machine runs no schedules")
	}
	if sc.Local {
		return SessionCalendar{Calendar: s.Name(), Self: localSelf(s.Name())}, nil
	}
	cal, ok := sc.Sessions[s.Name()]
	if !ok {
		return SessionCalendar{}, fmt.Errorf("session %s has no schedule yet: its owner gives it one from the apps", s.Name())
	}
	return cal, nil
}

// RoutineView is a routine as the apps show it: when it runs next, and what
// its last runs did.
type RoutineView struct {
	CalEvent
	Next *time.Time  `json:"next,omitempty"`
	Runs []RunRecord `json:"runs,omitempty"` // newest last; only where the agent keeps them (ADR-099)
	// ChecksOff: its checks do not run, as the session wrote them outside a
	// cage; the owner saving the routine lets them.
	ChecksOff bool `json:"checks_off,omitempty"`
}

// ScheduleList is a session's routines, and why they do not run, if they do not.
func (m *Manager) ScheduleList(s *Session) ([]RoutineView, string, error) {
	cal, err := m.calendarOf(s)
	if err != nil {
		return nil, "", err
	}
	sc := m.Schedules
	st, err := sc.Cal.State(cal.Calendar)
	if err != nil {
		return nil, "", err
	}
	paused := ""
	if why := sc.runnable(st, cal.Self); why != nil {
		paused = why.Error()
	}
	now := time.Now()
	next := map[string]time.Time{}
	if occs, err := sc.Cal.Due(cal.Calendar, now, now.AddDate(1, 0, 1), sc.TZ); err == nil {
		for _, o := range occs {
			if _, had := next[o.EventID]; !had {
				next[o.EventID] = o.At
			}
		}
	}
	runs, _ := sc.Cal.(interface {
		Runs(cal, eventID string) []RunRecord
	})
	caged := s.Info().Cage != nil
	out := make([]RoutineView, 0, len(st.Events))
	for _, e := range st.Events {
		v := RoutineView{CalEvent: e, ChecksOff: e.text("checks") != "" && !caged && e.Author != sc.Owner}
		if t, ok := next[e.ID]; ok {
			v.Next = &t
		}
		if runs != nil {
			v.Runs = runs.Runs(cal.Calendar, e.ID)
		}
		out = append(out, v)
	}
	return out, paused, nil
}

// ScheduleSet adds a routine to a session's calendar, or changes one. bySession
// is the session's own schedule tool; otherwise its owner wrote it (the apps).
// In Scala the change is signed as the session either way, which can tell them
// apart no further than this agent can (ADR-099).
func (m *Manager) ScheduleSet(s *Session, r Routine, bySession bool) (string, error) {
	cal, err := m.calendarOf(s)
	if err != nil {
		return "", err
	}
	e, err := r.event()
	if err != nil {
		return "", err
	}
	e.Author = m.Schedules.Owner
	if bySession {
		e.Author = cal.Self
	}
	return m.Schedules.Cal.Put(cal.Calendar, e)
}

// ScheduleRemove removes a routine from a session's calendar.
func (m *Manager) ScheduleRemove(s *Session, id string) error {
	cal, err := m.calendarOf(s)
	if err != nil {
		return err
	}
	return m.Schedules.Cal.Delete(cal.Calendar, id)
}

// Schedules is this machine's: Scala, the owner it trusts, and which calendar
// is whose.
type Schedules struct {
	Cal Calendar
	// Owner is the owner's main Scala address (loam:main): every schedule's
	// owner must be it.
	Owner string
	// TZ the routines' times are in ("" for this machine's).
	TZ string
	// Sessions: session name → its calendar and the address Scala derived for
	// it there.
	Sessions map[string]SessionCalendar
	// Per session and day: at most this many runs that wake the model, and
	// no run once its usage that day has cost this much (0: no limit).
	MaxWakesPerDay int
	MaxCostPerDay  float64
	// QuietFrom and QuietTo are hours (0–23) when nothing runs; equal for none.
	QuietFrom, QuietTo int
	// Local: no Scala; every session has a calendar the agent keeps itself
	// (schedulelocal.go, ADR-099), and Sessions is not used.
	Local bool
}

// SessionCalendar is a session's calendar and its own address in it.
type SessionCalendar struct {
	Calendar string `json:"calendar"`
	Self     string `json:"self"`
}

// runnable says why a calendar cannot be run from, or nil. Each rule closes
// a way for someone other than the owner and the session to schedule work.
func (sc *Schedules) runnable(st CalState, self string) error {
	switch {
	case sc.Owner == "" || st.Owner != sc.Owner:
		return fmt.Errorf("its owner is not the one this machine trusts")
	case st.Open || st.Collab:
		return errors.New("it is open to others: only a closed calendar is run")
	case len(st.Invites) > 0:
		return errors.New("it has an invite nobody has claimed yet, which whoever has the link could")
	}
	if len(st.Roles) != 1 || st.Roles[self] != "editor" {
		return errors.New("someone besides the owner and this session can write to it")
	}
	return nil
}

// changesBy is what changed between two states that the owner did not do,
// in words, for him (ADR-064: from the state, not from the tool, so a change
// made by anything holding the key is told too).
func changesBy(owner string, before, after CalState) []string {
	var out []string
	if after.MetaAuthor != owner && (before.Name != after.Name || before.Open != after.Open || before.Collab != after.Collab ||
		before.Meta != after.Meta || before.MetaAuthor != after.MetaAuthor) {
		out = append(out, "the calendar's name, fields or who may join it changed")
	}
	if !sameRoles(before, after) {
		out = append(out, "who may write to it changed")
	}
	old := map[string]CalEvent{}
	for _, e := range before.Events {
		old[e.ID] = e
	}
	seen := map[string]bool{}
	for _, e := range after.Events {
		seen[e.ID] = true
		o, had := old[e.ID]
		switch {
		case e.Author == owner:
		case !had:
			out = append(out, fmt.Sprintf("added %q", e.Title))
		case !sameEvent(o, e):
			out = append(out, fmt.Sprintf("changed %q", e.Title))
		}
	}
	for _, e := range before.Events {
		if !seen[e.ID] {
			out = append(out, fmt.Sprintf("removed %q", e.Title))
		}
	}
	return out
}

func sameRoles(a, b CalState) bool {
	if len(a.Roles) != len(b.Roles) || len(a.Invites) != len(b.Invites) {
		return false
	}
	for k, v := range a.Roles {
		if b.Roles[k] != v {
			return false
		}
	}
	return true
}

func sameEvent(a, b CalEvent) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// scheduleState is what the runner keeps per session between ticks.
type scheduleState struct {
	Last    time.Time            `json:"last"`    // the end of the last window looked at
	Seen    *CalState            `json:"seen"`    // the state last compared
	Done    map[string]time.Time `json:"done"`    // eventID@occ → when it ran
	Outputs map[string]string    `json:"outputs"` // eventID → its checks' last output, hashed
	Paused  string               `json:"paused"`  // why it is not run, as last said
	Day     string               `json:"day"`
	Wakes   int                  `json:"wakes"`
}

func (m *Manager) schedulePath(session string) string {
	return filepath.Join(m.dir, "schedules", session+".json")
}

func (m *Manager) loadSchedule(session string) *scheduleState {
	st := &scheduleState{Done: map[string]time.Time{}, Outputs: map[string]string{}}
	if b, err := os.ReadFile(m.schedulePath(session)); err == nil {
		json.Unmarshal(b, st)
	}
	if st.Done == nil {
		st.Done = map[string]time.Time{}
	}
	if st.Outputs == nil {
		st.Outputs = map[string]string{}
	}
	return st
}

func (m *Manager) saveSchedule(session string, st *scheduleState) {
	os.MkdirAll(filepath.Dir(m.schedulePath(session)), 0o700)
	b, _ := json.Marshal(st)
	tmp := m.schedulePath(session) + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, m.schedulePath(session))
	}
}

// ScheduleTick looks at every session's calendar once: what changed, and what
// is due between the last tick and now.
func (m *Manager) ScheduleTick(now time.Time) {
	sc := m.Schedules
	if sc == nil || sc.Cal == nil {
		return
	}
	names := make([]string, 0, len(sc.Sessions))
	if sc.Local {
		for _, in := range m.List() {
			names = append(names, in.Name)
		}
	} else {
		for n := range sc.Sessions {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		s, ok := m.Get(name)
		if !ok {
			continue
		}
		cal, err := m.calendarOf(s)
		if err != nil {
			continue
		}
		m.scheduleSession(s, cal, now)
	}
}

func (m *Manager) scheduleSession(s *Session, cal SessionCalendar, now time.Time) {
	sc := m.Schedules
	m.schedMu.Lock()
	defer m.schedMu.Unlock()
	st := m.loadSchedule(s.Name())
	defer m.saveSchedule(s.Name(), st)
	state, err := sc.Cal.State(cal.Calendar)
	if err != nil {
		m.log.Warn("schedule: the calendar could not be read", "session", s.Name(), "err", err)
		return
	}
	if st.Seen != nil {
		if ch := changesBy(sc.Owner, *st.Seen, state); len(ch) > 0 {
			s.mu.Lock()
			s.record("schedule", "schedule", map[string]any{"changed": ch})
			s.mu.Unlock()
		}
	}
	st.Seen = &state
	if why := sc.runnable(state, cal.Self); why != nil {
		if st.Paused != why.Error() {
			st.Paused = why.Error()
			s.mu.Lock()
			s.record("schedule", "schedule", map[string]any{"paused": "nothing in its schedule runs: " + st.Paused})
			s.mu.Unlock()
		}
		st.Last = now
		return
	}
	if st.Paused != "" {
		st.Paused = ""
		s.mu.Lock()
		s.record("schedule", "schedule", map[string]any{"resumed": true})
		s.mu.Unlock()
	}
	from := st.Last
	if from.IsZero() || now.Sub(from) > 24*time.Hour {
		// First look, or the agent was off: not a day of missed runs at once.
		from = now.Add(-10 * time.Minute)
	}
	st.Last = now
	occs, err := sc.Cal.Due(cal.Calendar, from, now, sc.TZ)
	if err != nil {
		m.log.Warn("schedule: what is due could not be read", "session", s.Name(), "err", err)
		return
	}
	byID := map[string]CalEvent{}
	for _, e := range state.Events {
		byID[e.ID] = e
	}
	for _, o := range occs {
		e, ok := byID[o.EventID]
		key := o.EventID + "@" + o.At.UTC().Format(time.RFC3339)
		if !ok || !st.Done[key].IsZero() || !e.enabled() {
			continue
		}
		st.Done[key] = now
		rec := m.runRoutine(s, sc, st, e, now)
		rec.Occ = o.At
		if err := sc.Cal.PostRun(cal.Calendar, e.ID, rec); err != nil {
			m.log.Warn("schedule: a run could not be written back", "session", s.Name(), "err", err)
		}
	}
	// Keep a month of what ran.
	for k, t := range st.Done {
		if now.Sub(t) > 31*24*time.Hour {
			delete(st.Done, k)
		}
	}
}

// runRoutine runs one occurrence: its checks, and the model if they saw
// something new or it has none.
func (m *Manager) runRoutine(s *Session, sc *Schedules, st *scheduleState, e CalEvent, now time.Time) RunRecord {
	return m.runRoutineAs(s, sc, st, e, now, false)
}

// runRoutineAs runs one; asked is the owner's "run now": it wakes the session
// even when the checks saw nothing new, outside quiet hours and past the day's
// caps, as he asked for it. Who wrote the checks still decides whether they
// run.
func (m *Manager) runRoutineAs(s *Session, sc *Schedules, st *scheduleState, e CalEvent, now time.Time, asked bool) RunRecord {
	rec := RunRecord{Ran: now, Changed: true}
	day := now.Format("2006-01-02")
	if st.Day != day {
		st.Day, st.Wakes = day, 0
	}
	if sc.quiet(now) && !asked {
		rec.Result = "quiet hours: not run"
		return rec
	}
	checks := e.text("checks")
	caged := s.Info().Cage != nil
	diff := ""
	if checks != "" {
		// Checks run with no model in the loop. In a cage, whoever wrote
		// them; outside one, they would be the owner's shell, so only his.
		if !caged && e.Author != sc.Owner {
			checks = ""
			s.mu.Lock()
			s.record("schedule", "schedule", map[string]any{"routine": e.Title,
				"note": "its checks were written by the session, which is not caged: they do not run; the prompt alone does"})
			s.mu.Unlock()
		}
	}
	if checks != "" {
		timeout := time.Duration(e.number("timeoutMin")) * time.Minute
		if timeout <= 0 || timeout > 30*time.Minute {
			timeout = 5 * time.Minute
		}
		out, err := m.runChecks(s, checks, timeout)
		if err != nil {
			out += "\n(the checks failed: " + err.Error() + ")"
		}
		h := sha256.Sum256([]byte(out))
		sum := hex.EncodeToString(h[:])
		if st.Outputs[e.ID] == sum && !asked {
			rec.Changed = false
			rec.Result = "checks ran: nothing changed"
			return rec
		}
		st.Outputs[e.ID] = sum
		diff = out
	}
	prompt := e.text("prompt")
	if prompt == "" && diff == "" {
		rec.Result = "nothing to ask: no prompt"
		return rec
	}
	if sc.MaxWakesPerDay > 0 && st.Wakes >= sc.MaxWakesPerDay && !asked {
		rec.Result = fmt.Sprintf("not woken: %d runs today already", st.Wakes)
		return rec
	}
	if limit := sc.MaxCostPerDay; limit > 0 && !asked {
		if spent := m.costToday(s.Name(), day); spent >= limit {
			rec.Result = fmt.Sprintf("not woken: $%.2f spent today, the limit is $%.2f", spent, limit)
			return rec
		}
	}
	if c := e.number("maxCost"); c > 0 && !asked {
		if spent := m.costToday(s.Name(), day); spent >= c {
			rec.Result = fmt.Sprintf("not woken: $%.2f spent today, this routine's limit is $%.2f", spent, c)
			return rec
		}
	}
	text := "[scheduled: " + e.Title + "]"
	if prompt != "" {
		text += "\n" + prompt
	}
	if diff != "" {
		if len(diff) > 6000 {
			diff = diff[:6000] + "\n…(cut)"
		}
		if asked {
			text += "\n\nRun now, at your owner's asking. Its checks found this:\n```\n" + diff + "\n```"
		} else {
			text += "\n\nIts checks found this, which differs from last time:\n```\n" + diff + "\n```"
		}
	}
	// A run's id is its routine and minute, so a tick seen twice sends it
	// once; "run now" is asked for each time, to the second.
	msgID := "sched-" + e.ID + "-" + now.UTC().Format("20060102T1504")
	if asked {
		msgID = "sched-" + e.ID + "-now-" + now.UTC().Format("20060102T150405.000")
	}
	if _, err := s.SendID(text, "schedule", msgID); err != nil {
		rec.Result = "could not wake it: " + err.Error()
		return rec
	}
	st.Wakes++
	rec.Woke = true
	rec.Result = "woken"
	return rec
}

func (sc *Schedules) quiet(now time.Time) bool {
	if sc.QuietFrom == sc.QuietTo {
		return false
	}
	h := now.Hour()
	if sc.QuietFrom < sc.QuietTo {
		return h >= sc.QuietFrom && h < sc.QuietTo
	}
	return h >= sc.QuietFrom || h < sc.QuietTo
}

func (m *Manager) costToday(session, day string) float64 {
	var c float64
	for _, u := range m.Usage(day) {
		if u.Session == session && u.Day == day {
			c += u.CostUSD
		}
	}
	return c
}

// runChecks runs a routine's commands in the session's cage, or its folder
// for one that is not caged, and returns what they wrote.
func (m *Manager) runChecks(s *Session, checks string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(m.ctx, timeout)
	defer cancel()
	if m.checkRunner != nil {
		return m.checkRunner(ctx, s, checks)
	}
	s.mu.Lock()
	cage := s.cage
	s.mu.Unlock()
	if cage != nil {
		r, err := m.prepareCage(s, m.binOf(s.harness.Name()))
		if err != nil {
			return "", err
		}
		return r.c.run(ctx, "exec", "-w", s.dir, cage.Container, "sh", "-c", checks)
	}
	cmd := exec.CommandContext(ctx, "sh", "-c", checks)
	cmd.Dir = s.dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// ScheduleConfig is this machine's schedules file (ADR-064): where its Scala
// session is, the owner it trusts, and which calendar is whose. Kept by the
// owner; written when a session is given a schedule.
type ScheduleConfig struct {
	Logosctl       string                     `json:"logosctl"`  // the program; "logosctl" on the PATH
	ScalaDir       string                     `json:"scala_dir"` // its isolated session: home/ and cfg/ under it
	Owner          string                     `json:"owner"`     // the owner's main Scala address
	TZ             string                     `json:"tz"`
	Sessions       map[string]SessionCalendar `json:"sessions"`
	MaxWakesPerDay int                        `json:"max_wakes_per_day"`
	MaxCostPerDay  float64                    `json:"max_cost_per_day"`
	QuietFrom      int                        `json:"quiet_from"`
	QuietTo        int                        `json:"quiet_to"`
}

// LoadSchedules reads the schedules file; nil, nil when there is none.
func LoadSchedules(path string, env []string) (*Schedules, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c ScheduleConfig
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if c.Owner == "" || c.ScalaDir == "" {
		return nil, fmt.Errorf("%s: owner and scala_dir are needed", path)
	}
	bin := c.Logosctl
	if bin == "" {
		bin = "logosctl"
	}
	var keep []string
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "HOME", "LOGOSCTL_CONFIG_DIR", "QT_QPA_PLATFORM":
		default:
			keep = append(keep, kv)
		}
	}
	keep = append(keep, "HOME="+filepath.Join(c.ScalaDir, "home"), "LOGOSCTL_CONFIG_DIR="+filepath.Join(c.ScalaDir, "cfg"),
		"QT_QPA_PLATFORM=offscreen")
	return &Schedules{Cal: &ScalaCtl{Bin: bin, Env: keep}, Owner: c.Owner, TZ: c.TZ, Sessions: c.Sessions,
		MaxWakesPerDay: c.MaxWakesPerDay, MaxCostPerDay: c.MaxCostPerDay, QuietFrom: c.QuietFrom, QuietTo: c.QuietTo}, nil
}

// ScheduleRunNow runs one of a session's routines now, at its owner's asking
// (ADR-099), and writes the run back as any other.
func (m *Manager) ScheduleRunNow(s *Session, id string) (RunRecord, error) {
	cal, err := m.calendarOf(s)
	if err != nil {
		return RunRecord{}, err
	}
	sc := m.Schedules
	state, err := sc.Cal.State(cal.Calendar)
	if err != nil {
		return RunRecord{}, err
	}
	if why := sc.runnable(state, cal.Self); why != nil {
		return RunRecord{}, fmt.Errorf("nothing in its schedule runs: %w", why)
	}
	for _, e := range state.Events {
		if e.ID != id {
			continue
		}
		m.schedMu.Lock()
		st := m.loadSchedule(s.Name())
		now := time.Now()
		rec := m.runRoutineAs(s, sc, st, e, now, true)
		rec.Occ = now
		m.saveSchedule(s.Name(), st)
		m.schedMu.Unlock()
		if err := sc.Cal.PostRun(cal.Calendar, e.ID, rec); err != nil {
			m.log.Warn("schedule: a run could not be written back", "session", s.Name(), "err", err)
		}
		return rec, nil
	}
	return RunRecord{}, fmt.Errorf("no routine %q", id)
}

// RunSchedules ticks every minute until ctx ends.
func (m *Manager) RunSchedules(ctx context.Context) {
	if m.Schedules == nil {
		return
	}
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	m.ScheduleTick(time.Now())
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			m.ScheduleTick(now)
		}
	}
}
