package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Event is one numbered entry in a session's history. A phone that was away
// asks for everything after the last number it saw.
type Event struct {
	Seq  uint64    `json:"seq"`
	Time time.Time `json:"time"`
	// Kind is one of:
	//   claude   a message from Claude Code, verbatim in Data
	//   message  a user turn sent from a device: {"text"}
	//   answer   a permission prompt answered: {"prompt","allow","message"}
	//   stopped  the process ended: {"reason"}
	//   partial  reply text as it is written: {"text"}. Live only — never
	//            kept or numbered (its Seq is the last real event's), since
	//            the whole message follows as a claude event.
	Kind string `json:"kind"`
	// By is the device that caused it, for message and answer.
	By   string          `json:"by,omitempty"`
	Data json.RawMessage `json:"data,omitempty"`
}

// State is what a session is doing.
type State string

const (
	Idle    State = "idle"    // nothing running, or a turn has finished
	Working State = "working" // a turn is in progress
	Waiting State = "waiting" // a permission prompt needs an answer
)

// Info is a session as the list shows it.
type Info struct {
	Name  string `json:"name"`
	Dir   string `json:"dir"`
	State State  `json:"state"`
	// Goal is the owner's goal its current turn runs under, so the apps can
	// say a permission prompt waits on the owner for that goal (ADR-096).
	Goal     string    `json:"goal,omitempty"`
	Pending  int       `json:"pending"`
	Running  bool      `json:"running"`
	LastSeq  uint64    `json:"last_seq"`
	LastTime time.Time `json:"last_time,omitempty"`

	// AutoApprove: nothing asks, as with --dangerously-skip-permissions.
	AutoApprove bool `json:"auto_approve"`
	// Context is how much of the model's context window the conversation
	// fills, as of the last reply: what decides when it will be compacted.
	ContextUsed   uint64 `json:"context_used,omitempty"`
	ContextWindow uint64 `json:"context_window,omitempty"`
	// Preview is the start of the last thing the model said.
	Preview string `json:"preview,omitempty"`
	// Model is the one the conversation runs on, as its harness names it.
	Model string `json:"model,omitempty"`
	// ModelSetting is the model chosen for it (SetModel), "" for the
	// harness's default on its machine.
	ModelSetting string `json:"model_setting,omitempty"`
	// TokensPerSecond is how fast its model wrote in its last turn: output
	// tokens over the time spent generating (rate.go); 0 when not known.
	TokensPerSecond float64 `json:"tokens_per_second,omitempty"`
	// Skills and Responsibilities are what it is for, as its owner set them
	// (ADR-063, roles.go).
	Skills           []Skill  `json:"skills,omitempty"`
	Responsibilities []string `json:"responsibilities,omitempty"`
	// Harness runs it ("claude", "pi"), and what that harness can do.
	Harness string `json:"harness"`
	Caps    Caps   `json:"caps"`
	// Starred sessions are listed first, above every machine's others. Kept
	// here, not in an app, so a star set on the phone shows in Basecamp.
	Starred bool `json:"starred,omitempty"`
	// TasksOpen and TasksStalled count the A2A tasks the session has, and of
	// them those it stopped making progress on (tasks.go).
	TasksOpen    int `json:"tasks_open,omitempty"`
	TasksStalled int `json:"tasks_stalled,omitempty"`
	// Tail is the last lines, oldest first, when the list was asked for
	// them (?tail=N): a glance at every agent at once (tail.go).
	Tail []string `json:"tail,omitempty"`
	// KeepRunning: the process is never stopped as idle, and is started
	// again when it ends — an agent that works on its own, from its
	// extensions (a heartbeat, a chat bridge), and not only when asked.
	KeepRunning bool `json:"keep_running,omitempty"`
	// Limited is set while the session cannot work for want of quota — the
	// subscription's limit reached, its key's allowance spent — and says
	// until when (limited.go).
	Limited *Limited `json:"limited,omitempty"`
	// AcceptCaged: it takes tasks from caged agents (ADR-044).
	AcceptCaged bool `json:"accept_caged"`
	// FreshByAgents: other agents may start it on a fresh conversation
	// (ADR-072).
	FreshByAgents bool `json:"fresh_by_agents"`
	// WhileWorking is what a message sent while it works does: "steer" (in
	// at its next step) or "queue" (after the turn); empty where its harness
	// cannot steer (ADR-097).
	WhileWorking string `json:"while_working,omitempty"`
	// AcceptFilesFrom: the agents it takes files from, MACHINE/SESSION or
	// MACHINE/*; FileRequests, those refused lately, for the apps to offer
	// (drop.go).
	AcceptFilesFrom []string `json:"accept_files_from,omitempty"`
	// AcceptCagedFrom: the caged agents it takes tasks from although
	// AcceptCaged is off, MACHINE/SESSION or MACHINE/*; TaskRequests, the
	// tasks held from others until the owner decides (cagedasks.go).
	AcceptCagedFrom []string  `json:"accept_caged_from,omitempty"`
	TaskRequests    []TaskAsk `json:"task_requests,omitempty"`
	// Meshes: the meshes it is there for, by this machine's labels; none is
	// all of them (meshes.go).
	Meshes       []string  `json:"meshes,omitempty"`
	FileRequests []FileAsk `json:"file_requests,omitempty"`
	// Cage is set for a session that runs in a container of its own, with
	// the image it is made from (cage.go).
	Cage *CageInfo `json:"cage,omitempty"`
	// Turns counts the turns that have ended: what the phone notifies on,
	// once each. The event count is no use for that — a session sends
	// progress, heartbeats and thinking while it waits on background work.
	Turns uint64 `json:"turns"`
}

// Session is one conversation in one directory.
type Session struct {
	// label is the session's name (Name), which a rename changes while
	// others read it.
	label   atomic.Pointer[string]
	dir     string
	m       *Manager
	harness Harness

	mu sync.Mutex
	// convID is the harness's own id for the conversation, to resume it by:
	// the session_id of its init message.
	convID   string
	events   []Event // in memory: the tail; the whole history is on disk
	seq      uint64
	subs     map[chan Event]struct{}
	pending  map[string]json.RawMessage // request_id → the can_use_tool request
	state    State
	proc     *proc
	lastUsed time.Time

	// Goals (ADR-096): the goal this session leads, if any; what its current
	// turn runs under, which the tasks it asks carry; and what the next turn
	// will, set by SendTurn.
	lead string
	turn TurnContext
	next *TurnContext

	autoApprove bool
	starred     bool
	keepRunning bool
	// cage: the session runs in a container of its own (cage.go); nil not.
	cage *Cage
	// cageGateway: its cage reaches its model through the gateway this
	// start (ADR-059); set by prepareCage, read by cageEnv.
	cageGateway bool
	// The model's speed: time spent generating this turn (from its stream's
	// pieces), and the last turn's output tokens per second (rate.go).
	genTime   time.Duration
	lastPiece time.Time
	tokRate   float64
	// acceptCaged: whether it takes tasks from caged agents; nil for the
	// default, which is yes for a caged session and no for one outside
	// (ADR-044).
	acceptCaged *bool
	acceptFiles []string // who it takes files from (drop.go)
	// acceptCagedFrom: caged agents it takes tasks from (cagedasks.go)
	acceptCagedFrom []string
	fileAsks        []FileAsk // senders refused lately
	meshes          []string  // the meshes it is there for; none is all (meshes.go)
	modelSet        string    // the model chosen for it; "" for its harness's default
	freshByAgents   bool      // other agents may start it fresh (ADR-072)
	queueWorking    bool      // messages sent while it works wait for the turn's end (ADR-097); steer otherwise
	autoContinues   int       // turns sent by themselves in a row after one ran out of output
	skills          []Skill   // what it is good at, as its owner set it (roles.go)
	duties          []string  // what it owns and may do without asking
	turns           uint64
	// ids are the device-made ids of messages and voice notes already taken,
	// so a device that sends again — it did not hear the answer, the
	// network went — does not send twice. The last maxIDs, loaded from the
	// log at start.
	ids     map[string]bool
	idOrder []string
	// voices are the voice notes taken, by id: where each is kept, and
	// whether it failed — what RetryVoice needs, and a failed one has.
	voices map[string]voiceNote
	// queued are the turns taken from devices that wait behind a voice note
	// still being transcribed, in the order they arrived: a message typed
	// after recording one is sent after it.
	queued    []*queuedTurn
	ctxUsed   uint64
	ctxWindow uint64
	preview   string
	model     string
}

// memoryEvents bounds what a session keeps in memory. Older events are on
// disk and served from there.
const memoryEvents = 2000

var validName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

// Manager owns every session on this machine.
type Manager struct {
	// FilesURL is the mesh's file server, where sessions publish (any server
	// that takes a PUT); "" serves published files from this agent itself
	// (publish.go, ADR-079). Port is the agent's port on its mesh addresses.
	FilesURL string
	Port     int
	log      *slog.Logger
	dir      string // state: sessions.json and one event log per session
	// usage is what the session logs say the model did, read incrementally
	// (Usage).
	usage usageCache
	// a2a holds what A2A needs between requests: each sender's rate and the
	// tasks cancelled (a2a.go).
	a2a a2aLimiter
	// tasks are the work asked of this machine's sessions (tasks.go), and
	// nudges how often each session was reminded of them (supervise.go).
	tasks  *taskStore
	goals  *goalStore
	nudges nudgeRate
	// credits are pay-as-you-go keys' standing (credits.go).
	credits struct {
		sync.Mutex
		c      []Credit
		points map[string][]creditPoint // each key's balances today, for the pace
	}
	// live is the newest subscription reading as Claude Code reports it,
	// kept as it happens so the session list can carry it (Limits).
	live struct {
		sync.Mutex
		l        *Limits
		readings []*Limits // reported since start, for the pace (forecast.go)
	}

	// harnesses this machine can run sessions of, by name, and the program
	// each is run as. Claude Code always; others when Register finds them.
	harnesses map[string]Harness
	bins      map[string]string

	// Self is shrooms-agent's own binary, given to sessions as their MCP
	// server (StartOptions.MCP); "" gives them none.
	Self string

	// IdleStop is how long a session's process may sit with nothing to do
	// before it is stopped. The conversation is kept and resumed by id.
	IdleStop time.Duration

	// Cages makes containers for caged sessions (cage.go); nil when this
	// machine has no podman. proxies are their sockets to this agent
	// (cageproxy.go), and Machines the mesh's machines they reach through
	// them, this one first.
	Cages    *Cages
	proxies  cageProxies
	Machines func() ([]Machine, error)
	agentAt  func(netip.Addr) string // tests: where an agent is
	// One renewal of the owner's Claude login at a time (claudeLogin).
	loginMu sync.Mutex
	// login: logging this machine's Claude Code in from the apps (login.go).
	login logins
	// Schedules are the sessions' calendars (schedule.go, ADR-064); nil
	// when this machine runs none. checkRunner: tests, where checks run.
	Schedules *Schedules
	// schedMu: one run at a time, the minute's tick or an owner's "run now",
	// so neither loses the other's record of what its checks last printed.
	schedMu     sync.Mutex
	checkRunner func(ctx context.Context, s *Session, checks string) (string, error)
	// Tests: the gateway's upstreams elsewhere, and its client (gateway.go).
	upstreamBase func(name string) string
	gatewayHTTP  *http.Client
	// Meshes are this machine's meshes, by label and address (meshes.go).
	Meshes func() []MeshInfo
	// Socket is this agent's own unix socket (local.go): how LocalAddr, this
	// machine without a mesh, is reached. DaemonSocket is the shrooms
	// daemon's, whether or not a daemon answers on it.
	Socket       string
	DaemonSocket string
	// Tasks an asker is waiting on right now (a blocking send), by id: it gets
	// the result as the reply, and is not sent a note of it too (asker.go).
	waiting sync.Map

	// STT transcribes voice notes; nil when this machine has no model.
	STT *Transcriber

	ctx context.Context

	mu       sync.Mutex
	sessions map[string]*Session
	// idleGrace overrides idleStopGrace; zero is the default.
	idleGrace time.Duration
}

type record struct {
	Name string `json:"name"`
	Dir  string `json:"dir"`
	// Harness is empty for Claude Code, which every session was before
	// there were others.
	Harness string `json:"harness,omitempty"`
	// ConvID is the harness's conversation id. Named for Claude Code, the
	// only harness when the registry was first written.
	ConvID          string   `json:"claude_id,omitempty"`
	AutoApprove     bool     `json:"auto_approve,omitempty"`
	Starred         bool     `json:"starred,omitempty"`
	KeepRunning     bool     `json:"keep_running,omitempty"`
	Cage            *Cage    `json:"cage,omitempty"`
	AcceptCaged     *bool    `json:"accept_caged,omitempty"`
	AcceptFiles     []string `json:"accept_files_from,omitempty"`
	AcceptCagedFrom []string `json:"accept_caged_from,omitempty"`
	FreshByAgents   bool     `json:"fresh_by_agents,omitempty"`
	QueueWorking    bool     `json:"queue_while_working,omitempty"`
	Meshes          []string `json:"meshes,omitempty"`
	ModelSet        string   `json:"model_setting,omitempty"`
	Skills          []Skill  `json:"skills,omitempty"`
	Duties          []string `json:"responsibilities,omitempty"`
}

// NewManager loads the sessions kept in stateDir.
func NewManager(ctx context.Context, log *slog.Logger, stateDir, claudeBin string) (*Manager, error) {
	if err := os.MkdirAll(filepath.Join(stateDir, "events"), 0o700); err != nil {
		return nil, err
	}
	m := &Manager{log: log, dir: stateDir, IdleStop: 30 * time.Minute,
		harnesses: map[string]Harness{}, bins: map[string]string{},
		ctx: ctx, sessions: map[string]*Session{}}
	m.Register(Claude{}, claudeBin)
	b, err := os.ReadFile(m.registryPath())
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		var recs []record
		if err := json.Unmarshal(b, &recs); err != nil {
			return nil, fmt.Errorf("%s: %w", m.registryPath(), err)
		}
		for _, r := range recs {
			h, ok := m.harnesses[r.Harness]
			if r.Harness == "" {
				h, ok = Claude{}, true
			}
			if !ok {
				// Registered later, when its program is found; until then the
				// session is listed and its history readable, and starting it
				// says what is missing.
				h = missingHarness{name: r.Harness}
			}
			s := m.newSession(r.Name, r.Dir, h)
			s.convID = r.ConvID
			s.autoApprove = r.AutoApprove
			s.starred = r.Starred
			s.keepRunning = r.KeepRunning
			s.cage = r.Cage
			s.acceptCaged = r.AcceptCaged
			s.acceptFiles = r.AcceptFiles
			s.acceptCagedFrom = r.AcceptCagedFrom
			s.meshes = r.Meshes
			s.modelSet = r.ModelSet
			s.freshByAgents = r.FreshByAgents
			s.queueWorking = r.QueueWorking
			s.skills, s.duties = r.Skills, r.Duties
			s.loadEvents()
			m.sessions[r.Name] = s
		}
	}
	if m.tasks, err = openTaskStore(stateDir); err != nil {
		return nil, err
	}
	if m.goals, err = openGoalStore(stateDir); err != nil {
		return nil, err
	}
	// The goals each session leads, as they were (ADR-096).
	for _, g := range m.goals.list() {
		if s, ok := m.sessions[g.Session]; ok && (g.State == GoalWorking || g.State == GoalProposedDone) && s.lead == "" {
			s.lead = g.ID
		}
	}
	// Cleared working directories past their keeping (ADR-072).
	m.pruneArchive(time.Now())
	// And files sent to sessions past theirs (ADR-078).
	go m.keepUploads()
	go m.reap()
	go m.keepAlive(keepAliveEvery)
	go m.supervise(superviseEvery)
	// The logs read once now, in the background: the session list carries
	// the newest subscription reading (Limits), and after a restart that is
	// in the logs until Claude Code reports again. Later reads take only
	// what the logs gained.
	go m.Usage("9999-12-31")
	return m, nil
}

func (m *Manager) registryPath() string { return filepath.Join(m.dir, "sessions.json") }

// Register adds a harness this machine can run sessions of, run as bin.
// Sessions of it loaded before it was registered take it up.
func (m *Manager) Register(h Harness, bin string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.harnesses[h.Name()] = h
	m.bins[h.Name()] = bin
	for _, s := range m.sessions {
		s.mu.Lock()
		if mh, ok := s.harness.(missingHarness); ok && mh.name == h.Name() {
			s.harness = h
		}
		s.mu.Unlock()
	}
}

// HarnessInfo is a harness as the apps are told of it.
type HarnessInfo struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	Caps  Caps   `json:"caps"`
	// CagedOnly: not installed on this machine, offered because a cage
	// brings its own (pi, from the workbench image; ADR-094). A machine with
	// only Basecamp and podman runs pi this way.
	CagedOnly bool `json:"caged_only,omitempty"`
}

// Harnesses lists those this machine can run, Claude Code first.
func (m *Manager) Harnesses() []HarnessInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []HarnessInfo{}
	for _, h := range m.harnesses {
		out = append(out, HarnessInfo{Name: h.Name(), Title: h.Title(), Caps: h.Caps(), CagedOnly: m.bins[h.Name()] == ""})
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Name == "claude") != (out[j].Name == "claude") {
			return out[i].Name == "claude"
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func (m *Manager) newSession(name, dir string, h Harness) *Session {
	s := &Session{dir: dir, m: m, harness: h, subs: map[chan Event]struct{}{}, ids: map[string]bool{}, voices: map[string]voiceNote{},
		pending: map[string]json.RawMessage{}, state: Idle}
	s.label.Store(&name)
	return s
}

// Name is what the session is called now.
func (s *Session) Name() string { return *s.label.Load() }

// Rename gives a session another name. Its log moves with it; files sent to
// it stay where they were kept, since its messages name them by path. The
// process goes on undisturbed, and devices following it are told by a
// "renamed" event.
func (m *Manager) Rename(old, name, by string) (Info, error) {
	if !validName.MatchString(name) {
		return Info{}, fmt.Errorf("a session name is letters, digits, dot, dash and underscore: %q", name)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[old]
	if !ok {
		return Info{}, fmt.Errorf("no session called %q", old)
	}
	if name == old {
		return s.Info(), nil
	}
	if _, taken := m.sessions[name]; taken {
		return Info{}, fmt.Errorf("there is a session called %q already", name)
	}
	s.mu.Lock()
	from := s.eventsPath()
	to := filepath.Join(m.dir, "events", name+".jsonl")
	if err := os.Rename(from, to); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.mu.Unlock()
		return Info{}, err
	}
	s.label.Store(&name)
	delete(m.sessions, old)
	m.sessions[name] = s
	m.renameTasks(old, name)
	s.record("renamed", by, map[string]string{"from": old, "to": name})
	s.mu.Unlock()
	if err := m.save(); err != nil {
		return Info{}, err
	}
	return s.Info(), nil
}

// save writes the registry. Called with m.mu held.
func (m *Manager) save() error {
	recs := make([]record, 0, len(m.sessions))
	for _, s := range m.sessions {
		s.mu.Lock()
		r := record{Name: s.Name(), Dir: s.dir, ConvID: s.convID, AutoApprove: s.autoApprove, Starred: s.starred,
			KeepRunning: s.keepRunning, Cage: s.cage, AcceptCaged: s.acceptCaged, AcceptFiles: s.acceptFiles, AcceptCagedFrom: s.acceptCagedFrom, Meshes: s.meshes, ModelSet: s.modelSet, FreshByAgents: s.freshByAgents, QueueWorking: s.queueWorking,
			Skills: s.skills, Duties: s.duties}
		if s.harness.Name() != "claude" {
			r.Harness = s.harness.Name()
		}
		recs = append(recs, r)
		s.mu.Unlock()
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].Name < recs[j].Name })
	b, err := json.MarshalIndent(recs, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.registryPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.registryPath())
}

// Create adds a Claude Code session for a directory.
func (m *Manager) Create(name, dir string) (Info, error) { return m.CreateWith(name, dir, "claude") }

// CreateWith adds a session of the named harness for a directory.
func (m *Manager) CreateWith(name, dir, harness string) (Info, error) {
	return m.CreateCaged(name, dir, harness, nil)
}

// CreateCaged adds a session that runs in a cage (cage.go) when cage is not
// nil: in the image it names, or the machine's.
func (m *Manager) CreateCaged(name, dir, harness string, cage *Cage) (Info, error) {
	if harness == "" {
		harness = "claude"
	}
	if !validName.MatchString(name) {
		return Info{}, fmt.Errorf("a session name is letters, digits, dot, dash and underscore: %q", name)
	}
	// "~" is this machine's home: a phone cannot know where that is, and
	// shrooms-agent runs as the user whose home it is.
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return Info{}, err
		}
		dir = filepath.Join(home, strings.TrimPrefix(dir, "~"))
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Info{}, err
	}
	// A directory that is not there yet is made — a new project started
	// from the phone — but only once the rest of the request is known to
	// be good, so a refused one leaves nothing behind.
	st, err := os.Stat(abs)
	missing := errors.Is(err, fs.ErrNotExist)
	if !missing && (err != nil || !st.IsDir()) {
		return Info{}, fmt.Errorf("%s is not a directory on this machine", abs)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.harnesses[harness]
	if !ok {
		return Info{}, fmt.Errorf("this machine has no %q to run sessions with", harness)
	}
	if _, ok := m.sessions[name]; ok {
		return Info{}, fmt.Errorf("there is already a session called %q", name)
	}
	if cage == nil && m.bins[harness] == "" {
		return Info{}, fmt.Errorf("%s is not installed on this machine: it runs here only in a cage, which brings its own", harness)
	}
	if cage != nil {
		// Before the podman check: whether a harness can be caged at all does
		// not depend on this machine having podman.
		if err := cageableHarness(h); err != nil {
			return Info{}, err
		}
		if m.Cages == nil {
			return Info{}, errors.New("this machine has no podman to cage sessions with")
		}
		if cage.Sealed {
			if err := m.canSeal(harness, dir); err != nil {
				return Info{}, err
			}
		}
		cage = newCage(cage, name)
		// The image, if it is ours and not here yet, while the first message
		// is being written.
		m.Cages.Prepare(m.Cages.image(cage), m.log.Info)
	}
	if missing {
		if err := os.MkdirAll(abs, 0o755); err != nil {
			return Info{}, fmt.Errorf("making %s: %w", abs, err)
		}
	}
	s := m.newSession(name, abs, h)
	s.cage = cage
	m.sessions[name] = s
	if err := m.save(); err != nil {
		delete(m.sessions, name)
		return Info{}, err
	}
	return s.Info(), nil
}

// Get returns a session by name.
func (m *Manager) Get(name string) (*Session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[name]
	return s, ok
}

// List returns every session, by name.
func (m *Manager) List() []Info {
	m.mu.Lock()
	ss := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		ss = append(ss, s)
	}
	m.mu.Unlock()
	open, stalled := map[string]int{}, map[string]int{}
	if m.tasks != nil {
		for _, t := range m.tasks.list("") {
			if t.open() {
				open[t.Session]++
				if t.Stalled {
					stalled[t.Session]++
				}
			}
		}
	}
	plan, credits, now := m.limitsNow(), m.Credits(), time.Now()
	out := make([]Info, 0, len(ss))
	for _, s := range ss {
		in := s.Info()
		in.TasksOpen, in.TasksStalled = open[in.Name], stalled[in.Name]
		in.Limited = limitedFor(in.Harness, in.Model, plan, credits, now)
		out = append(out, in)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Remove stops a session and forgets it. Its event log is deleted; the
// Claude Code transcript stays where Claude Code keeps it.
func (m *Manager) Remove(name string) error {
	m.mu.Lock()
	s, ok := m.sessions[name]
	if ok {
		delete(m.sessions, name)
	}
	err := m.save()
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("no session called %q", name)
	}
	s.stop()
	os.Remove(s.eventsPath())
	if s.cage != nil && m.Cages != nil {
		m.stopCageProxy(s.cage.Container)
		m.Cages.remove(s.cage.Container, m.dir)
	}
	return err
}

// reap stops processes that have been idle longer than IdleStop.
func (m *Manager) reap() {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case now := <-t.C:
			m.mu.Lock()
			ss := make([]*Session, 0, len(m.sessions))
			for _, s := range m.sessions {
				ss = append(ss, s)
			}
			m.mu.Unlock()
			for _, s := range ss {
				s.stopIfIdle(now, m.IdleStop)
			}
		}
	}
}

// keepAliveEvery is how often sessions kept running are checked for a process
// that has ended: how soon one comes back, and how often one that cannot start
// is tried again.
var keepAliveEvery = 15 * time.Second

// keepAlive starts the processes of sessions kept running that have none —
// after the agent starts, or after one ended.
func (m *Manager) keepAlive(every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-t.C:
			m.mu.Lock()
			ss := make([]*Session, 0, len(m.sessions))
			for _, s := range m.sessions {
				ss = append(ss, s)
			}
			m.mu.Unlock()
			for _, s := range ss {
				s.mu.Lock()
				if s.keepRunning && s.proc == nil {
					if err := s.ensureRunning(); err != nil {
						m.log.Warn("could not start a session kept running", "session", s.Name(), "err", err)
					}
				}
				s.mu.Unlock()
			}
		}
	}
}

func (s *Session) eventsPath() string {
	return filepath.Join(s.m.dir, "events", s.Name()+".jsonl")
}

// Info reports the session for the list.
func (s *Session) Info() Info {
	// Before the session's lock: the task store has its own, and is never
	// taken inside this one.
	var asks []TaskAsk
	if s.m != nil && s.m.tasks != nil {
		asks = s.m.taskAsks(s.Name())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	in := Info{TaskRequests: asks, Name: s.Name(), Dir: s.dir, State: s.state, Pending: len(s.pending), Goal: s.turn.Goal,
		Running: s.proc != nil, LastSeq: s.seq, AutoApprove: s.autoApprove,
		ContextUsed: s.ctxUsed, ContextWindow: s.ctxWindow, Preview: s.preview, Model: s.model,
		Harness: s.harness.Name(), Caps: s.harness.Caps(), Starred: s.starred, Turns: s.turns,
		KeepRunning: s.keepRunning, AcceptCaged: s.acceptsCaged(), FreshByAgents: s.freshByAgents, WhileWorking: s.whileWorking(),
		AcceptFilesFrom: append([]string(nil), s.acceptFiles...), FileRequests: append([]FileAsk(nil), s.fileAsks...),
		AcceptCagedFrom: append([]string(nil), s.acceptCagedFrom...),
		Meshes:          append([]string(nil), s.meshes...), ModelSetting: s.modelSet, TokensPerSecond: s.tokRate,
		Skills: append([]Skill(nil), s.skills...), Responsibilities: append([]string(nil), s.duties...)}
	if s.cage != nil {
		in.Cage = &CageInfo{Image: s.cage.Image, Nix: s.cage.Nix, GitHub: s.cage.GitHub, Shared: s.sharedFor(), Sealed: s.cage.Sealed, Outbox: s.cage.Outbox,
			Memory: s.cage.Memory, CPUs: s.cage.CPUs}
		if s.m.Cages != nil {
			in.Cage.MachineMemory, in.Cage.MachineCPUs = s.m.Cages.Memory, s.m.Cages.CPUs
		}
		if in.Cage.Image == "" && s.m.Cages != nil {
			in.Cage.Image = s.m.Cages.Image
		}
	}
	if n := len(s.events); n > 0 {
		in.LastTime = s.events[n-1].Time
	}
	return in
}

func (s *Session) loadEvents() {
	f, err := os.Open(s.eventsPath())
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		var e Event
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		s.seq = e.Seq
		if e.Kind == "claude" {
			s.observe(e.Data)
		}
		if e.Kind == "message" || e.Kind == "voice" {
			var d struct{ ID, Path, Status, Voice string }
			json.Unmarshal(e.Data, &d)
			s.remember(d.ID)
			switch {
			case e.Kind == "voice" && d.ID != "":
				s.voices[d.ID] = voiceNote{path: d.Path, failed: d.Status == "failed"}
			case e.Kind == "message" && d.Voice != "" && d.ID != "":
				s.voices[d.ID] = voiceNote{path: d.Voice}
			}
		}
		s.events = append(s.events, e)
		if len(s.events) > memoryEvents {
			s.events = s.events[len(s.events)-memoryEvents:]
		}
	}
}

// record appends an event, writes it to disk, and hands it to every listener.
// Called with s.mu held.
func (s *Session) record(kind, by string, data any) Event {
	var raw json.RawMessage
	switch d := data.(type) {
	case nil:
	case json.RawMessage:
		raw = d
	default:
		raw, _ = json.Marshal(d)
	}
	s.seq++
	e := Event{Seq: s.seq, Time: time.Now(), Kind: kind, By: by, Data: raw}
	s.events = append(s.events, e)
	if len(s.events) > memoryEvents {
		s.events = s.events[len(s.events)-memoryEvents:]
	}
	if f, err := os.OpenFile(s.eventsPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		b, _ := json.Marshal(e)
		f.Write(append(b, '\n'))
		f.Close()
	} else {
		s.m.log.Warn("could not keep an event", "session", s.Name(), "err", err)
	}
	s.broadcast(e)
	return e
}

// broadcast hands an event to every listener. Called with s.mu held.
func (s *Session) broadcast(e Event) {
	for ch := range s.subs {
		select {
		case ch <- e:
		default:
			// A listener that cannot keep up is dropped rather than allowed
			// to stall the session; it reconnects and catches up by number.
			delete(s.subs, ch)
			close(ch)
		}
	}
}

// observe keeps what the session list shows about a Claude Code message: how
// full the context is, and the start of the last reply. Called with s.mu held,
// for live messages and for those loaded from disk alike.
func (s *Session) observe(raw json.RawMessage) {
	var m struct {
		Type       string  `json:"type"`
		Subtype    string  `json:"subtype"`
		Model      string  `json:"model"`
		ParentTool *string `json:"parent_tool_use_id"`
		Message    struct {
			Model   string                        `json:"model"`
			Content []struct{ Type, Text string } `json:"content"`
			Usage   struct {
				Input       uint64 `json:"input_tokens"`
				CacheRead   uint64 `json:"cache_read_input_tokens"`
				CacheCreate uint64 `json:"cache_creation_input_tokens"`
			} `json:"usage"`
		} `json:"message"`
		ModelUsage map[string]struct {
			ContextWindow uint64 `json:"contextWindow"`
		} `json:"modelUsage"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return
	}
	switch m.Type {
	case "system":
		if m.Subtype == "init" && m.Model != "" {
			s.model = m.Model
		}
	case "assistant":
		// A subagent's messages carry the tool use they belong to; their
		// usage is the subagent's context, not this conversation's.
		if m.ParentTool != nil && *m.ParentTool != "" {
			return
		}
		// "<synthetic>" is Claude Code's name for messages it writes itself —
		// "API Error: …" — not a model: the session list showed it as one.
		if m.Message.Model != "" && m.Message.Model != "<synthetic>" {
			s.model = m.Message.Model
		}
		if u := m.Message.Usage; u.Input+u.CacheRead+u.CacheCreate > 0 {
			s.ctxUsed = u.Input + u.CacheRead + u.CacheCreate
		}
		var b strings.Builder
		for _, c := range m.Message.Content {
			if c.Type == "text" {
				b.WriteString(c.Text)
			}
		}
		if t := strings.TrimSpace(b.String()); t != "" {
			if r := []rune(t); len(r) > 200 {
				t = string(r[:200]) + "…"
			}
			s.preview = t
		}
	case "result":
		s.turns++
		// The main model has the largest window; a helper model used for a
		// quick task is listed too, with a smaller one.
		for _, u := range m.ModelUsage {
			if u.ContextWindow > s.ctxWindow {
				s.ctxWindow = u.ContextWindow
			}
		}
	}
}

// Since returns the events after seq, and a channel for those that follow.
// The channel is closed when the listener falls behind or Unsubscribe is
// called; either way, asking again from the last seq seen loses nothing.
func (s *Session) Since(seq uint64) ([]Event, chan Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Event
	if len(s.events) > 0 && s.events[0].Seq > seq+1 {
		out = s.fromDisk(seq, s.events[0].Seq)
	}
	for _, e := range s.events {
		if e.Seq > seq {
			out = append(out, e)
		}
	}
	ch := make(chan Event, 256)
	s.subs[ch] = struct{}{}
	return out, ch
}

// Unsubscribe stops sending to a listener.
func (s *Session) Unsubscribe(ch chan Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.subs[ch]; ok {
		delete(s.subs, ch)
		close(ch)
	}
}

// fromDisk reads the events with after < seq < before.
func (s *Session) fromDisk(after, before uint64) []Event {
	f, err := os.Open(s.eventsPath())
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		var e Event
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Seq > after && e.Seq < before {
			out = append(out, e)
		}
	}
	return out
}

// ensureRunning starts the process if there is none. Called with s.mu held.
func (s *Session) ensureRunning() error {
	if s.proc != nil {
		if !s.proc.closed() {
			return nil
		}
		// Asked to finish and still running: Claude Code goes on while a
		// background job of its own does, so a session stopped for being
		// idle kept a process that took no input, and every message after
		// it failed with "stopped taking input" until somebody restarted
		// the session by hand (proteus/basecampos, 2026-10-24). It is set
		// aside and ended; its reader sees it was replaced and leaves the
		// new one alone.
		old := s.proc
		if old.cmd.Process != nil {
			old.cmd.Process.Kill()
		}
		s.proc = nil
		s.m.log.Info("replaced a process that had stopped taking input", "session", s.Name())
	}
	if mh, ok := s.harness.(missingHarness); ok {
		return fmt.Errorf("this machine has no %s to run this session with", mh.name)
	}
	s.m.mu.Lock()
	bin := s.m.bins[s.harness.Name()]
	s.m.mu.Unlock()
	host, _ := os.Hostname()
	o := StartOptions{Resume: s.convID, AutoApprove: s.autoApprove && s.harness.Caps().Approve, Session: s.Name(),
		MCP: s.m.Self, MCPArgs: s.m.mcpArgs(), Note: AgentNote(host, s.Name()), Model: s.modelSet,
		Dir: s.dir}
	var cage *cageRun
	if s.cage != nil {
		var err error
		if cage, err = s.m.prepareCage(s, bin); err != nil {
			return err
		}
	}
	p, err := startProc(s.m.ctx, s.m.log.With("session", s.Name()), s.harness, bin, s.dir, o, cage)
	if err != nil {
		return err
	}
	s.proc = p
	go s.read(p)
	return nil
}

// Send is a user turn from a device.
func (s *Session) Send(text, by string) error {
	_, err := s.SendID(text, by, "")
	return err
}

// maxIDs bounds the message ids a session remembers: far more than a device
// has waiting in its outbox at once.
const maxIDs = 1000

// seen reports whether a device-made id has been taken already. Called with
// s.mu held.
func (s *Session) seen(id string) bool { return id != "" && s.ids[id] }

// remember takes an id. Called with s.mu held.
func (s *Session) remember(id string) {
	if id == "" || s.ids[id] {
		return
	}
	s.ids[id] = true
	s.idOrder = append(s.idOrder, id)
	if len(s.idOrder) > maxIDs {
		delete(s.ids, s.idOrder[0])
		s.idOrder = s.idOrder[1:]
	}
}

// SendID is Send with the id the device gave the message, which makes sending
// it again harmless: a device whose outbox could not tell whether the first
// try arrived — the answer was lost, the network went — sends again, and an
// id already taken is not sent twice. duplicate says it was.
func (s *Session) SendID(text, by, id string) (duplicate bool, err error) {
	if strings.TrimSpace(text) == "" {
		return false, errors.New("an empty message")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen(id) {
		return true, nil
	}
	if len(s.queued) > 0 {
		// Behind a voice note. Starting the process now is what can fail;
		// that is said to the device, which keeps the message to send again.
		if err := s.ensureRunning(); err != nil {
			return false, err
		}
		s.remember(id)
		s.queued = append(s.queued, &queuedTurn{id: id, by: by, text: text, ready: true})
		return false, nil
	}
	return false, s.send(text, by, map[string]any{"id": id})
}

// queuedTurn is a turn waiting its turn: a voice note being transcribed, or a
// message that came after one.
type queuedTurn struct {
	id, by, text string
	goal         string // a voice note that said "Goal …": the goal made of it (ADR-096)
	voice        string // the recording, for a voice note
	ready        bool   // text is what to send
	failed       error  // the voice note could not be transcribed
}

// drain sends the queued turns from the front for as long as the first is
// ready, and gives up on voice notes that failed. Called with s.mu held.
func (s *Session) drain() {
	for len(s.queued) > 0 && (s.queued[0].ready || s.queued[0].failed != nil) {
		t := s.queued[0]
		s.queued = s.queued[1:]
		err := t.failed
		if err == nil {
			if t.goal != "" {
				s.next = &TurnContext{Goal: t.goal, Parent: t.goal}
			}
			err = s.send(t.text, t.by, map[string]any{"id": t.id, "voice": t.voice})
		}
		switch {
		case err == nil:
		case t.voice != "":
			s.voices[t.id] = voiceNote{path: t.voice, failed: true}
			s.record("voice", t.by, map[string]string{"id": t.id, "path": t.voice, "status": "failed", "error": err.Error()})
		default:
			// A message the device was told was taken: kept in the log with
			// why it did not reach the model, so it is not silently lost.
			s.m.log.Warn("queued message not sent", "session", s.Name(), "err", err)
			s.record("message", t.by, map[string]string{"id": t.id, "text": t.text, "error": err.Error()})
		}
	}
}

// send writes a turn and records it. Called with s.mu held.
func (s *Session) send(text, by string, extra map[string]any) error {
	if err := s.ensureRunning(); err != nil {
		return err
	}
	if st, ok := s.proc.codec.(steerable); ok {
		st.SetSteer(!s.queueWorking)
	}
	if err := s.proc.writeAll(s.proc.codec.Turn(text)); err != nil {
		return err
	}
	s.takeTurn()
	data := map[string]any{"text": text}
	if s.turn.Goal != "" {
		data["goal"] = s.turn.Goal
	}
	for k, v := range extra {
		if v != "" && v != nil {
			data[k] = v
		}
	}
	if id, _ := extra["id"].(string); id != "" {
		s.remember(id)
	}
	s.record("message", by, data)
	s.state = Working
	s.lastUsed = time.Now()
	return nil
}

// Voice takes a voice note recorded on a device and kept at path: it is
// transcribed here, in the background, and what was said is sent as that
// device's turn — nobody waits for the text to read it back first. The
// session's log says what is happening: a "voice" event, transcribing then
// failed if it fails; the message itself, with the recording's path, if not.
// id is the device's, as for SendID.
func (s *Session) Voice(path, by, id string, stt *Transcriber) (duplicate bool) {
	s.mu.Lock()
	if s.seen(id) {
		s.mu.Unlock()
		return true
	}
	s.remember(id)
	s.mu.Unlock()
	s.transcribe(path, by, id, stt)
	return false
}

// voiceNote is a voice note a session has taken.
type voiceNote struct {
	path   string
	failed bool
}

// RetryVoice transcribes a voice note that failed again, from the recording
// kept here — the reason it is kept before anything else is done with it.
func (s *Session) RetryVoice(id, by string, stt *Transcriber) error {
	s.mu.Lock()
	v, ok := s.voices[id]
	s.mu.Unlock()
	switch {
	case !ok:
		return fmt.Errorf("no voice note %q here", id)
	case !v.failed:
		return fmt.Errorf("voice note %q did not fail", id)
	}
	if _, err := os.Stat(v.path); err != nil {
		return fmt.Errorf("its recording is gone: %w", err)
	}
	s.transcribe(v.path, by, id, stt)
	return nil
}

// transcribe turns a kept voice note into the device's turn, in the
// background, saying in the log what happens.
func (s *Session) transcribe(path, by, id string, stt *Transcriber) {
	t := &queuedTurn{id: id, by: by, voice: path}
	s.mu.Lock()
	s.voices[id] = voiceNote{path: path}
	s.record("voice", by, map[string]string{"id": id, "path": path, "status": "transcribing"})
	s.queued = append(s.queued, t)
	s.mu.Unlock()

	go func() {
		start := time.Now()
		text, err := stt.Transcribe(s.m.ctx, path, "auto")
		if err == nil && strings.TrimSpace(text) == "" {
			err = errors.New("nothing was heard in it")
		}
		// "Goal, …" said first makes it a goal, as "Goal: …" typed does
		// (ADR-096): its first turn is the rest of what was said.
		var g *Goal
		if rest, ok := spokenGoal(text); err == nil && ok && s.m.goals != nil {
			if made, gerr := s.m.storeGoal(s.Name(), "", rest, "", by, false); gerr == nil {
				g, text = made, goalHeader(*made)+rest
			}
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if g != nil {
			s.record("goal", by, map[string]string{"id": g.ID, "title": g.Title, "state": g.State})
			s.lead, t.goal = g.ID, g.ID
		}
		if err != nil {
			t.failed = err
		} else {
			t.text, t.ready = text, true
			s.m.log.Info("voice note transcribed", "session", s.Name(), "took", time.Since(start).Round(time.Millisecond),
				"words", len(strings.Fields(text)), "by", by)
		}
		s.drain()
	}()
}

// Answer answers a permission prompt. Allowing runs the tool with the input
// it asked for; denying tells the model why, so it can do something else.
//
// A question the model asks (the AskUserQuestion tool) arrives the same way,
// as a prompt for that tool, and is answered by allowing it with answers —
// question text to the chosen label, or labels joined by ", ", or what the
// person typed. Allowed without answers it reads to the model as "the user
// did not answer", so that is refused.
func (s *Session) Answer(prompt string, allow bool, message string, answers map[string]string, by string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.answer(prompt, allow, message, answers, by)
}

// QuestionTool is Claude Code's tool for asking the user something.
const QuestionTool = "AskUserQuestion"

// isQuestion reports whether a can_use_tool request is a question rather than
// a permission: never answered by auto-approve, which has nothing to say.
func isQuestion(req json.RawMessage) bool {
	var r struct {
		ToolName string `json:"tool_name"`
	}
	json.Unmarshal(req, &r)
	return r.ToolName == QuestionTool
}

// answer is Answer with s.mu held.
func (s *Session) answer(prompt string, allow bool, message string, answers map[string]string, by string) error {
	req, ok := s.pending[prompt]
	if !ok {
		return fmt.Errorf("no prompt %q is waiting — it may have been answered already", prompt)
	}
	var r struct {
		Input json.RawMessage `json:"input"`
	}
	json.Unmarshal(req, &r)
	question := isQuestion(req)
	if allow && question && len(answers) == 0 {
		return errors.New("this is a question: answer it, or decline it")
	}
	resp := map[string]any{"behavior": "deny", "message": message}
	if allow {
		input := r.Input
		if len(input) == 0 {
			input = json.RawMessage("{}")
		}
		if question {
			var in map[string]any
			if err := json.Unmarshal(input, &in); err != nil || in == nil {
				in = map[string]any{}
			}
			in["answers"] = answers
			input, _ = json.Marshal(in)
		}
		resp = map[string]any{"behavior": "allow", "updatedInput": input}
	} else if message == "" {
		resp["message"] = "The user declined this from their phone."
	}
	if s.proc == nil {
		return errors.New("the session's process has stopped; the prompt can no longer be answered")
	}
	if err := s.proc.writeAll(s.proc.codec.Respond(prompt, resp)); err != nil {
		return err
	}
	delete(s.pending, prompt)
	rec := map[string]any{"prompt": prompt, "allow": allow, "message": message}
	if question && allow {
		rec["answers"] = answers
	}
	s.record("answer", by, rec)
	if len(s.pending) == 0 {
		s.state = Working
	}
	s.lastUsed = time.Now()
	return nil
}

// Interrupt stops the turn in progress.
func (s *Session) Interrupt(by string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc == nil {
		return errors.New("nothing is running")
	}
	return s.proc.writeAll(s.proc.codec.Interrupt())
}

// Restart ends the session's process however it is — a turn stuck on a
// dropped connection ignores both an interrupt and the end of its input — and
// starts it again on the same conversation. The turn in progress is lost; the
// conversation is not, and turns waiting behind it go on.
func (s *Session) Restart(by string) error {
	s.mu.Lock()
	p := s.proc
	s.mu.Unlock()
	if p != nil {
		p.close()
		if p.cmd.Process != nil {
			p.cmd.Process.Kill()
		}
		<-p.read
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureRunning(); err != nil {
		return err
	}
	s.record("restarted", by, map[string]string{})
	s.lastUsed = time.Now()
	s.drain()
	return nil
}

// read follows the process's output until it ends.
func (s *Session) read(p *proc) {
	for raw := range p.out {
		var head struct {
			Type      string `json:"type"`
			Subtype   string `json:"subtype"`
			SessionID string `json:"session_id"`
			RequestID string `json:"request_id"`
			Note      bool   `json:"note"` // said about a turn, not by one: piNote
			Request   struct {
				Subtype string `json:"subtype"`
			} `json:"request"`
		}
		json.Unmarshal(raw, &head)

		if head.Type == "stream_event" {
			s.timeDelta(raw)
			s.partial(raw)
			continue
		}
		if head.Type == "result" {
			s.turnRate(raw)
		}
		if head.Type == outsideTurn {
			// A turn the harness started itself: an extension's heartbeat, a
			// message that came in over its chat bridge. Recorded as a
			// message from that source, so it reads like one sent here.
			var o struct{ By, Text string }
			json.Unmarshal(raw, &o)
			s.mu.Lock()
			s.state = Working
			s.lastUsed = time.Now()
			s.record("message", o.By, map[string]any{"text": o.Text, "outside": true})
			s.mu.Unlock()
			continue
		}

		s.mu.Lock()
		s.observe(raw)
		autoAnswer := ""
		switch {
		case head.Type == "system" && head.Subtype == "init" && head.SessionID != "" && head.SessionID != s.convID:
			// The id to resume by. Saved at once: a crash before the
			// first turn ends would otherwise lose the conversation.
			s.convID = head.SessionID
			s.mu.Unlock()
			s.m.mu.Lock()
			if err := s.m.save(); err != nil {
				s.m.log.Warn("could not save the session list", "err", err)
			}
			s.m.mu.Unlock()
			s.mu.Lock()
		case head.Type == "control_request" && head.Request.Subtype == "can_use_tool":
			var full struct {
				Request json.RawMessage `json:"request"`
			}
			json.Unmarshal(raw, &full)
			s.pending[head.RequestID] = full.Request
			s.state = Waiting
			if s.autoApprove && !isQuestion(full.Request) {
				autoAnswer = head.RequestID
			}
		case head.Type == "result":
			s.state = Idle
		case s.state == Idle && !head.Note && (head.Type == "assistant" || head.Type == "user" ||
			(head.Type == "system" && head.Subtype == "task_notification")):
			// A turn nobody sent: Claude Code resumes by itself when
			// background work it started finishes. Working, not idle, or the
			// session reads as done while it is busy (2026-10-04).
			s.state = Working
		}
		if s.state != Idle {
			s.lastUsed = time.Now()
		}
		ev := s.record("claude", "", raw)
		if head.Type == "rate_limit_event" {
			s.m.noteLimits(ev.Time, raw)
		}
		if autoAnswer != "" {
			// Switched on after this process started, so it still asks.
			if err := s.answer(autoAnswer, true, "", nil, "auto-approve"); err != nil {
				s.m.log.Warn("could not auto-approve", "session", s.Name(), "err", err)
			}
		}
		if head.Type == "result" {
			s.afterTurn(p)
		}
		s.mu.Unlock()
	}
	<-p.done
	defer close(p.read)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc != p {
		// Replaced while it was ending (ensureRunning): the session's state
		// and prompts are the new process's now.
		return
	}
	s.proc = nil
	reason := "finished"
	if p.err != nil {
		reason = p.err.Error()
	}
	// A prompt cannot be answered by a process that has gone; leaving it
	// listed would invite an answer that goes nowhere.
	for id := range s.pending {
		delete(s.pending, id)
	}
	s.state = Idle
	s.record("stopped", "", map[string]string{"reason": reason})
}

// afterTurn continues a turn that ran out of output before it answered, by
// itself, up to maxAutoContinues in a row; a turn that answered resets the
// count. Called with s.mu held, with the turn's result just recorded.
func (s *Session) afterTurn(p *proc) {
	r, ok := p.codec.(ranOutReporter)
	if !ok {
		return
	}
	if !r.TakeRanOut() {
		s.autoContinues = 0
		return
	}
	if s.autoContinues >= maxAutoContinues || len(s.queued) > 0 {
		s.autoContinues = 0
		return
	}
	s.autoContinues++
	if err := s.send(autoContinueText, "auto-continue", nil); err != nil {
		s.m.log.Warn("could not continue a turn that ran out of output", "session", s.Name(), "err", err)
		return
	}
	s.m.log.Info("continued a turn that ran out of output", "session", s.Name(), "time", s.autoContinues)
}

// partial passes reply text on to listeners as it is written. Only text: the
// model's thinking and tool input arrive whole in the message that follows.
func (s *Session) partial(raw json.RawMessage) {
	var m struct {
		Event struct {
			Type  string                      `json:"type"`
			Delta struct{ Type, Text string } `json:"delta"`
		} `json:"event"`
		ParentTool *string `json:"parent_tool_use_id"`
	}
	if json.Unmarshal(raw, &m) != nil || m.Event.Type != "content_block_delta" ||
		m.Event.Delta.Type != "text_delta" || m.Event.Delta.Text == "" ||
		(m.ParentTool != nil && *m.ParentTool != "") {
		return
	}
	data, _ := json.Marshal(map[string]string{"text": m.Event.Delta.Text})
	s.mu.Lock()
	defer s.mu.Unlock()
	s.broadcast(Event{Seq: s.seq, Time: time.Now(), Kind: "partial", Data: data})
}

// SetAutoApprove switches approvals off for this session — the desktop's
// --dangerously-skip-permissions — or back on. Prompts already waiting are
// allowed at once; a running process keeps going, and the session answers
// whatever it still asks (see read).
func (s *Session) SetAutoApprove(on bool, by string) error {
	s.mu.Lock()
	s.autoApprove = on
	if on {
		for id, req := range s.pending {
			if isQuestion(req) {
				continue
			}
			if err := s.answer(id, true, "", nil, "auto-approve"); err != nil {
				s.m.log.Warn("could not auto-approve", "session", s.Name(), "err", err)
			}
		}
	}
	s.record("setting", by, map[string]bool{"auto_approve": on})
	s.mu.Unlock()
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	return s.m.save()
}

// SetKeepRunning makes the session's process run all the time, started now
// and again whenever it ends, or lets it be stopped when idle as others are.
func (s *Session) SetKeepRunning(on bool, by string) error {
	s.mu.Lock()
	s.keepRunning = on
	s.record("setting", by, map[string]bool{"keep_running": on})
	var err error
	if on {
		err = s.ensureRunning()
	}
	s.mu.Unlock()
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if serr := s.m.save(); err == nil {
		err = serr
	}
	return err
}

// SetStarred stars or unstars the session, and keeps that.
// acceptsCaged: whether it takes tasks from caged agents — as set, or by
// default when it is caged itself. Called with s.mu held.
func (s *Session) acceptsCaged() bool {
	if s.acceptCaged != nil {
		return *s.acceptCaged
	}
	return s.cage != nil
}

// SetModel chooses the model the session runs on; "" goes back to its
// harness's default on this machine. Kept with the session and given to the
// harness at every start, so it outlives restarts: a model switched inside a
// pi session lasted only until the agent next started it with the machine's
// --model (proteus, 2026-10-15). A running process is stopped, and the next
// message starts it on the new model, in the same conversation. Not while it
// works: its turn would be cut off.
func (s *Session) SetModel(model, by string) error {
	model = strings.TrimSpace(model)
	if strings.ContainsAny(model, " \t\n") || strings.HasPrefix(model, "-") {
		return fmt.Errorf("%q is not a model name", model)
	}
	if in := s.Info(); in.State != Idle || in.Pending > 0 {
		return fmt.Errorf("session %s is %s: change its model once it is idle", s.Name(), in.State)
	}
	s.mu.Lock()
	changed := s.modelSet != model
	s.modelSet = model
	s.record("setting", by, map[string]string{"model": model})
	s.mu.Unlock()
	if changed {
		s.stop()
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	return s.m.save()
}

// AcceptsCaged is acceptsCaged, for a caller without the lock.
func (s *Session) AcceptsCaged() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.acceptsCaged()
}

// SetAcceptCaged sets whether the session takes tasks from caged agents.
func (s *Session) SetAcceptCaged(on bool, by string) error {
	s.mu.Lock()
	s.acceptCaged = &on
	s.record("setting", by, map[string]bool{"accept_caged": on})
	s.mu.Unlock()
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	return s.m.save()
}

func (s *Session) SetStarred(on bool) error {
	s.mu.Lock()
	s.starred = on
	s.mu.Unlock()
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	return s.m.save()
}

// idleStopGrace is how long a process asked to finish for being idle has
// before it is ended (Manager.idleGrace, which tests shorten or lengthen).
const idleStopGrace = 30 * time.Second

// stopIfIdle ends the process if nothing has happened for longer than after.
// A turn in progress or a prompt waiting is not idle, however long it takes.
func (s *Session) stopIfIdle(now time.Time, after time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc != nil && !s.keepRunning && s.state == Idle && now.Sub(s.lastUsed) >= after {
		p := s.proc
		p.close()
		grace := s.m.idleGrace
		if grace == 0 {
			grace = idleStopGrace
		}
		// As stop does: a process that does not finish when its input ends,
		// one with a background job still going, is ended after a grace.
		go func() {
			select {
			case <-p.read:
			case <-time.After(grace):
				if p.cmd.Process != nil {
					p.cmd.Process.Kill()
				}
			}
		}()
	}
}

// stop ends the process now.
func (s *Session) stop() {
	s.mu.Lock()
	p := s.proc
	s.mu.Unlock()
	if p != nil {
		p.close()
		if p.cmd.Process != nil {
			select {
			case <-p.read:
			case <-time.After(10 * time.Second):
				p.cmd.Process.Kill()
				<-p.read
			}
		}
	}
}
