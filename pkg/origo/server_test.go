package origo

import (
	"context"

	"encoding/json"
	keymaster "github.com/amxv/keymaster/resource"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testResource = "https://api.origo.ashray.xyz/mcp"

// validToken stands for a fresh valid token from the current test issuer.
const validToken = "valid-test-token"

var currentIssuer *keymaster.TestIssuer

// testIssuer makes Handler trust a fresh in-memory keymaster issuer.
func testIssuer(t *testing.T) *keymaster.TestIssuer {
	t.Helper()
	issuer, err := keymaster.NewTestIssuer(testResource)
	if err != nil {
		t.Fatal(err)
	}
	previous := keymasterConfig
	keymasterConfig = func() (keymaster.Config, error) { return issuer.Config(), nil }
	currentIssuer = issuer
	t.Cleanup(func() { keymasterConfig, currentIssuer = previous, nil })
	return issuer
}

func request(t *testing.T, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	if token == validToken {
		token = currentIssuer.Token(nil)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", "2025-11-25")
	response := httptest.NewRecorder()
	Handler().ServeHTTP(response, req)
	return response
}

func TestDataSchemasExposeExactEnumsAndNonNullableCalls(t *testing.T) {
	testIssuer(t)
	result := request(t, validToken, `{"jsonrpc":"2.0","id":12,"method":"tools/list","params":{}}`)
	if result.Code != 200 {
		t.Fatalf("tools/list failed: %s", result.Body.String())
	}
	var decoded struct {
		Result struct {
			Tools []struct {
				Name        string         `json:"name"`
				InputSchema map[string]any `json:"inputSchema"`
				Annotations map[string]any `json:"annotations"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(result.Body.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	schemas := map[string]map[string]any{}
	for _, tool := range decoded.Result.Tools {
		if tool.Annotations["readOnlyHint"] != true {
			t.Fatalf("%s was not marked read-only", tool.Name)
		}
		if tool.Annotations["openWorldHint"] != false || tool.Annotations["destructiveHint"] != false {
			t.Fatalf("%s must set openWorldHint and destructiveHint to false: %v", tool.Name, tool.Annotations)
		}
		schemas[tool.Name] = tool.InputSchema
	}
	if len(schemas) != 5 {
		t.Fatalf("expected five tools, got %d", len(schemas))
	}
	props := func(name string) map[string]any { return schemas[name]["properties"].(map[string]any) }
	mode := props("research")["mode"].(map[string]any)
	view := props("research")["view"].(map[string]any)
	if mode["type"] != "string" || len(mode["enum"].([]any)) != 2 ||
		view["type"] != "string" || len(view["enum"].([]any)) != 3 {
		t.Fatalf("research discovery schemas are not typed: mode=%#v view=%#v", mode, view)
	}
	incl := props("research")["include"].(map[string]any)
	if incl["type"] != "array" || len(incl["items"].(map[string]any)["enum"].([]any)) != 3 {
		t.Fatalf("include does not constrain allowed options: %#v", incl)
	}
	calls := props("execute")["calls"].(map[string]any)
	if _, present := props("execute")["max_credits"]; present {
		t.Fatal("execute still exposes credit-budget control")
	}
	if calls["type"] != "array" || calls["minItems"] != float64(1) || calls["maxItems"] != float64(10) {
		t.Fatalf("execute calls must be non-null and 1–10 items: %#v", calls)
	}
}

func TestServerRequiresKeymasterConfiguration(t *testing.T) {
	for name, value := range map[string]string{"KEYMASTER_ISSUER": "", "MCP_RESOURCE_URL": testResource, "KEYMASTER_OWNER_SUBJECT": "owner"} {
		t.Setenv(name, value)
	}
	response := request(t, "", `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("without keymaster configuration: expected 503, got %d", response.Code)
	}
}

func TestServerAuthentication(t *testing.T) {
	issuer := testIssuer(t)
	for _, token := range []string{"", "wrong", issuer.Token(map[string]any{"aud": "https://other.example.com/mcp"})} {
		response := request(t, token, `{}`)
		if response.Code != http.StatusUnauthorized || !strings.Contains(response.Header().Get("WWW-Authenticate"), `resource_metadata="https://api.origo.ashray.xyz/.well-known/oauth-protected-resource/mcp"`) {
			t.Fatalf("token %q: expected a 401 challenge, got %d %v", token, response.Code, response.Header())
		}
		if response.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("no-store header missing")
		}
	}
	// The old URL key no longer authenticates anything.
	legacy := httptest.NewRequest(http.MethodPost, "/mcp?key=old-secret", strings.NewReader(`{}`))
	recorder := httptest.NewRecorder()
	Handler().ServeHTTP(recorder, legacy)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("legacy key URL: expected 401, got %d", recorder.Code)
	}
	for _, path := range []string{"/.well-known/oauth-protected-resource/mcp", "/api/mcp?keymaster=metadata"} {
		recorder := httptest.NewRecorder()
		Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"resource":"https://api.origo.ashray.xyz/mcp"`) {
			t.Fatalf("metadata %s: %d %s", path, recorder.Code, recorder.Body.String())
		}
	}
	response := request(t, validToken, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"name":"origo"`) {
		t.Fatalf("initialize failed: %d %s", response.Code, response.Body.String())
	}
}

func TestFiveToolsWithProgressiveDataInterface(t *testing.T) {
	testIssuer(t)
	response := request(t, validToken, `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`)
	if response.Code != http.StatusOK {
		t.Fatalf("tools/list failed: %d %s", response.Code, response.Body.String())
	}
	text := response.Body.String()
	if !strings.Contains(text, `"name":"read_link"`) || !strings.Contains(text, `"name":"map_site"`) ||
		!strings.Contains(text, `"name":"research"`) || !strings.Contains(text, `"name":"inspect"`) ||
		!strings.Contains(text, `"name":"execute"`) || strings.Contains(text, `"name":"search"`) {
		t.Fatalf("unexpected tools: %s", text)
	}
	if count := strings.Count(text, `"name":`); count != 5 {
		t.Fatalf("expected exactly 5 tools, got %d: %s", count, text)
	}
	if count := strings.Count(text, `"readOnlyHint":true`); count != 5 {
		t.Fatalf("expected all five MCP tools to declare readOnlyHint=true, got %d: %s", count, text)
	}
	for _, hint := range []string{`"openWorldHint":false`, `"destructiveHint":false`} {
		if count := strings.Count(text, hint); count != 5 {
			t.Fatalf("expected all five MCP tools to declare %s, got %d: %s", hint, count, text)
		}
	}
	if strings.Contains(text, `"readOnlyHint":false`) || strings.Contains(text, `"openWorldHint":true`) || strings.Contains(text, `"destructiveHint":true`) {
		t.Fatalf("unexpected non-read-only or open-world/destructive annotations: %s", text)
	}
}

func TestQuestionIsOptionalOnReadLinkOnly(t *testing.T) {
	testIssuer(t)
	response := request(t, validToken, `{"jsonrpc":"2.0","id":4,"method":"tools/list","params":{}}`)
	if response.Code != http.StatusOK {
		t.Fatalf("list tools: %s", response.Body.String())
	}
	text := response.Body.String()
	if !strings.Contains(text, `"question"`) || !strings.Contains(text, `"required":["url"]`) {
		t.Fatalf("question should be optional; URL remains required: %s", text)
	}
}

func TestStaticToolsDoNotKeepSubscriptionsOpen(t *testing.T) {
	testIssuer(t)
	const meta = `"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"test","version":"1"},"io.modelcontextprotocol/clientCapabilities":{}`
	post := func(method, params string) *httptest.ResponseRecorder {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/mcp",
			strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"`+method+`","params":`+params+`}`))
		req.Header.Set("Authorization", "Bearer "+currentIssuer.Token(nil))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Mcp-Protocol-Version", "2026-07-28")
		req.Header.Set("Mcp-Method", method)
		response := httptest.NewRecorder()
		Handler().ServeHTTP(response, req)
		if ctx.Err() != nil {
			t.Fatalf("%s did not finish before cancellation: %s", method, response.Body.String())
		}
		if response.Code != http.StatusOK {
			t.Fatalf("%s failed: %d %s", method, response.Code, response.Body.String())
		}
		return response
	}
	discover := post("server/discover", `{"_meta":{`+meta+`}}`)
	var info struct {
		Result struct {
			Capabilities struct {
				Tools   *struct{ ListChanged bool }
				Logging *struct{}
			}
		}
	}
	if err := json.Unmarshal(discover.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	caps := info.Result.Capabilities
	if caps.Tools == nil || caps.Tools.ListChanged || caps.Logging == nil {
		t.Fatalf("expected static tools and preserved logging: %s", discover.Body.String())
	}
	listen := post("subscriptions/listen", `{"_meta":{`+meta+`},"notifications":{"toolsListChanged":true}}`)
	body := listen.Body.String()
	if listen.Header().Get("Content-Type") != "text/event-stream" ||
		!strings.Contains(body, `"method":"notifications/subscriptions/acknowledged"`) ||
		!strings.Contains(body, `"notifications":{}`) ||
		!strings.Contains(body, `"resultType":"complete"`) {
		t.Fatalf("expected empty acknowledgement and completed SSE response, got %s", body)
	}
}
