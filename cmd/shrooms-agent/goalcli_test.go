package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

// An ask carries the goal and parent the session's agent says its turn runs
// under, and goal_update goes to the machine that keeps the goal, as the
// session (ADR-096).
func TestAnAskCarriesTheTurnsGoal(t *testing.T) {
	var sentMeta map[string]any
	var status struct {
		path, from, body string
	}
	var recorded string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/sessions/jimmy/context":
			io.WriteString(w, `{"goal":"laptop/shrooms:g1","parent":"pi5/jimmy:m9"}`)
		case r.URL.Path == "/a2a/proj":
			var req struct {
				Params struct {
					Message struct{ Metadata map[string]any }
				}
			}
			json.NewDecoder(r.Body).Decode(&req)
			sentMeta = req.Params.Message.Metadata
			io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"task":{"id":"proj:x","status":{"state":"TASK_STATE_SUBMITTED"}}}}`)
		case strings.HasSuffix(r.URL.Path, "/tasks"):
			b, _ := io.ReadAll(r.Body)
			recorded = r.URL.Path + " " + string(b)
			io.WriteString(w, `{}`)
		case strings.HasPrefix(r.URL.Path, "/v1/goals/"):
			b, _ := io.ReadAll(r.Body)
			status.path, status.from, status.body = r.URL.Path, r.Header.Get("X-Shrooms-From-Session"), string(b)
			io.WriteString(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := a2aClient{
		base: func(netip.Addr) string { return srv.URL },
		peers: func() ([]machine, error) {
			return []machine{{"pi5", netip.MustParseAddr("fd00::5")}, {"laptop", netip.MustParseAddr("fd00::1")}}, nil
		},
	}
	t.Setenv("SHROOMS_AGENT_SESSION", "jimmy")
	t.Setenv("SHROOMS_AGENT_PROXY", "")

	if _, err := c.message("laptop/proj", "", "check the pin", "", false, false); err != nil {
		t.Fatal(err)
	}
	if sentMeta["shrooms/goal"] != "laptop/shrooms:g1" || sentMeta["shrooms/parent"] != "pi5/jimmy:m9" {
		t.Errorf("sent: %v", sentMeta)
	}
	// And the goal is told, so it lists the task whatever the receiver keeps.
	if !strings.HasPrefix(recorded, "/v1/goals/shrooms:g1/tasks ") || !strings.Contains(recorded, `"task":"laptop/proj:x"`) ||
		!strings.Contains(recorded, `"parent":"pi5/jimmy:m9"`) {
		t.Errorf("recorded: %q", recorded)
	}

	if _, err := c.goalUpdate("the pin is 0.4.1", "", "", "", false); err != nil {
		t.Fatal(err)
	}
	if status.path != "/v1/goals/shrooms:g1/status" || status.from != "jimmy" || !strings.Contains(status.body, "the pin is 0.4.1") {
		t.Errorf("status: %+v", status)
	}
	// A goal named goes to that goal, not the turn's.
	if _, err := c.goalUpdate("the map is done", "", "", "laptop/shrooms:g0", false); err != nil {
		t.Fatal(err)
	}
	if status.path != "/v1/goals/shrooms:g0/status" {
		t.Errorf("named goal: %+v", status)
	}
}
