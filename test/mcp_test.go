package test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"cronotopia/acta"
	"cronotopia/corpus"
	"cronotopia/web"

	"zombiezen.com/go/sqlite"
)

func setupWebTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	mockAPI := startMockEmbeddingServer(t)
	pool, _ := openTestPool(t)

	withTestConn(t, pool, func(conn *sqlite.Conn) {
		seedFullDatabase(t, conn)
	})

	eng := corpus.NewEngine(corpus.Config{
		Api:     true,
		ApiUrl:  mockAPI.URL,
		Model:   "mock",
		Ann:     true,
		AnnSize: 8,
	})
	if err := eng.ProcessEmbeddings(pool); err != nil {
		t.Fatalf("ProcessEmbeddings: %v", err)
	}

	srv := web.NewServer(pool, eng, "CronotopiaTest", "0.0.1")
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)
	return ts
}

func TestWebRESTEndpoints(t *testing.T) {
	ts := setupWebTestServer(t)

	// /api/settings
	resp, err := http.Get(ts.URL + "/api/settings")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/settings failed: status=%v err=%v", resp.StatusCode, err)
	}
	var settings web.SettingsResponse
	_ = json.NewDecoder(resp.Body).Decode(&settings)
	resp.Body.Close()
	if !settings.Capabilities.Acta || !settings.Capabilities.Lexical || !settings.Capabilities.Semantic || !settings.Capabilities.Map || !settings.Capabilities.Elevation || !settings.Capabilities.Media {
		t.Fatalf("expected all capabilities true, got %+v", settings.Capabilities)
	}

	// /api/search
	resp, err = http.Get(ts.URL + "/api/search?query=Rubicon")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/search failed: %v", err)
	}
	var searchRes []acta.SearchResult
	_ = json.NewDecoder(resp.Body).Decode(&searchRes)
	resp.Body.Close()
	if len(searchRes) == 0 || searchRes[0].EntityID != 1048 {
		t.Fatalf("unexpected /api/search results: %+v", searchRes)
	}

	// /api/article
	resp, err = http.Get(ts.URL + "/api/article?entity_id=8467")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/article failed: %v", err)
	}
	var art acta.ArticleResult
	_ = json.NewDecoder(resp.Body).Decode(&art)
	resp.Body.Close()
	if art.Title != "Rome" {
		t.Fatalf("unexpected /api/article title: %q", art.Title)
	}

	// /api/media with Range header
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/media?id=1", nil)
	req.Header.Set("Range", "bytes=0-5")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("GET /api/media range failed: status=%v err=%v", resp.StatusCode, err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "Gallia" {
		t.Fatalf("expected 'Gallia', got %q", string(body))
	}

	// /tiles and /tiles/elevations
	for _, p := range []string{"/tiles/0/0/0.pbf", "/tiles/elevations/0/0/0.png"} {
		r, err := http.Get(ts.URL + p)
		if err != nil || r.StatusCode != http.StatusOK {
			t.Fatalf("GET %s failed: status=%v err=%v", p, r.StatusCode, err)
		}
		r.Body.Close()
	}

	// /api/map centroids
	resp, err = http.Get(ts.URL + "/api/map?latitude=0&longitude=0&radius=1000&zoom=0")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/map failed: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(raw), "Null Island") {
		t.Fatalf("expected 'Null Island' in /api/map response, got %s", string(raw))
	}
}

func TestMCPEndpoint(t *testing.T) {
	ts := setupWebTestServer(t)

	callMCP := func(payload map[string]any) map[string]any {
		b, _ := json.Marshal(payload)
		resp, err := http.Post(ts.URL+"/mcp", "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatalf("POST /mcp failed: %v", err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode MCP response: %v", err)
		}
		return out
	}

	initResp := callMCP(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"})
	if initResp["error"] != nil {
		t.Fatalf("MCP initialize error: %v", initResp["error"])
	}

	listResp := callMCP(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	tools := listResp["result"].(map[string]any)["tools"].([]any)
	if len(tools) < 8 {
		t.Fatalf("expected >= 8 MCP tools, got %d", len(tools))
	}

	callResp := callMCP(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "get_article",
			"arguments": map[string]any{"entity_id": 1048},
		},
	})
	content := callResp["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(content, "Julius Caesar") || !strings.Contains(content, "Rubicon") {
		t.Fatalf("unexpected get_article MCP output: %s", content)
	}
}
