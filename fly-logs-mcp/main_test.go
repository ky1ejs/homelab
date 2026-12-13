package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/superfly/macaroon/flyio"
	"github.com/superfly/macaroon/resset"
)

func testEnv(t *testing.T, over map[string]string) func(string) string {
	env := map[string]string{
		"OAUTH_ISSUER":           "https://auth.example.com",
		"OAUTH_RESOURCE":         "https://fly-logs-mcp.example.ts.net/mcp",
		"OAUTH_ALLOWED_SUBJECTS": "user_01",
		"OAUTH_ALLOWED_CLIENTS":  testClient,
		"FLY_API_TOKEN":          "FlyV1 " + mintFly(t, flyio.LocationPermission, readOnlyOrg(42)),
		"FLY_LOGS_APPS":          "orca-api, orca-web",
	}
	for k, v := range over {
		env[k] = v
	}
	return func(k string) string { return env[k] }
}

func TestLoadConfig(t *testing.T) {
	c, err := loadConfig(testEnv(t, nil), tokenNow)
	if err != nil {
		t.Fatal(err)
	}
	if c.addr != ":8080" || strings.Join(c.apps, ",") != "orca-api,orca-web" || c.token.orgID != 42 {
		t.Errorf("config = %+v", c)
	}
}

func TestLoadConfigFailsClosed(t *testing.T) {
	writable := "FlyV1 " + mintFly(t, flyio.LocationPermission, &flyio.Organization{ID: 42, Mask: resset.ActionAll})
	cases := map[string]map[string]string{
		"no issuer":         {"OAUTH_ISSUER": ""},
		"no resource":       {"OAUTH_RESOURCE": ""},
		"resource not /mcp": {"OAUTH_RESOURCE": "https://fly-logs-mcp.example.ts.net/"},
		"resource http":     {"OAUTH_RESOURCE": "http://fly-logs-mcp.example.ts.net/mcp"},
		"no subjects":       {"OAUTH_ALLOWED_SUBJECTS": " , "},
		"no clients":        {"OAUTH_ALLOWED_CLIENTS": ""},
		"no token":          {"FLY_API_TOKEN": ""},
		"writable token":    {"FLY_API_TOKEN": writable},
		"no apps":           {"FLY_LOGS_APPS": ""},
		"app upper case":    {"FLY_LOGS_APPS": "Orca-API"},
		"app with slash":    {"FLY_LOGS_APPS": "orca-api/../x"},
		"app twice":         {"FLY_LOGS_APPS": "orca-api,orca-api"},
		"app wildcard":      {"FLY_LOGS_APPS": "*"},
	}
	for name, over := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := loadConfig(testEnv(t, over), tokenNow)
			if err == nil {
				t.Fatal("accepted")
			}
			if strings.Contains(err.Error(), "fm2_") {
				t.Errorf("error quotes the token: %v", err)
			}
		})
	}
}

func testServer(t *testing.T) (*server, *fakeAS, *fakeFly) {
	as := newFakeAS(t)
	f := newFakeFly(t)
	tl := testTools(f.client(t))
	return &server{oauth: testVerifier(as), tools: tl, log: quietLogger(), rejected: newRateLog(quietLogger(), 0)}, as, f
}

func TestHandlerNeedsAToken(t *testing.T) {
	s, _, f := testServer(t)
	h := s.handler()
	for _, auth := range []string{"", "Bearer not-a-jwt", testAuth} {
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`))
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Header().Get("WWW-Authenticate"), "resource_metadata") {
			t.Errorf("%q: status %d, challenge %q", auth, rec.Code, rec.Header().Get("WWW-Authenticate"))
		}
	}
	if f.hits.Load() != 0 {
		t.Error("an unauthenticated request reached Fly")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("healthz %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, resourceMetadataPath+"/mcp", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "fly-logs-mcp.example.ts.net/mcp") {
		t.Errorf("metadata %d %s", rec.Code, rec.Body.String())
	}
}

// End to end through the MCP client: a signed-in caller lists the tools,
// sees only read-only ones, and reads logs.
func TestEndToEnd(t *testing.T) {
	s, as, f := testServer(t)
	f.pages = [][]fakeEntry{{{ts(1), "hello from orca", "info", "e2865641be1d89", "ewr"}}}
	srv := httptest.NewServer(s.handler())
	defer srv.Close()
	tok := as.mint(t, "user_kyle", testResource, time.Now().Add(time.Hour))
	hc := &http.Client{Transport: bearerRT{tok}}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	sess, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: srv.URL + "/mcp", HTTPClient: hc}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	list, err := sess.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s is not marked read-only", tool.Name)
		}
	}
	if strings.Join(names, ",") != "list_apps,read_logs" {
		t.Errorf("tools = %v", names)
	}
	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{Name: "read_logs", Arguments: map[string]any{"app": "orca-api", "lines": 5}})
	if err != nil {
		t.Fatal(err)
	}
	if out := resultText(res); res.IsError || !strings.Contains(out, "hello from orca") {
		t.Errorf("read_logs = %q", out)
	}
}

type bearerRT struct{ tok string }

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.tok)
	return http.DefaultTransport.RoundTrip(r)
}
