package agentgateway_test

import (
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/O2-CONNECTIVE/rescue-host/backend/internal/agentgateway"
)

// The IdP ends an OAuth session 720h after it was created, and ChatGPT then
// shows only an internal error without offering to reconnect. The creation
// time is the timestamp of the token's oauth_provider/authorization_code amr
// entry. Three days before the end, every tools/call answers with a result
// whose _meta["mcp/www_authenticate"] makes ChatGPT offer its reconnect card,
// which redoes OAuth and calls the same tool again.
const (
	reconnectText     = "接続の期限が近づいています。再接続してください"
	testMetadataURL   = "https://gateway.example.invalid/.well-known/oauth-protected-resource/mcp"
	sessionTimebox    = 720 * time.Hour
	authorizationCode = "oauth_provider/authorization_code"
)

var consentedScopes = []any{"openid", "email", "offline_access"}

// sessionToken is an IdP access token whose OAuth session ends after left.
func sessionToken(t *testing.T, subject string, left time.Duration) string {
	return sessionTokenAt(t, subject, time.Now().Add(left-sessionTimebox))
}

func sessionTokenAt(t *testing.T, subject string, created time.Time) string {
	return amrToken(t, subject, []any{
		map[string]any{"method": "password", "timestamp": time.Now().Add(-time.Hour).Unix()},
		map[string]any{"method": authorizationCode, "timestamp": created.Unix()},
	})
}

func amrToken(t *testing.T, subject string, amr []any) string {
	c := claims(subject)
	c["amr"] = amr
	return sign(t, edHeader(), c, issuerKey)
}

func (r *rig) callerWith(bearer string) *caller {
	return &caller{r: r, bearer: bearer, sid: r.open(bearer), next: 100}
}

// call returns the whole JSON-RPC result of one tools/call answered with 200.
func (c *caller) call(name string, args map[string]any) map[string]any {
	c.r.t.Helper()
	c.next++
	res := c.r.do(http.MethodPost, c.bearer, c.sid, rpc(c.next, "tools/call", map[string]any{"name": name, "arguments": args}), nil)
	result, ok := res.message["result"].(map[string]any)
	if res.status != http.StatusOK || !ok || res.message["id"] != float64(c.next) {
		c.r.t.Fatalf("tools/call %s = %d %s", name, res.status, res.body)
	}
	return result
}

func assertReconnect(t *testing.T, name string, result map[string]any) {
	t.Helper()
	want := map[string]any{
		"isError": true,
		"content": []any{map[string]any{"type": "text", "text": reconnectText}},
		"_meta": map[string]any{"mcp/www_authenticate": []any{
			`Bearer resource_metadata="` + testMetadataURL + `", error="invalid_token", error_description="` + reconnectText + `"`,
		}},
	}
	if !reflect.DeepEqual(result, want) {
		t.Fatalf("%s = %v, want the reconnect result", name, result)
	}
}

// reachedMac proves the call was not intercepted: an unknown command_id is
// answered by the approved Mac Session itself.
func reachedMac(t *testing.T, c *caller) {
	t.Helper()
	result := c.call("rescue_status", map[string]any{"command_id": "0123456789abcdef0123456789abcdef"})
	if _, ok := result["_meta"]; ok || result["structuredContent"].(map[string]any)["error"] != "not_found" {
		t.Fatalf("rescue_status = %v, want the Mac's not_found", result)
	}
}

func TestToolsRunWhileMoreThanThreeDaysRemain(t *testing.T) {
	r := newRig(t, 0)
	r.approve(0, 30*time.Second)
	reachedMac(t, r.callerWith(sessionToken(t, subjects[0], 73*time.Hour)))
}

func TestToolCallsAskToReconnectWithinThreeDays(t *testing.T) {
	r := newRig(t, 0)
	m := r.approve(0, 30*time.Second)
	c := r.callerWith(sessionToken(t, subjects[0], 71*time.Hour))

	// initialize (in callerWith) and tools/list still answer, so the
	// connector stays usable until a tool is called.
	list := r.do(http.MethodPost, c.bearer, c.sid, rpc(1, "tools/list", nil), nil)
	if list.status != http.StatusOK || len(list.message["result"].(map[string]any)["tools"].([]any)) != 4 {
		t.Fatalf("tools/list = %d %s", list.status, list.body)
	}

	// The answer comes before the tool name and arguments are examined, so
	// ChatGPT always gets the card and never an argument error first.
	assertReconnect(t, "valid call", c.call("rescue_start", map[string]any{"request_id": "req-1", "command": "id -un\n", "timeout_ms": 60000}))
	assertReconnect(t, "missing arguments", c.call("rescue_start", map[string]any{}))
	assertReconnect(t, "unknown tool", c.call("no_such_tool", map[string]any{}))
	m.runtime.mu.Lock()
	starts := m.runtime.starts
	m.runtime.mu.Unlock()
	if starts != 0 {
		t.Fatalf("Mac shell starts = %d, want none", starts)
	}
}

// A discovery-only session would otherwise end with 404; the reconnect result
// comes first there too.
func TestDiscoverySessionAsksToReconnectWithinThreeDays(t *testing.T) {
	r := newRig(t, 0)
	assertReconnect(t, "discovery call", r.callerWith(sessionToken(t, subjects[0], time.Hour)).call("rescue_start", map[string]any{}))
}

// The card appears once less than 72h remain, not at exactly 72h. The
// gateway clock is fixed so the boundary is exact.
func TestReconnectStartsOnceLessThanThreeDaysRemain(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	r := newModeRig(t, agentgateway.Config{Verifier: verifier(t), Clock: func() time.Time { return now }})
	edge := now.Add(72*time.Hour - sessionTimebox)
	exactly := r.callerWith(sessionTokenAt(t, subjects[0], edge))
	res := r.do(http.MethodPost, exactly.bearer, exactly.sid, rpc(7, "tools/call", map[string]any{"name": "rescue_start", "arguments": map[string]any{}}), nil)
	if _, isResult := res.message["result"]; isResult || res.message["error"] == nil {
		t.Fatalf("exactly 72h left = %d %s, want the usual argument error", res.status, res.body)
	}
	assertReconnect(t, "one second less", r.callerWith(sessionTokenAt(t, subjects[1], edge.Add(-time.Second))).call("rescue_start", map[string]any{}))
}

// Tokens whose amr has no authorization_code entry, or no amr at all, keep
// today's behaviour even when other amr entries are old.
func TestTokensWithoutAuthorizationCodeKeepToolCalls(t *testing.T) {
	old := time.Now().Add(-sessionTimebox).Unix()
	for name, bearer := range map[string]string{
		"password only": amrToken(t, subjects[0], []any{map[string]any{"method": "password", "timestamp": old}}),
		"no amr":        token(t, subjects[0]),
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, 0)
			r.approve(0, 30*time.Second)
			reachedMac(t, r.callerWith(bearer))
		})
	}
}

// ChatGPT shows the reconnect card only for tools that declare oauth2. The
// scopes are the ones the tether ChatGPT connector holds consent for in the
// IdP, so a reconnect asks for nothing new, plus the verifier's required
// scope (this rig requires testScope) so the new token passes the check.
func TestToolsDeclareOAuthSecuritySchemes(t *testing.T) {
	want := []any{map[string]any{"type": "oauth2", "scopes": append(append([]any{}, consentedScopes...), testScope)}}
	for name, approved := range map[string]bool{"route": true, "discovery": false} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, 0)
			if approved {
				r.approve(0, 30*time.Second)
			}
			c := r.caller(0)
			list := r.do(http.MethodPost, c.bearer, c.sid, rpc(1, "tools/list", nil), nil)
			tools, _ := list.message["result"].(map[string]any)["tools"].([]any)
			if list.status != http.StatusOK || len(tools) == 0 {
				t.Fatalf("tools/list = %d %s", list.status, list.body)
			}
			for _, raw := range tools {
				tool := raw.(map[string]any)
				meta, _ := tool["_meta"].(map[string]any)
				// Only under _meta: the resident CLI refuses unknown top-level members.
				if _, top := tool["securitySchemes"]; top || meta == nil || !reflect.DeepEqual(meta["securitySchemes"], want) {
					t.Fatalf("%v: securitySchemes = %v, _meta = %v", tool["name"], tool["securitySchemes"], tool["_meta"])
				}
			}
		})
	}
}

// In Access mode the edge owns OAuth, so tools declare no scheme.
func TestAccessModeToolsDeclareNoSecuritySchemes(t *testing.T) {
	r := newAccessRig(t)
	c := r.caller(0)
	list := r.do(http.MethodPost, c.bearer, c.sid, rpc(1, "tools/list", nil), nil)
	tools, _ := list.message["result"].(map[string]any)["tools"].([]any)
	if list.status != http.StatusOK || len(tools) == 0 {
		t.Fatalf("tools/list = %d %s", list.status, list.body)
	}
	for _, raw := range tools {
		tool := raw.(map[string]any)
		if _, ok := tool["securitySchemes"]; ok {
			t.Fatalf("%v declares securitySchemes in Access mode", tool["name"])
		}
		if meta, ok := tool["_meta"].(map[string]any); ok && meta["securitySchemes"] != nil {
			t.Fatalf("%v declares _meta.securitySchemes in Access mode", tool["name"])
		}
	}
}
