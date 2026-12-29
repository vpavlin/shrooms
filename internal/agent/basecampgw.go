package agent

// AI Gateway as one of the model gateway's upstreams (ADR-094, ADR-059).
//
// AI Gateway is Basecamp's way to models: local runtimes, keyed providers,
// Private AI and Routstr, paid from the Cashu wallet. It serves an
// OpenAI-compatible endpoint on the machine's loopback with a bearer token.
// A caged session gets it as the upstream "basecamp": the agent holds the
// token and adds it on the way out, as it does every upstream's key, and the
// cage holds a dummy.
//
// The token is set by the machine's own user only, over the agent's socket.
// shrooms_agents_core fetches it from ai_gateway_core and sets it here, so
// nobody copies it by hand. Neither a mesh peer nor a cage can set or read
// it: one could point the agent's sessions at a model of its choosing, the
// other take the key it is never meant to hold.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// BasecampUpstream is the upstream's name, and the provider pi gets for it.
const BasecampUpstream = "basecamp"

// BasecampGateway is AI Gateway's local endpoint as the agent keeps it. The
// models are what /v1/models answered when it was set: the cage's harness
// is told about these, so it can offer them before asking anything.
type BasecampGateway struct {
	Base   string         `json:"base"` // http://127.0.0.1:11500, without /v1
	Token  string         `json:"token"`
	Models []GatewayModel `json:"models,omitempty"`
	Set    time.Time      `json:"set"`
}

// GatewayModel is one model AI Gateway offers.
type GatewayModel struct {
	ID string `json:"id"`
}

func (m *Manager) basecampGatewayPath() string {
	return filepath.Join(m.dir, "basecamp-gateway.json")
}

// BasecampGatewayConfig is the gateway as set, or nil.
func (m *Manager) BasecampGatewayConfig() *BasecampGateway {
	b, err := os.ReadFile(m.basecampGatewayPath())
	if err != nil {
		return nil
	}
	var g BasecampGateway
	if json.Unmarshal(b, &g) != nil || g.Base == "" {
		return nil
	}
	return &g
}

// loopbackBase is base as an http:// URL on this machine's loopback, without
// a trailing /v1, or an error. AI Gateway listens on 127.0.0.1 only, and a
// base anywhere else would send the token there.
func loopbackBase(base string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("the gateway's address must be http://127.0.0.1:PORT")
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); (ip == nil || !ip.IsLoopback()) && host != "localhost" {
		return "", fmt.Errorf("the gateway must be on this machine's loopback, not %q", host)
	}
	p := strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), "/v1")
	if p != "" {
		return "", errors.New("the gateway's address takes no path beyond /v1")
	}
	return "http://" + u.Host, nil
}

// SetBasecampGateway keeps AI Gateway's endpoint and token, after asking it
// for its models with them: a wrong token or a gateway that is off is said
// now, not on a session's first turn.
func (m *Manager) SetBasecampGateway(ctx context.Context, base, token string) (*BasecampGateway, error) {
	b, err := loopbackBase(base)
	if err != nil {
		return nil, err
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errors.New("no token: AI Gateway's local endpoint needs one")
	}
	lookup, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	models, err := gatewayModels(lookup, m.gatewayClient(), b, token)
	if err != nil {
		return nil, err
	}
	g := &BasecampGateway{Base: b, Token: token, Models: models, Set: time.Now().UTC()}
	raw, _ := json.MarshalIndent(g, "", "  ")
	tmp := m.basecampGatewayPath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, m.basecampGatewayPath()); err != nil {
		return nil, err
	}
	return g, nil
}

// ClearBasecampGateway forgets it.
func (m *Manager) ClearBasecampGateway() error {
	err := os.Remove(m.basecampGatewayPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// gatewayModels asks the gateway what it offers.
func gatewayModels(ctx context.Context, c *http.Client, base, token string) ([]GatewayModel, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/models", nil)
	if err != nil {
		return nil, err
	}
	// The Host is the base's own, 127.0.0.1:PORT, which is the one AI Gateway
	// accepts: it refuses others, against DNS rebinding.
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("AI Gateway does not answer at %s: is its local endpoint on (AI Gateway, Settings)? %w", base, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, errors.New("AI Gateway refused the token: it may have been rotated")
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("AI Gateway answered %s to /v1/models", resp.Status)
	}
	var list struct {
		Data []GatewayModel `json:"data"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("AI Gateway's model list is not one: %w", err)
	}
	return list.Data, nil
}

// basecampUpstream is the upstream, when the gateway is set.
func (m *Manager) basecampUpstream() (upstream, bool) {
	g := m.BasecampGatewayConfig()
	if g == nil {
		return upstream{}, false
	}
	return upstream{base: g.Base, auth: func(h http.Header) error {
		// Read again on every request: a token rotated and set anew is used
		// at once, and one cleared stops being sent.
		now := m.BasecampGatewayConfig()
		if now == nil {
			return errors.New("AI Gateway is no longer set on this machine's agent")
		}
		h.Set("Authorization", "Bearer "+now.Token)
		return nil
	}}, true
}

// basecampGateway: GET says whether it is set and what it offers,
// never the token; PUT sets it, DELETE forgets it. The machine's own user
// only, over the agent's socket.
func (h *handler) basecampGateway(w http.ResponseWriter, r *http.Request) {
	if !overSocket(r) {
		fail(w, http.StatusForbidden, errors.New("AI Gateway is set by this machine's own user, over the agent's socket"))
		return
	}
	switch r.Method {
	case http.MethodGet:
		g := h.m.BasecampGatewayConfig()
		if g == nil {
			writeJSON(w, http.StatusOK, map[string]any{"set": false})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"set": true, "base": g.Base, "models": g.Models, "since": g.Set})
	case http.MethodPut:
		var req struct {
			Base  string `json:"base"`
			Token string `json:"token"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		g, err := h.m.SetBasecampGateway(r.Context(), req.Base, req.Token)
		if err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"set": true, "base": g.Base, "models": g.Models, "since": g.Set})
	case http.MethodDelete:
		if err := h.m.ClearBasecampGateway(); err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
