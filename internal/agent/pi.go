package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Pi is pi (pi.dev, @earendil-works/pi-coding-agent), driven in its RPC mode:
// `pi --mode rpc`, JSON commands in and events out, one per line (pi's
// docs/rpc.md). It runs on whatever model pi is set up with — a local one
// included — which is the point for machines with no Claude account.
//
// It is the example harness: everything pi says is translated here into the
// agent's stream-json shape (docs/agents-harnesses.md), so the apps show it
// without knowing it is pi. Written against pi 0.72.1.
type Pi struct {
	// Extra arguments for every process: a --provider and --model, say.
	// Without them pi uses its own settings (~/.pi/agent/settings.json).
	Extra []string
}

func (Pi) Name() string  { return "pi" }
func (Pi) Title() string { return "pi" }
func (Pi) Bin() string   { return "pi" }

// Caps: pi runs its tools without asking — there is nothing to approve — and
// its conversations are not offered for taking over (yet).
func (Pi) Caps() Caps { return Caps{Steer: true} }

func (p Pi) Args(o StartOptions) []string {
	args := []string{"--mode", "rpc"}
	if o.Model == "" {
		args = append(args, p.Extra...)
	} else {
		// The session's own model in place of the machine's: its --model, and
		// a --provider that would restrict the lookup to the machine's
		// provider. The rest of the machine's arguments stay.
		for i := 0; i < len(p.Extra); i++ {
			switch a := p.Extra[i]; {
			case a == "--model" || a == "--provider":
				i++
			case strings.HasPrefix(a, "--model=") || strings.HasPrefix(a, "--provider="):
			default:
				args = append(args, a)
			}
		}
		args = append(args, "--model", o.Model)
	}
	if o.Resume != "" {
		// By its file where there is one: given an id, pi looks only among
		// the sessions of the directory it runs in, and says there is none
		// for a conversation kept elsewhere — one started with
		// --session-dir, as an agent run from a script of its own may be.
		//
		// And not at all when no directory has it: pi writes a conversation
		// only once it has a message, so a session whose first start ended
		// before one has an id pi never kept. Given it, pi exits with 1 —
		// and a session kept running was started again every 15 seconds,
		// failing each time, and never took a message (seen on proteus).
		// Searched everywhere pi keeps conversations, so pi could not find
		// it either.
		switch f, err := p.TranscriptPath(o.Resume); {
		case f != "":
			args = append(args, "--session", f)
		case err != nil:
			args = append(args, "--session", o.Resume)
		}
	}
	if o.Note != "" {
		args = append(args, "--append-system-prompt", o.Note)
	}
	return args
}

// CageMounts: pi's own agent directory, a private one of the cage's with the
// owner's settings read-only over it and this project's sessions read-write.
func (Pi) CageMounts(f CageFacts) []mount {
	dir := piAgentDir()
	ms := []mount{{path: f.PrivateHome, at: dir}}
	ms = append(ms, readOnlyIn(dir, piHostCode)...)
	ms = append(ms, ownConversations(filepath.Join(dir, "sessions", piSessionsName(f.Dir))))
	return ms
}

// SealedMounts: pi's agent directory, the cage's own, and this project's
// sessions; not the owner's settings, MCP servers, extensions or prompts
// (CageMounts lays those over it read-only for an ordinary cage). Its
// models.json is the gateway's, laid over by the cage (GatewayFiles).
func (Pi) SealedMounts(f CageFacts) []mount {
	dir := piAgentDir()
	return []mount{{path: f.PrivateHome, at: dir},
		ownConversations(filepath.Join(dir, "sessions", piSessionsName(f.Dir)))}
}

// CageProgram: the cage's own pi, by name. The image installs it
// (workbench.Containerfile: npm install -g @earendil-works/pi-coding-agent),
// so the name is found on the cage's PATH. The host's absolute path must NOT
// be used: nothing of the host's is mounted for pi, so that path does not
// exist in the cage — which is what returning f.Bin did, and it broke every
// caged pi session at exec. Claude Code and OpenCode resolve their host binary
// because their CageMounts mount its directory; pi mounts nothing for it.
func (Pi) CageProgram(CageFacts) (string, error) { return "pi", nil }

// CageTrust carries pi's trust in THIS project into the private home: its
// .pi config, MCP servers and extensions load only in a trusted project.
func (Pi) CageTrust(f CageFacts) error {
	var trust map[string]json.RawMessage
	b, err := os.ReadFile(filepath.Join(piAgentDir(), "trust.json"))
	if err != nil || json.Unmarshal(b, &trust) != nil {
		return nil
	}
	dir := filepath.Clean(f.Dir)
	v, ok := trust[dir]
	if !ok {
		return nil
	}
	out, _ := json.Marshal(map[string]json.RawMessage{dir: v})
	return os.WriteFile(filepath.Join(f.PrivateHome, "trust.json"), out, 0o600)
}

// EnsureMCP puts the shrooms MCP server — command, run as "command mcp" —
// in pi's user-level MCP servers (~/.pi/agent/mcp.json), where pi reads them:
// it takes none on its command line (pi 1.0.0). Added when missing, and
// moved along when the binary moved; an entry of the person's own under that
// name, or anything else in the file, is left as it is.
func (Pi) EnsureMCP(command string, extra ...string) error {
	dir := os.Getenv("PI_CODING_AGENT_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(home, ".pi", "agent")
	}
	path := filepath.Join(dir, "mcp.json")
	cfg := map[string]any{}
	switch b, err := os.ReadFile(path); {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return err
	default:
		if err := json.Unmarshal(b, &cfg); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	servers, _ := cfg["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	want := append([]string{"mcp"}, extra...)
	if old, ok := servers["shrooms"].(map[string]any); ok {
		args, _ := old["args"].([]any)
		if len(args) == 0 || args[0] != "mcp" {
			return nil // the person's own
		}
		got, _ := json.Marshal(args)
		exp, _ := json.Marshal(want)
		if old["command"] == command && string(got) == string(exp) {
			return nil // already right
		}
	}
	servers["shrooms"] = map[string]any{"command": command, "args": want,
		"description": "The coding agents on this shrooms mesh: list them, ask one, follow a task."}
	cfg["mcpServers"] = servers
	b, _ := json.MarshalIndent(cfg, "", "  ")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (Pi) Codec(StartOptions) Codec { return &piCodec{ui: map[string]piDialog{}} }

// piStateID is the id of the get_state sent at start; its answer carries the
// conversation id and the model.
const piStateID = "shrooms-state"

// piDialog is an extension's dialog waiting for an answer, as the question it
// was shown as.
type piDialog struct {
	method   string // select, confirm, input, editor
	question string
}

type piCodec struct {
	mu        sync.Mutex
	sessionID string   // pi's session id, once get_state has answered
	model     string   // provider/id
	window    uint64   // the model's context window
	cost      float64  // the process's, summed over its assistant messages: Claude Code's meaning of total_cost_usd
	turn      rawUsage // this turn's tokens, summed over its assistant messages
	failed    bool     // the turn ended in an error or was aborted
	sent      []string // prompts written and not yet seen back as pi's user messages
	ui        map[string]piDialog
	followUp  bool // a message sent mid-turn waits for the turn's end (ADR-097)
	ranOut    bool // this turn ran out of output before it answered
}

// TakeRanOut is whether the turn just ended ran out of output before a word
// of answer or a tool call, and forgets it.
func (c *piCodec) TakeRanOut() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.ranOut
	c.ranOut = false
	return r
}

// SetSteer: a message sent while pi works goes in at its next step (steer),
// or waits for the turn to end (follow-up).
func (c *piCodec) SetSteer(on bool) {
	c.mu.Lock()
	c.followUp = !on
	c.mu.Unlock()
}

func (c *piCodec) Start() []any {
	return []any{map[string]string{"id": piStateID, "type": "get_state"}}
}

func (c *piCodec) Turn(text string) []any {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, text)
	// Always with a streamingBehavior: sent while pi is working without one
	// it would be refused, and an idle pi starts it at once either way (pi
	// 1.0.0). Not only when a turn is known to run: pi retrying a 429 between
	// agent_end and its next attempt refused one ("Agent is already
	// processing", Jimmy, 2026-10-07). Steer by default (ADR-097): queued, a
	// correction waited for the whole turn to end while pi went on the wrong
	// way, and the only way to reach it sooner was stop.
	how := "steer"
	if c.followUp {
		how = "followUp"
	}
	return []any{map[string]any{"type": "prompt", "message": text, "streamingBehavior": how}}
}

func (c *piCodec) Interrupt() []any { return []any{map[string]string{"type": "abort"}} }

// Respond answers an extension's dialog, shown as a question.
func (c *piCodec) Respond(requestID string, response map[string]any) []any {
	c.mu.Lock()
	d, ok := c.ui[requestID]
	delete(c.ui, requestID)
	c.mu.Unlock()
	if !ok {
		return nil
	}
	id := strings.TrimPrefix(requestID, "ui-")
	if response["behavior"] != "allow" {
		return []any{map[string]any{"type": "extension_ui_response", "id": id, "cancelled": true}}
	}
	answer := ""
	if in, _ := response["updatedInput"].(json.RawMessage); in != nil {
		var v struct{ Answers map[string]string }
		json.Unmarshal(in, &v)
		answer = v.Answers[d.question]
	}
	if d.method == "confirm" {
		return []any{map[string]any{"type": "extension_ui_response", "id": id, "confirmed": answer == "Yes"}}
	}
	return []any{map[string]any{"type": "extension_ui_response", "id": id, "value": answer}}
}

// piMessage is a pi AgentMessage, as much of it as is shown.
type piMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"` // a string, or blocks
	Model   string          `json:"model"`
	Usage   struct {
		Input      uint64 `json:"input"`
		Output     uint64 `json:"output"`
		CacheRead  uint64 `json:"cacheRead"`
		CacheWrite uint64 `json:"cacheWrite"`
		Cost       struct {
			Total float64 `json:"total"`
		} `json:"cost"`
	} `json:"usage"`
	StopReason   string `json:"stopReason"`
	ErrorMessage string `json:"errorMessage"`
	ToolCallID   string `json:"toolCallId"`
	IsError      bool   `json:"isError"`
	// An extension's message (role "custom"): which, and whether pi shows it.
	CustomType string `json:"customType"`
	Display    *bool  `json:"display"`
}

type piBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

func (m piMessage) blocks() []piBlock {
	var s string
	if json.Unmarshal(m.Content, &s) == nil {
		return []piBlock{{Type: "text", Text: s}}
	}
	var bs []piBlock
	json.Unmarshal(m.Content, &bs)
	return bs
}

func (m piMessage) text() string {
	var b strings.Builder
	for _, c := range m.blocks() {
		if c.Type == "text" {
			b.WriteString(c.Text)
		}
	}
	return b.String()
}

func out(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// outsideTurn is a turn the harness started itself, decoded as
// {"type": outsideTurn, "by": source, "text": …}; the session records it as a
// message from by.
const outsideTurn = "outside_turn"

func outside(by, text string) []json.RawMessage {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return []json.RawMessage{out(map[string]any{"type": outsideTurn, "by": by, "text": text})}
}

func piText(text string) json.RawMessage {
	return out(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant",
		"content": []any{map[string]any{"type": "text", "text": text}}}})
}

// piNote is piText about how a turn went, which pi may say after its end. It
// is no sign of a turn running: Jimmy's session read as working for good after
// "gave up retrying" (2026-12-26).
func piNote(text string) json.RawMessage {
	return out(map[string]any{"type": "assistant", "note": true, "message": map[string]any{"role": "assistant",
		"content": []any{map[string]any{"type": "text", "text": text}}}})
}

func (c *piCodec) Decode(line json.RawMessage) []json.RawMessage {
	var e struct {
		Type    string          `json:"type"`
		ID      string          `json:"id"`
		Command string          `json:"command"`
		Success bool            `json:"success"`
		Error   string          `json:"error"`
		Data    json.RawMessage `json:"data"`
		Message piMessage       `json:"message"`
		Delta   struct {
			Type  string `json:"type"`
			Delta string `json:"delta"`
		} `json:"assistantMessageEvent"`
		// auto_retry_end, compaction_end
		FinalError   string `json:"finalError"`
		ErrorMessage string `json:"errorMessage"`
	}
	// An extension's dialog is read on its own: its "message" is a string,
	// where every other event's is an object.
	var d struct {
		Type    string   `json:"type"`
		ID      string   `json:"id"`
		Method  string   `json:"method"`
		Title   string   `json:"title"`
		Text    string   `json:"message"`
		Options []string `json:"options"`
	}
	if json.Unmarshal(line, &d) == nil && d.Type == "extension_ui_request" {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.dialog(d.ID, d.Method, d.Title, d.Text, d.Options)
	}
	if json.Unmarshal(line, &e) != nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	switch e.Type {
	case "response":
		switch {
		case e.ID == piStateID && e.Success:
			var st struct {
				SessionID string `json:"sessionId"`
				Model     *struct {
					ID            string `json:"id"`
					Provider      string `json:"provider"`
					ContextWindow uint64 `json:"contextWindow"`
				} `json:"model"`
			}
			json.Unmarshal(e.Data, &st)
			c.sessionID = st.SessionID
			if st.Model != nil {
				c.model = st.Model.Provider + "/" + st.Model.ID
				c.window = st.Model.ContextWindow
			}
			return []json.RawMessage{out(map[string]any{"type": "system", "subtype": "init",
				"session_id": c.sessionID, "model": c.model, "harness": "pi"})}
		case !e.Success && e.Command == "prompt":
			// Refused before it started: no agent_end will follow.
			return []json.RawMessage{piText("pi refused the message: " + e.Error),
				out(map[string]any{"type": "result", "subtype": "error_during_execution", "session_id": c.sessionID})}
		}
	case "agent_start":
		c.failed = false
		c.turn = rawUsage{}
	case "message_update":
		if e.Delta.Type == "text_delta" && e.Delta.Delta != "" {
			return []json.RawMessage{out(map[string]any{"type": "stream_event", "event": map[string]any{
				"type": "content_block_delta", "delta": map[string]any{"type": "text_delta", "text": e.Delta.Delta}}})}
		}
		// Its thinking and tool calls as they stream too, in Claude Code's
		// names: not shown (only text is, session.partial), but timed, so the
		// model's speed counts the time it spent on them (rate.go).
		if kind := map[string]string{"thinking_delta": "thinking_delta", "toolcall_delta": "input_json_delta"}[e.Delta.Type]; kind != "" {
			return []json.RawMessage{out(map[string]any{"type": "stream_event", "event": map[string]any{
				"type": "content_block_delta", "delta": map[string]any{"type": kind}}})}
		}
	case "message_end":
		switch e.Message.Role {
		case "assistant":
			m := e.Message
			c.cost += m.Usage.Cost.Total
			c.turn.Input += m.Usage.Input
			c.turn.Output += m.Usage.Output
			c.turn.CacheRead += m.Usage.CacheRead
			c.turn.CacheWrite += m.Usage.CacheWrite
			var content []any
			for _, b := range m.blocks() {
				switch b.Type {
				case "text":
					if strings.TrimSpace(b.Text) != "" {
						content = append(content, map[string]any{"type": "text", "text": b.Text})
					}
				case "thinking":
					content = append(content, map[string]any{"type": "thinking", "thinking": b.Thinking})
				case "toolCall":
					args := b.Arguments
					if len(args) == 0 {
						args = json.RawMessage("{}")
					}
					content = append(content, map[string]any{"type": "tool_use", "id": b.ID, "name": b.Name, "input": args})
				}
			}
			if m.StopReason == "error" || m.StopReason == "aborted" {
				c.failed = true
			}
			if m.StopReason == "error" && m.ErrorMessage != "" {
				content = append(content, map[string]any{"type": "text", "text": "error: " + m.ErrorMessage})
			}
			// Out of output before a word of answer or a tool call: a model
			// stuck thinking ("Hmm. Hmm." to 131072 tokens, deepseek on a long
			// conversation, 2026-10-15) ended as a success with nothing to
			// show, twice, and the person saw a session that never answered.
			if m.StopReason == "length" && !answers(content) {
				c.failed = true
				c.ranOut = true
				content = append(content, map[string]any{"type": "text", "text": fmt.Sprintf(
					"error: the model used all its output (%d tokens) before it answered, so nothing was said. "+
						"Send it again; if it happens again, start a fresh conversation or switch to another model.", m.Usage.Output)})
			}
			if len(content) == 0 {
				return nil
			}
			model := c.model
			if m.Model != "" && !strings.Contains(model, "/"+m.Model) {
				model = m.Model
			}
			return []json.RawMessage{out(map[string]any{"type": "assistant", "message": map[string]any{
				"role": "assistant", "model": model, "content": content,
				"usage": map[string]uint64{"input_tokens": m.Usage.Input, "output_tokens": m.Usage.Output,
					"cache_read_input_tokens": m.Usage.CacheRead, "cache_creation_input_tokens": m.Usage.CacheWrite}}})}
		case "user":
			// One of ours is already in the log as the message it was sent
			// as; any other came from inside pi — an extension's
			// sendUserMessage, a chat bridge passing on what someone wrote.
			t := e.Message.text()
			for i, s := range c.sent {
				if s == t {
					c.sent = append(c.sent[:i], c.sent[i+1:]...)
					return nil
				}
			}
			return outside("pi", t)
		case "custom":
			// An extension's own message sent to the model — a heartbeat's
			// directives — unless it keeps it out of sight.
			if e.Message.Display != nil && !*e.Message.Display {
				return nil
			}
			by := e.Message.CustomType
			if by == "" {
				by = "pi"
			}
			return outside(by, e.Message.text())
		case "toolResult":
			return []json.RawMessage{out(map[string]any{"type": "user", "message": map[string]any{"role": "user",
				"content": []any{map[string]any{"type": "tool_result", "tool_use_id": e.Message.ToolCallID,
					"content": e.Message.text(), "is_error": e.Message.IsError}}}})}
		}
	case "agent_end":
		sub := "success"
		if c.failed {
			sub = "error_during_execution"
		}
		// As Claude Code's result: the turn's tokens, and the process's running
		// cost — which is what usage (usage.go) reads both from.
		r := map[string]any{"type": "result", "subtype": sub, "session_id": c.sessionID, "total_cost_usd": c.cost,
			"usage": map[string]uint64{"input_tokens": c.turn.Input, "output_tokens": c.turn.Output,
				"cache_read_input_tokens": c.turn.CacheRead, "cache_creation_input_tokens": c.turn.CacheWrite}}
		if c.window > 0 {
			r["modelUsage"] = map[string]any{c.model: map[string]uint64{"contextWindow": c.window}}
		}
		return []json.RawMessage{out(r)}
	case "auto_retry_end":
		if e.FinalError != "" {
			return []json.RawMessage{piNote("gave up retrying: " + e.FinalError)}
		}
	case "compaction_end":
		if e.ErrorMessage != "" {
			return []json.RawMessage{piNote("compaction failed: " + e.ErrorMessage)}
		}
	}
	return nil
}

// answers is whether an assistant message says or does anything: text, or a
// tool call. Thinking alone is neither.
func answers(content []any) bool {
	for _, x := range content {
		if b, ok := x.(map[string]any); ok && (b["type"] == "text" || b["type"] == "tool_use") {
			return true
		}
	}
	return false
}

// dialog is an extension asking the person something, shown as a question
// with its options and answered by Respond. The fire-and-forget methods
// (notify, setStatus, …) have no place in a chat and are dropped. Called with
// c.mu held.
func (c *piCodec) dialog(uiID, method, title, text string, options []string) []json.RawMessage {
	q := map[string]any{"question": title, "header": "pi", "multiSelect": false}
	switch method {
	case "select":
		opts := []any{}
		for _, o := range options {
			opts = append(opts, map[string]any{"label": o, "description": ""})
		}
		q["options"] = opts
	case "confirm":
		if text != "" {
			q["question"] = title + "\n\n" + text
		}
		q["options"] = []any{map[string]any{"label": "Yes", "description": ""}, map[string]any{"label": "No", "description": ""}}
	case "input", "editor":
		q["options"] = []any{}
	default:
		return nil
	}
	id := "ui-" + uiID
	c.ui[id] = piDialog{method: method, question: q["question"].(string)}
	input := map[string]any{"questions": []any{q}}
	return []json.RawMessage{
		out(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant",
			"content": []any{map[string]any{"type": "tool_use", "id": id, "name": QuestionTool, "input": input}}}}),
		out(map[string]any{"type": "control_request", "request_id": id, "request": map[string]any{
			"subtype": "can_use_tool", "tool_name": QuestionTool, "input": input}}),
	}
}

// --- transcripts ------------------------------------------------------------

// piSessions is where pi keeps its sessions: one directory per working
// directory, one JSONL file per session (pi's docs/session-format.md).
func piSessions() (string, error) {
	if d := os.Getenv("PI_CODING_AGENT_SESSION_DIR"); d != "" {
		return d, nil
	}
	if d := os.Getenv("PI_CODING_AGENT_DIR"); d != "" {
		return filepath.Join(d, "sessions"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".pi", "agent", "sessions"), nil
}

// TranscriptPath finds a session's file, named <timestamp>_<id>.jsonl.
func (Pi) TranscriptPath(id string) (string, error) {
	if id == "" || strings.ContainsAny(id, `/\*?[`) {
		return "", nil
	}
	base, err := piSessions()
	if err != nil {
		return "", err
	}
	m, err := filepath.Glob(filepath.Join(base, "*", "*_"+id+".jsonl"))
	if err != nil || len(m) == 0 {
		return "", err
	}
	return m[0], nil
}

// ParseTranscriptLine reads a message entry: what was typed, or the model's
// text. A session is a tree — lines of a branch left behind are read too.
func (Pi) ParseTranscriptLine(line []byte) (Said, bool) {
	var e struct {
		Type      string    `json:"type"`
		Timestamp time.Time `json:"timestamp"`
		Message   piMessage `json:"message"`
	}
	if json.Unmarshal(line, &e) != nil || e.Type != "message" {
		return Said{}, false
	}
	switch e.Message.Role {
	case "user", "assistant":
		t := strings.TrimSpace(e.Message.text())
		if t == "" {
			return Said{}, false
		}
		return Said{Time: e.Timestamp, Role: e.Message.Role, Text: t}, true
	}
	return Said{}, false
}

// GatewayEnv: pi takes its endpoints from models.json, not the environment.
func (Pi) GatewayEnv(bool) map[string]string { return nil }

// GatewayFiles points pi at the gateway (ADR-059): its models.json as the
// owner keeps it, with the cloud providers' baseUrl the gateway's and their
// key a dummy. A provider given only these keeps its built-in models; the
// owner's own (a local server on the mesh) stay as they are.
func (Pi) GatewayFiles(sealed bool) map[string]string {
	path := filepath.Join(piAgentDir(), "models.json")
	cfg := map[string]any{}
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &cfg)
	}
	providers, _ := cfg["providers"].(map[string]any)
	if providers == nil {
		providers = map[string]any{}
	}
	if sealed {
		// Only the cloud providers the gateway serves, each pointed at it:
		// the owner's other providers can carry a key of their own in this
		// file, and a sealed cage could read it (code nobody vouches for).
		kept := map[string]any{}
		for _, name := range []string{"anthropic", "openai", "openrouter", "venice"} {
			if p, ok := providers[name].(map[string]any); ok {
				kept[name] = map[string]any{"api": p["api"], "models": p["models"]}
			}
		}
		providers = kept
		cfg = map[string]any{}
	}
	for _, name := range []string{"anthropic", "openai", "openrouter", "venice"} {
		p, _ := providers[name].(map[string]any)
		if p == nil {
			p = map[string]any{}
		}
		p["baseUrl"], p["apiKey"] = GatewayBase(name), GatewayKey
		providers[name] = p
	}
	cfg["providers"] = providers
	b, _ := json.MarshalIndent(cfg, "", "  ")
	return map[string]string{path: string(b)}
}

// WithBasecamp adds AI Gateway (ADR-094) to pi's models.json in the cage, as
// the provider "basecamp": OpenAI's API through the gateway's upstream, a
// dummy key, and the models the gateway offered when it was set. A model is
// then "basecamp/<id>", where an id is the gateway's own, "connector/model".
func (Pi) WithBasecamp(files map[string]string, models []GatewayModel) map[string]string {
	path := filepath.Join(piAgentDir(), "models.json")
	cfg := map[string]any{}
	if b, ok := files[path]; ok {
		json.Unmarshal([]byte(b), &cfg)
	}
	providers, _ := cfg["providers"].(map[string]any)
	if providers == nil {
		providers = map[string]any{}
	}
	var ms []map[string]any
	for _, m := range models {
		ms = append(ms, map[string]any{"id": m.ID})
	}
	providers[BasecampUpstream] = map[string]any{
		"baseUrl": GatewayBase(BasecampUpstream) + "/v1",
		"api":     "openai-completions",
		"apiKey":  GatewayKey,
		"models":  ms,
	}
	cfg["providers"] = providers
	b, _ := json.MarshalIndent(cfg, "", "  ")
	out := map[string]string{}
	for k, v := range files {
		out[k] = v
	}
	out[path] = string(b)
	return out
}
