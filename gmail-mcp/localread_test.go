package main

import (
	"context"
	"net/http"
	"net/http/httptest"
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
	local := httptest.NewServer(s.localReadHandler())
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
