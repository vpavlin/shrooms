package agent

// Routines kept by the agent itself (ADR-099): a calendar per session in a
// file beside its other state, for a machine without Scala. The runner in
// schedule.go is the same for both; only where the routines are kept differs.
//
// The owner is whoever reaches the agent as its user (the apps, this
// machine's CLI); the session is its schedule tool, which says which session
// it is. That is honest attribution, not proof: an uncaged session runs as the
// owner and could call the API as him. It is enough for what it guards, which
// is a session talked into adding checks that would run unattended (their
// checks do not run until the owner saves the routine himself).

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// LocalOwner is the owner of every local calendar, as their events' Author
// says it.
const LocalOwner = "owner"

// localSelf is a session's address in its local calendar.
func localSelf(session string) string { return "session:" + session }

// LocalCalendar keeps each session's routines in dir/<session>.routines.json.
type LocalCalendar struct {
	Dir string
	mu  sync.Mutex
}

type localFile struct {
	Events []CalEvent             `json:"events"`
	Runs   map[string][]RunRecord `json:"runs"` // eventID → its last runs, newest last
}

// keptRuns is how many runs of a routine its file remembers.
const keptRuns = 20

func (c *LocalCalendar) path(cal string) string {
	return filepath.Join(c.Dir, cal+".routines.json")
}

func (c *LocalCalendar) read(cal string) (localFile, error) {
	f := localFile{Runs: map[string][]RunRecord{}}
	b, err := os.ReadFile(c.path(cal))
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return f, fmt.Errorf("%s: %w", c.path(cal), err)
	}
	if f.Runs == nil {
		f.Runs = map[string][]RunRecord{}
	}
	return f, nil
}

func (c *LocalCalendar) write(cal string, f localFile) error {
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp := c.path(cal) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.path(cal))
}

// State is the calendar as the runner checks it: closed, owned by the owner,
// with the session its one editor, always (nobody else can write the file).
func (c *LocalCalendar) State(cal string) (CalState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f, err := c.read(cal)
	if err != nil {
		return CalState{}, err
	}
	return CalState{ID: cal, Name: cal, Owner: LocalOwner, MetaAuthor: LocalOwner,
		Roles: map[string]string{localSelf(cal): "editor"}, Events: f.Events}, nil
}

// Due is every occurrence in (from, to], in the routine's own wall time: a
// daily one at 07:30 stays at 07:30 across a change to summer time.
func (c *LocalCalendar) Due(cal string, from, to time.Time, tz string) ([]Occurrence, error) {
	c.mu.Lock()
	f, err := c.read(cal)
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	loc := time.Local
	if tz != "" {
		if l, err := time.LoadLocation(tz); err == nil {
			loc = l
		}
	}
	var out []Occurrence
	for _, e := range f.Events {
		for _, at := range occurrences(e, from, to, loc) {
			out = append(out, Occurrence{EventID: e.ID, At: at})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}

// occurrences of one event in (from, to].
func occurrences(e CalEvent, from, to time.Time, loc *time.Location) []time.Time {
	start := e.Start.In(loc)
	if e.Recur == nil {
		if start.After(from) && !start.After(to) {
			return []time.Time{start}
		}
		return nil
	}
	iv := e.Recur.Interval
	if iv < 1 {
		iv = 1
	}
	var out []time.Time
	// Stepped from the start each time (not from the last occurrence), so a
	// monthly one on the 31st comes back to the 31st after a short month.
	for n := 0; n < 100000; n++ {
		var at time.Time
		switch e.Recur.Freq {
		case "daily":
			at = start.AddDate(0, 0, n*iv)
		case "weekly":
			at = start.AddDate(0, 0, 7*n*iv)
		case "monthly":
			at = start.AddDate(0, n*iv, 0)
		case "yearly":
			at = start.AddDate(n*iv, 0, 0)
		default:
			return out
		}
		if at.After(to) || (!e.Recur.Until.IsZero() && at.After(e.Recur.Until)) {
			break
		}
		if at.After(from) {
			out = append(out, at)
		}
	}
	return out
}

// PostRun keeps a run on its routine.
func (c *LocalCalendar) PostRun(cal, eventID string, r RunRecord) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	f, err := c.read(cal)
	if err != nil {
		return err
	}
	runs := append(f.Runs[eventID], r)
	if len(runs) > keptRuns {
		runs = runs[len(runs)-keptRuns:]
	}
	f.Runs[eventID] = runs
	return c.write(cal, f)
}

// Put adds a routine or changes one; e.Author says who.
func (c *LocalCalendar) Put(cal string, e CalEvent) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f, err := c.read(cal)
	if err != nil {
		return "", err
	}
	if e.ID == "" {
		var b [6]byte
		rand.Read(b[:])
		e.ID = hex.EncodeToString(b[:])
		f.Events = append(f.Events, e)
		return e.ID, c.write(cal, f)
	}
	for i := range f.Events {
		if f.Events[i].ID == e.ID {
			f.Events[i] = e
			return e.ID, c.write(cal, f)
		}
	}
	return "", fmt.Errorf("no routine %q", e.ID)
}

// Delete removes a routine and its runs.
func (c *LocalCalendar) Delete(cal, eventID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	f, err := c.read(cal)
	if err != nil {
		return err
	}
	for i := range f.Events {
		if f.Events[i].ID == eventID {
			f.Events = append(f.Events[:i], f.Events[i+1:]...)
			delete(f.Runs, eventID)
			return c.write(cal, f)
		}
	}
	return fmt.Errorf("no routine %q", eventID)
}

// Runs is a routine's last runs, newest last.
func (c *LocalCalendar) Runs(cal, eventID string) []RunRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	f, _ := c.read(cal)
	return f.Runs[eventID]
}

// LocalSchedules is a machine's schedules when it has no Scala: every session
// has a calendar of its own, kept by the agent in dir.
func LocalSchedules(dir string) *Schedules {
	return &Schedules{Cal: &LocalCalendar{Dir: dir}, Owner: LocalOwner, Local: true, MaxWakesPerDay: 24}
}
