package test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"cronotopia/acta"
	"cronotopia/corpus"

	"zombiezen.com/go/sqlite"
)

func TestSearchEventsOrderingAndRanges(t *testing.T) {
	pool, _ := openTestPool(t)
	withTestConn(t, pool, func(conn *sqlite.Conn) {
		seedFullDatabase(t, conn)

		// Distance ordering: Alexandria (0 km) must rank before Rome/Caesar (~1970 km)
		evDist, err := acta.SearchEvents(conn, acta.SearchParams{
			Lat: 31.2001, Lon: 29.9187, RadiusKm: 3000, HasSpace: true, Limit: 10,
		})
		if err != nil {
			t.Fatalf("SearchEvents(distance): %v", err)
		}
		if len(evDist) != 3 || evDist[0].ID != 801 || evDist[0].DistanceKm >= evDist[1].DistanceKm {
			t.Fatalf("expected Alexandria first ordered by distance, got %+v", evDist)
		}

		// Range: 1 (after -400) -> Alexandria (-331) then Julius Caesar (-100)
		evAfter, err := acta.SearchEvents(conn, acta.SearchParams{
			Year: -400, Range: 1, HasTime: true, Limit: 10,
		})
		if err != nil {
			t.Fatalf("SearchEvents(after): %v", err)
		}
		if len(evAfter) != 2 || evAfter[0].ID != 801 || evAfter[1].ID != 1048 {
			t.Fatalf("expected [801, 1048] ordered chronologically after -400, got %+v", evAfter)
		}

		// Month + Day only (Year == 0)
		evMonthDay, err := acta.SearchEvents(conn, acta.SearchParams{
			Month: 3, Day: 15, HasTime: true, Limit: 10,
		})
		if err != nil {
			t.Fatalf("SearchEvents(month+day): %v", err)
		}
		if len(evMonthDay) != 1 || evMonthDay[0].ID != 1048 {
			t.Fatalf("expected Julius Caesar on March 15, got %+v", evMonthDay)
		}

		// Month only (Year == 0, Day == 0)
		evMonth, err := acta.SearchEvents(conn, acta.SearchParams{
			Month: 4, HasTime: true, Limit: 10,
		})
		if err != nil {
			t.Fatalf("SearchEvents(month): %v", err)
		}
		if len(evMonth) != 1 || evMonth[0].ID != 8467 {
			t.Fatalf("expected Rome in April, got %+v", evMonth)
		}

		// Space + Time mismatch (near Rome, year of Alexandria) -> empty
		evMismatch, err := acta.SearchEvents(conn, acta.SearchParams{
			Lat: 41.8902, Lon: 12.4922, RadiusKm: 50, Year: -331, HasSpace: true, HasTime: true, Limit: 10,
		})
		if err != nil {
			t.Fatalf("SearchEvents(mismatch): %v", err)
		}
		if len(evMismatch) != 0 {
			t.Fatalf("expected 0 events for Rome in -331, got %+v", evMismatch)
		}
	})
}

func TestFilteredTextAndHybridSearch(t *testing.T) {
	mockAPI := startMockEmbeddingServer(t)
	pool, _ := openTestPool(t)

	withTestConn(t, pool, func(conn *sqlite.Conn) {
		seedFullDatabase(t, conn)

		// Add a semantic-only neighbor for "Rome" (shares "Italy" embedding, no "Rome" text/label)
		err := corpus.ImportCorpusReader(conn, strings.NewReader(
			`{"id":103,"entity_id":490,"title":"Milan","sections":[{"id":4,"title":"Geography","content":"City in northern Italy."}]}`,
		))
		if err != nil {
			t.Fatalf("ImportCorpusReader(Milan): %v", err)
		}

		// Entity label search with space filter
		inRome, err := acta.SearchEntityLabels(conn, "Rome", 10, acta.SearchParams{
			Lat: 41.8902, Lon: 12.4922, RadiusKm: 20, HasSpace: true,
		})
		if err != nil || len(inRome) != 1 || inRome[0].EntityID != 8467 {
			t.Fatalf("SearchEntityLabels(Rome in Rome) failed: %+v err=%v", inRome, err)
		}

		inAlexandria, err := acta.SearchEntityLabels(conn, "Rome", 10, acta.SearchParams{
			Lat: 31.2001, Lon: 29.9187, RadiusKm: 20, HasSpace: true,
		})
		if err != nil || len(inAlexandria) != 0 {
			t.Fatalf("SearchEntityLabels(Rome in Alexandria) should be empty: %+v err=%v", inAlexandria, err)
		}

		// Entity label search with time filter
		caesarTime, err := acta.SearchEntityLabels(conn, "Caesar", 10, acta.SearchParams{
			Year: -44, HasTime: true,
		})
		if err != nil || len(caesarTime) != 1 || caesarTime[0].EntityID != 1048 {
			t.Fatalf("SearchEntityLabels(Caesar -44) failed: %+v err=%v", caesarTime, err)
		}

		caesarWrongTime, err := acta.SearchEntityLabels(conn, "Caesar", 10, acta.SearchParams{
			Year: 1914, HasTime: true,
		})
		if err != nil || len(caesarWrongTime) != 0 {
			t.Fatalf("SearchEntityLabels(Caesar 1914) should be empty: %+v err=%v", caesarWrongTime, err)
		}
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

	withTestConn(t, pool, func(conn *sqlite.Conn) {
		// Hybrid with all 3 signals: Rome (entity+lexical+semantic="H") must outrank Milan (semantic-only="S")
		hyb, err := acta.SearchHybrid(conn, eng, "Rome", 10)
		if err != nil {
			t.Fatalf("SearchHybrid(all signals): %v", err)
		}
		if len(hyb) < 2 {
			t.Fatalf("expected at least 2 hybrid results (Rome + Milan), got %+v", hyb)
		}
		if hyb[0].EntityID != 8467 || hyb[0].Type != "H" {
			t.Fatalf("expected Rome (8467, H) first, got %+v", hyb[0])
		}
		if hyb[1].EntityID != 490 || hyb[1].Type != "S" || hyb[0].Power <= hyb[1].Power {
			t.Fatalf("expected Milan (490, S) second with lower power, got [0]=%+v [1]=%+v", hyb[0], hyb[1])
		}

		// Hybrid with space+time restriction matching Rome
		hybMatch, err := acta.SearchHybrid(conn, eng, "Rome", 10, acta.SearchParams{
			Lat: 41.8902, Lon: 12.4922, RadiusKm: 20, HasSpace: true,
			Year: -753, HasTime: true,
		})
		if err != nil || len(hybMatch) != 1 || hybMatch[0].EntityID != 8467 {
			t.Fatalf("SearchHybrid(space+time match) failed: %+v err=%v", hybMatch, err)
		}

		// Hybrid with space restriction where no entities exist -> empty
		hybEmpty, err := acta.SearchHybrid(conn, eng, "Rome", 10, acta.SearchParams{
			Lat: 51.5074, Lon: -0.1278, RadiusKm: 20, HasSpace: true,
		})
		if err != nil || len(hybEmpty) != 0 {
			t.Fatalf("SearchHybrid(space exclude) should be empty: %+v err=%v", hybEmpty, err)
		}
	})
}

func TestSearchVectorsLinearFallback(t *testing.T) {
	mockAPI := startMockEmbeddingServer(t)
	pool, _ := openTestPool(t)

	withTestConn(t, pool, func(conn *sqlite.Conn) {
		seedFullDatabase(t, conn)
	})

	// Ann: false -> populates only `vectors`, exercising SearchVectorsLinear
	eng := corpus.NewEngine(corpus.Config{
		Api:     true,
		ApiUrl:  mockAPI.URL,
		Model:   "mock",
		Ann:     false,
		AnnSize: 8,
	})
	if err := eng.ProcessEmbeddings(pool); err != nil {
		t.Fatalf("ProcessEmbeddings(no ANN): %v", err)
	}

	withTestConn(t, pool, func(conn *sqlite.Conn) {
		if eng.HasANN(conn) || !eng.HasVectors(conn) {
			t.Fatal("expected vectors without ANN index")
		}
		res, err := corpus.SearchVectors(conn, eng, "Rubicon", 5)
		if err != nil {
			t.Fatalf("SearchVectors(linear): %v", err)
		}
		if len(res) == 0 || res[0].ArticleID != 101 {
			t.Fatalf("expected Julius Caesar (101) from linear scan, got %+v", res)
		}
	})
}

func TestHTTPAllSearchModesAndFilters(t *testing.T) {
	ts := setupWebTestServer(t)

	getResults := func(path string) []acta.SearchResult {
		t.Helper()
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: expected 200, got %d", path, resp.StatusCode)
		}
		var out []acta.SearchResult
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		return out
	}

	if res := getResults("/api/search"); len(res) != 0 {
		t.Fatalf("expected empty slice for empty search, got %+v", res)
	}

	if res := getResults("/api/search?query=Caesar&mode=entity"); len(res) != 1 || res[0].EntityID != 1048 || res[0].Type != "T" {
		t.Fatalf("mode=entity failed: %+v", res)
	}

	if res := getResults("/api/search?query=Rubicon&mode=lexical"); len(res) != 1 || res[0].EntityID != 1048 || res[0].Type != "L" {
		t.Fatalf("mode=lexical failed: %+v", res)
	}

	if res := getResults("/api/search?query=Egypt&mode=semantic"); len(res) == 0 || res[0].EntityID != 801 || res[0].Type != "S" {
		t.Fatalf("mode=semantic failed: %+v", res)
	}

	if res := getResults("/api/search?query=Gallico&mode=media"); len(res) != 1 || res[0].Type != "M" || len(res[0].Media) != 1 {
		t.Fatalf("mode=media failed: %+v", res)
	}

	if res := getResults("/api/search?latitude=31.2001&longitude=29.9187&radius=20"); len(res) != 1 || res[0].EntityID != 801 || res[0].Type != "E" {
		t.Fatalf("space-only search failed: %+v", res)
	}

	if res := getResults("/api/search?year=-44&month=3&day=15"); len(res) != 1 || res[0].EntityID != 1048 || res[0].Type != "E" {
		t.Fatalf("time-only search failed: %+v", res)
	}

	if res := getResults("/api/search?query=Caesar&latitude=41.8902&longitude=12.4922&radius=20&year=-44"); len(res) != 1 || res[0].EntityID != 1048 {
		t.Fatalf("text+space+time match failed: %+v", res)
	}

	if res := getResults("/api/search?query=Caesar&mode=lexical&latitude=31.2001&longitude=29.9187&radius=20"); len(res) != 0 {
		t.Fatalf("lexical+space exclusion failed: %+v", res)
	}

	if res := getResults("/api/search?query=Caesar&latitude=51.5074&longitude=-0.1278&radius=20"); len(res) != 0 {
		t.Fatalf("hybrid+space exclusion failed: %+v", res)
	}
}

func TestMCPSearchTools(t *testing.T) {
	ts := setupWebTestServer(t)

	callTool := func(id int, name string, args map[string]any) string {
		t.Helper()
		b, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      name,
				"arguments": args,
			},
		})
		resp, err := http.Post(ts.URL+"/mcp", "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatalf("POST /mcp (%s): %v", name, err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode /mcp (%s): %v", name, err)
		}
		res := out["result"].(map[string]any)
		if isErr, _ := res["isError"].(bool); isErr {
			t.Fatalf("MCP tool %s returned error: %v", name, res)
		}
		return res["content"].([]any)[0].(map[string]any)["text"].(string)
	}

	evText := callTool(1, "search_events", map[string]any{
		"latitude": 41.8902, "longitude": 12.4922, "radius": 20, "year": -44,
	})
	if !strings.Contains(evText, "Julius Caesar") {
		t.Fatalf("MCP search_events unexpected output: %s", evText)
	}

	for _, tc := range []struct {
		mode, query, expect string
	}{
		{"hybrid", "Alexandria", "Alexandria"},
		{"entity", "Rome", "Rome"},
		{"lexical", "Rubicon", "Julius Caesar"},
		{"semantic", "Egypt", "Alexandria"},
	} {
		out := callTool(2, "search_knowledge", map[string]any{
			"query": tc.query, "mode": tc.mode, "limit": 5,
		})
		if !strings.Contains(out, tc.expect) {
			t.Fatalf("MCP search_knowledge(%s, %q) expected %q, got: %s", tc.mode, tc.query, tc.expect, out)
		}
	}

	medText := callTool(3, "search_media", map[string]any{"query": "Caesar"})
	if !strings.Contains(medText, "Commentarii de Bello Gallico") {
		t.Fatalf("MCP search_media unexpected output: %s", medText)
	}
}
