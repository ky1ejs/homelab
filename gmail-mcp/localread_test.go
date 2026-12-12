package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestLocalReadListener: the local listener needs no token, offers only the
// two read tools, and leaves the public /mcp behind OAuth.
func TestLocalReadListener(t *testing.T) {
	as := newFakeAS(t)
	g := newFakeGmail(t)
	public := testServer(t, as, g)
	s := &server{oauth: testVerifier(as), tools: &tools{gmail: g.client(), uploads: newUploadStore(), heavySlots: make(chan struct{}, maxHeavyCalls), log: quietLogger()}, log: quietLogger()}
	local := httptest.NewServer(s.localReadHandler(netip.MustParsePrefix("127.0.0.1/32")))
	t.Cleanup(local.Close)
	ctx := context.Background()

	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, &mcp.StreamableClientTransport{Endpoint: local.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	list, err := cs.ListTools(ctx, nil)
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
	slices.Sort(names)
	if want := []string{"read_thread", "search_threads"}; !slices.Equal(names, want) {
		t.Fatalf("tools = %v, want %v", names, want)
	}

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "search_threads", Arguments: map[string]any{"query": "newer_than:1d"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("search refused: %s", text(res))
	}
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "send_message", Arguments: map[string]any{
		"to": []string{"friend@example.com"}, "subject": "Hi", "body": "Hello",
	}})
	if err == nil && !res.IsError {
		t.Fatal("send_message ran on the local read listener")
	}
	g.mu.Lock()
	for _, c := range g.calls {
		if c.Method != http.MethodGet {
			t.Errorf("local listener made a %s to Gmail %s", c.Method, c.Path)
		}
	}
	g.mu.Unlock()

	resp, err := http.Get(local.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("healthz = %d", resp.StatusCode)
	}
	for _, path := range []string{"/uploads/x", "/.well-known/oauth-protected-resource"} {
		resp, err := http.Get(local.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("local %s = %d, want 404", path, resp.StatusCode)
		}
	}

	req, _ := http.NewRequest(http.MethodPost, public.URL+"/mcp", strings.NewReader(`{}`))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("public /mcp without a token = %d, want 401", resp.StatusCode)
	}
}

func TestLocalReadAddrConfig(t *testing.T) {
	for _, tc := range []struct {
		addr string
		ok   bool
	}{{"", true}, {":8090", true}, {"0.0.0.0:8090", true}, {"8090", false}, {":8080", false}} {
		_, err := checkLocalReadAddr(tc.addr, ":8080")
		if (err == nil) != tc.ok {
			t.Errorf("%q: err = %v, want ok=%v", tc.addr, err, tc.ok)
		}
	}
}

// The listener answers only the read network, and never its gateway (the
// NAS host).
func TestLocalReadRefusesOtherCallers(t *testing.T) {
	s := &server{tools: &tools{gmail: newFakeGmail(t).client(), uploads: newUploadStore(), heavySlots: make(chan struct{}, maxHeavyCalls), log: quietLogger()}, log: quietLogger()}
	for name, tc := range map[string]struct {
		allow string
		want  int
	}{
		"inside":       {"127.0.0.1/32", http.StatusOK},
		"outside":      {"172.31.90.0/28", http.StatusForbidden},
		"gateway":      {"127.0.0.0/24", http.StatusForbidden},
		"unset prefix": {"", http.StatusForbidden},
	} {
		var allow netip.Prefix
		if tc.allow != "" {
			allow = netip.MustParsePrefix(tc.allow)
		}
		srv := httptest.NewServer(s.localReadHandler(allow))
		for _, path := range []string{"/healthz", "/mcp"} {
			req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if path == "/healthz" && resp.StatusCode != tc.want {
				t.Errorf("%s %s = %d, want %d", name, path, resp.StatusCode, tc.want)
			}
			if path == "/mcp" && tc.want == http.StatusForbidden && resp.StatusCode != http.StatusForbidden {
				t.Errorf("%s %s = %d, want 403", name, path, resp.StatusCode)
			}
		}
		srv.Close()
	}
}

func TestLocalCallerAllowed(t *testing.T) {
	p := netip.MustParsePrefix("172.31.90.0/28")
	for addr, want := range map[string]bool{
		"172.31.90.2:5000":         true,
		"172.31.90.14:5000":        true,
		"[::ffff:172.31.90.3]:443": true,
		"172.31.90.1:5000":         false, // the gateway: the NAS host
		"172.31.90.16:5000":        false,
		"172.31.91.2:5000":         false,
		"10.0.0.2:5000":            false,
		"[::1]:5000":               false,
		"not an address":           false,
	} {
		if got := localCallerAllowed(p, addr); got != want {
			t.Errorf("%s: %v, want %v", addr, got, want)
		}
	}
}

func TestLocalReadAllowConfig(t *testing.T) {
	setGoodEnv(t)
	t.Setenv("LOCAL_READ_ADDR", ":8090")
	for _, raw := range []string{"", " ", "172.31.90.0", "172.31.90.5/28", "172.31.90.0/31", "10.0.0.0/8", "fd00::/64", "x"} {
		t.Setenv("LOCAL_READ_ALLOW_CIDR", raw)
		if _, err := loadConfig(false); err == nil {
			t.Errorf("LOCAL_READ_ALLOW_CIDR %q accepted", raw)
		}
	}
	t.Setenv("LOCAL_READ_ALLOW_CIDR", " 172.31.90.0/28 ")
	c, err := loadConfig(false)
	if err != nil || c.localReadAllow != netip.MustParsePrefix("172.31.90.0/28") {
		t.Errorf("good CIDR: %v %v", c, err)
	}
	// Not needed without the listener.
	t.Setenv("LOCAL_READ_ADDR", "")
	t.Setenv("LOCAL_READ_ALLOW_CIDR", "")
	if _, err := loadConfig(false); err != nil {
		t.Errorf("no listener, no CIDR: %v", err)
	}
}
