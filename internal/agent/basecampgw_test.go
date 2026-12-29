package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeAIGateway answers as AI Gateway's local endpoint does: its models with
// the right token, 401 with any other.
func fakeAIGateway(t *testing.T, token string, got *http.Header) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got != nil {
			*got = r.Header.Clone()
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, `{"error":{"message":"missing or wrong token"}}`, http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"object":"list","data":[{"id":"private_ai/qwen4-35b-a3b"},{"id":"ollama/qwen3"}]}`)
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"choices\":[]}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func overTheSocket(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), overSocketKey{}, true))
}

func TestAIGatewayIsOnlyOnThisMachinesLoopback(t *testing.T) {
	for in, want := range map[string]string{
		"http://127.0.0.1:11500":     "http://127.0.0.1:11500",
		"http://127.0.0.1:11500/v1":  "http://127.0.0.1:11500",
		"http://127.0.0.1:11500/v1/": "http://127.0.0.1:11500",
		"http://localhost:11500":     "http://localhost:11500",
		"http://[::1]:11500":         "http://[::1]:11500",
	} {
		if got, err := loopbackBase(in); err != nil || got != want {
			t.Errorf("%s: %q %v, want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{
		"https://127.0.0.1:11500",        // AI Gateway serves plain HTTP on loopback
		"http://192.168.0.229:11500",     // the token would go across the LAN
		"http://ai.k11.home.mesh:11500",  // or the mesh
		"http://127.0.0.1.evil.example/", // a name that only looks like loopback
		"http://u:p@127.0.0.1:11500",
		"http://127.0.0.1:11500/admin",
		"http://127.0.0.1:11500/v1?x=1",
	} {
		if got, err := loopbackBase(bad); err == nil {
			t.Errorf("%s accepted as %q", bad, got)
		}
	}
}

// Set over the agent's socket: checked against the gateway, kept, and then
// the cage's requests to "basecamp" reach it with the token, which the
// cage never sent and GET never shows.
func TestAIGatewayIsSetByTheOwnerAndHoldsTheToken(t *testing.T) {
	var got http.Header
	gw := fakeAIGateway(t, "aigw-real-token", &got)
	state := t.TempDir()
	m := newTestManager(t, state)
	h := Handler(nil, m, nil)

	put := func(body string, local bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest("PUT", "/v1/llm/basecamp", strings.NewReader(body))
		if local {
			req = overTheSocket(req)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	body := `{"base":"` + gw.URL + `/v1","token":"aigw-real-token"}`
	if w := put(body, false); w.Code != http.StatusForbidden {
		t.Fatalf("set from the mesh: %d %s", w.Code, w.Body)
	}
	if w := put(`{"base":"`+gw.URL+`","token":"wrong"}`, true); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "refused the token") {
		t.Fatalf("a wrong token: %d %s", w.Code, w.Body)
	}
	if m.BasecampGatewayConfig() != nil {
		t.Fatal("a refused token was kept")
	}
	if w := put(body, true); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "private_ai/qwen4-35b-a3b") || strings.Contains(w.Body.String(), "aigw-real-token") {
		t.Fatalf("set: %d %s", w.Code, w.Body)
	}
	if fi, err := os.Stat(filepath.Join(state, "basecamp-gateway.json")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("kept as %v %v", fi, err)
	}

	req := overTheSocket(httptest.NewRequest("GET", "/v1/llm/basecamp", nil))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || strings.Contains(w.Body.String(), "aigw-real-token") || !strings.Contains(w.Body.String(), `"set":true`) {
		t.Fatalf("GET: %d %s", w.Code, w.Body)
	}

	// A caged pi session's request reaches it with the real token.
	s := &Session{cage: &Cage{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/llm/{upstream}/{path...}", m.gateway(s))
	cage := httptest.NewServer(mux)
	defer cage.Close()
	creq, _ := http.NewRequest("POST", cage.URL+"/llm/basecamp/v1/chat/completions", strings.NewReader(`{"model":"private_ai/qwen4-35b-a3b","stream":true}`))
	creq.Header.Set("Authorization", "Bearer "+GatewayKey)
	resp, err := http.DefaultClient.Do(creq)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(string(b), "data: ") {
		t.Fatalf("through the gateway: %d %s", resp.StatusCode, b)
	}
	if got.Get("Authorization") != "Bearer aigw-real-token" {
		t.Fatalf("AI Gateway got %q", got.Get("Authorization"))
	}

	// Forgotten: the upstream is gone.
	w = httptest.NewRecorder()
	h.ServeHTTP(w, overTheSocket(httptest.NewRequest("DELETE", "/v1/llm/basecamp", nil)))
	if w.Code != http.StatusNoContent || m.BasecampGatewayConfig() != nil {
		t.Fatalf("DELETE: %d", w.Code)
	}
	if _, ok := m.upstreams(false, "pi")[BasecampUpstream]; ok {
		t.Fatal("still an upstream after DELETE")
	}
}

// A caged pi session is told about the gateway's models as the provider
// "basecamp", through the gateway, with no token.
func TestACagedPiIsGivenAIGatewaysModels(t *testing.T) {
	gw := fakeAIGateway(t, "aigw-real-token", nil)
	agentDir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", agentDir)
	os.WriteFile(filepath.Join(agentDir, "models.json"), []byte(`{"providers":{"k11":{"baseUrl":"http://ai.k11.home.mesh/v1","api":"openai-completions","apiKey":"lemonade","models":[{"id":"q"}]}}}`), 0o600)
	m := newTestManager(t, t.TempDir())
	m.Self = "/usr/local/bin/shrooms-agent"
	if _, err := m.SetBasecampGateway(context.Background(), gw.URL, "aigw-real-token"); err != nil {
		t.Fatal(err)
	}
	name := "pi-box"
	s := &Session{dir: t.TempDir(), harness: Pi{}, cage: &Cage{Container: "c"}}
	s.label.Store(&name)
	_, files, ok := m.gatewayFor(s)
	mj := files[filepath.Join(agentDir, "models.json")]
	var cfg struct {
		Providers map[string]struct {
			BaseURL string `json:"baseUrl"`
			API     string `json:"api"`
			APIKey  string `json:"apiKey"`
			Models  []struct {
				ID string `json:"id"`
			} `json:"models"`
		} `json:"providers"`
	}
	if !ok || json.Unmarshal([]byte(mj), &cfg) != nil {
		t.Fatalf("pi's models.json:\n%s", mj)
	}
	p := cfg.Providers[BasecampUpstream]
	if p.BaseURL != GatewayBase(BasecampUpstream)+"/v1" || p.API != "openai-completions" || p.APIKey != GatewayKey ||
		len(p.Models) != 2 || p.Models[0].ID != "private_ai/qwen4-35b-a3b" {
		t.Fatalf("the basecamp provider: %+v", p)
	}
	if strings.Contains(mj, "aigw-real-token") || cfg.Providers["k11"].BaseURL != "http://ai.k11.home.mesh/v1" {
		t.Fatalf("pi's models.json:\n%s", mj)
	}
}

// pi not installed on the machine is offered for cages alone: the cage
// brings its own (ADR-094). An uncaged session of it is refused, saying why.
func TestPiNotInstalledIsOfferedCagedOnly(t *testing.T) {
	m := newTestManager(t, t.TempDir())
	m.Register(Pi{}, "")
	var pi *HarnessInfo
	for _, h := range m.Harnesses() {
		if h.Name == "pi" {
			h := h
			pi = &h
		}
	}
	if pi == nil || !pi.CagedOnly {
		t.Fatalf("pi offered as %+v", pi)
	}
	if _, err := m.CreateWith("bare", t.TempDir(), "pi"); err == nil || !strings.Contains(err.Error(), "only in a cage") {
		t.Fatalf("an uncaged session of a pi not installed: %v", err)
	}
	m.Register(Pi{}, "/usr/bin/pi")
	for _, h := range m.Harnesses() {
		if h.Name == "pi" && h.CagedOnly {
			t.Fatal("still caged-only once pi is installed")
		}
	}
	if _, err := m.CreateWith("bare", t.TempDir(), "pi"); err != nil {
		t.Fatalf("an uncaged session once pi is installed: %v", err)
	}
}

// The image build's progress, as the apps show it while the first cage waits.
func TestBuildStepIsSaidPlainly(t *testing.T) {
	for line, want := range map[string]string{
		"STEP 1/9: FROM docker.io/library/node:22-bookworm-slim AS workbench":                  "step 1/9: the base image",
		"STEP 3/9: RUN npm install -g @earendil-works/pi-coding-agent@1.1.0 && npm cache":      "step 3/9: installing pi",
		"STEP 2/9: RUN apt-get update && apt-get install -y --no-install-recommends":           "step 2/9: installing tools",
		"STEP 9/9: COMMIT localhost/shrooms-workbench:latest":                                  "step 9/9: saving the image",
		"Copying blob sha256:4f4fb700ef54461cfa02571ae0db9a0dc1e0cdb5577484a6d75e68dc38e8acc1": "downloading the base image",
		"Get:1 http://deb.debian.org/debian bookworm InRelease [151 kB]":                       "",
	} {
		if got := buildStep(line); got != want {
			t.Errorf("%q: %q, want %q", line, got, want)
		}
	}
}
