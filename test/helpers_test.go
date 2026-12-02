package test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"cronotopia/acta"
	"cronotopia/atlas"
	"cronotopia/corpus"
	"cronotopia/media"
	"cronotopia/vfs"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

func openTestPool(t *testing.T) (*sqlitex.Pool, string) {
	t.Helper()
	vfs.InvalidateSchemaCache()
	t.Cleanup(vfs.InvalidateSchemaCache)

	dbPath := filepath.Join(t.TempDir(), "test.db")
	handler, err := vfs.OpenDatabase([]string{dbPath}, false)
	if err != nil {
		t.Fatalf("OpenDatabase failed: %v", err)
	}
	t.Cleanup(func() {
		_ = handler.Close()
	})
	return handler.Pool, dbPath
}

func withTestConn(t *testing.T, pool *sqlitex.Pool, fn func(*sqlite.Conn)) {
	t.Helper()
	conn := pool.Get(context.Background())
	if conn == nil {
		t.Fatal("failed to get connection from pool")
	}
	defer pool.Put(conn)
	fn(conn)
}

func seedFullDatabase(t *testing.T, conn *sqlite.Conn) {
	t.Helper()

	if err := acta.InitSchema(conn); err != nil {
		t.Fatalf("acta.InitSchema: %v", err)
	}
	if err := corpus.InitSchema(conn); err != nil {
		t.Fatalf("corpus.InitSchema: %v", err)
	}
	if err := media.InitSchema(conn); err != nil {
		t.Fatalf("media.InitSchema: %v", err)
	}
	if err := atlas.InitMapSchema(conn); err != nil {
		t.Fatalf("atlas.InitMapSchema: %v", err)
	}
	if err := atlas.InitElevationSchema(conn); err != nil {
		t.Fatalf("atlas.InitElevationSchema: %v", err)
	}

	// Seed Wikidata entities
	entities := []struct {
		id    int
		title string
		desc  string
	}{
		{8467, "Rome", "Capital city of Italy"},
		{1048, "Julius Caesar", "Roman general and statesman"},
		{801, "Alexandria", "City in Egypt"},
	}
	for _, e := range entities {
		err := sqlitex.Execute(conn, "INSERT INTO entities (id, title, description) VALUES (?, ?, ?)", &sqlitex.ExecOptions{
			Args: []any{e.id, e.title, e.desc},
		})
		if err != nil {
			t.Fatalf("insert entity %d: %v", e.id, err)
		}
	}

	// Seed places: Rome (41.8902, 12.4922), Alexandria (31.2001, 29.9187)
	places := []struct {
		entID int
		code  int
		lat   float64
		lon   float64
	}{
		{8467, 625, 41.8902, 12.4922},
		{1048, 19, 41.8902, 12.4922},
		{801, 625, 31.2001, 29.9187},
	}
	for _, p := range places {
		err := sqlitex.Execute(conn, "INSERT INTO entity_places (entity_id, prop_code, latitude, longitude, precision) VALUES (?, ?, ?, ?, 0.001)", &sqlitex.ExecOptions{
			Args: []any{p.entID, p.code, p.lat, p.lon},
		})
		if err != nil {
			t.Fatalf("insert place: %v", err)
		}
	}

	// Seed times: Julius Caesar (-100-07-12, -44-03-15), Rome (-753-04-21), Alexandria (-331-01-01)
	times := []struct {
		entID   int
		code    int
		y, m, d int
	}{
		{1048, 569, -100, 7, 12},
		{1048, 570, -44, 3, 15},
		{8467, 571, -753, 4, 21},
		{801, 571, -331, 1, 1},
	}
	for _, tm := range times {
		jd := acta.DateToJulianDay(tm.y, tm.m, tm.d)
		err := sqlitex.Execute(conn, "INSERT INTO entity_times (entity_id, prop_code, year, month, day, julian_day) VALUES (?, ?, ?, ?, ?, ?)", &sqlitex.ExecOptions{
			Args: []any{tm.entID, tm.code, tm.y, tm.m, tm.d, jd},
		})
		if err != nil {
			t.Fatalf("insert time: %v", err)
		}
	}

	if err := acta.PostProcessWikidata(conn); err != nil {
		t.Fatalf("PostProcessWikidata: %v", err)
	}

	// Seed corpus via ImportCorpusReader
	jsonl := `{"id":100,"entity_id":8467,"title":"Rome","sections":[{"id":1,"title":"History","content":"Rome is the capital of Italy and center of the Roman Republic."}]}
{"id":101,"entity_id":1048,"title":"Julius Caesar","sections":[{"id":2,"title":"Life","content":"Julius Caesar crossed the Rubicon and reformed the Roman calendar."}]}
{"id":102,"entity_id":801,"title":"Alexandria","sections":[{"id":3,"title":"Library","content":"Alexandria housed the famous ancient library in Egypt."}]}
`
	if err := corpus.ImportCorpusReader(conn, strings.NewReader(jsonl)); err != nil {
		t.Fatalf("ImportCorpusReader: %v", err)
	}

	// Seed media
	err := sqlitex.Execute(conn, `
		INSERT INTO media (id, entity_id, entity_author_id, language, mode, author, title, content)
		VALUES (1, 1048, 1048, 'la', 'book', 'Julius Caesar', 'Commentarii de Bello Gallico', ?)
	`, &sqlitex.ExecOptions{
		Args: []any{[]byte("Gallia est omnis divisa in partes tres.")},
	})
	if err != nil {
		t.Fatalf("insert media: %v", err)
	}

	// Seed map settings & MVT tile at z=0, x=0, y=0
	_ = sqlitex.Execute(conn, "INSERT OR REPLACE INTO settings (key, value) VALUES ('map_minzoom', '0')", nil)
	_ = sqlitex.Execute(conn, "INSERT OR REPLACE INTO settings (key, value) VALUES ('map_maxzoom', '0')", nil)
	_ = sqlitex.Execute(conn, "INSERT OR REPLACE INTO settings (key, value) VALUES ('map_center', '0.0,0.0,0')", nil)

	mvt := buildSampleMVT(42, "places", "city", "Null Island")
	_ = sqlitex.Execute(conn, "INSERT INTO tiles_data (tile_data_id, tile_data) VALUES (1, ?)", &sqlitex.ExecOptions{
		Args: []any{mvt},
	})
	_ = sqlitex.Execute(conn, "INSERT INTO tiles_shallow (zoom_level, tile_column, tile_row, tile_data_id) VALUES (0, 0, 0, 1)", nil)

	// Seed elevation PNG tile at z=0, x=0, y=0
	elevPNG := buildSampleElevationPNG(t, 123)
	_ = sqlitex.Execute(conn, "INSERT INTO elevations (zoom_level, tile_column, tile_row, tile_data) VALUES (0, 0, 0, ?)", &sqlitex.ExecOptions{
		Args: []any{elevPNG},
	})
}

func buildSampleElevationPNG(t *testing.T, elevMeters int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	val := elevMeters + 32768
	c := color.RGBA{R: uint8(val >> 8), G: uint8(val & 0xFF), B: 0, A: 255}
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

// buildSampleMVT creates a minimal valid Mapbox Vector Tile containing one Point at tile center (2048, 2048).
func buildSampleMVT(featID uint64, layerName, kind, name string) []byte {
	appendVarint := func(b []byte, v uint64) []byte {
		var tmp [binary.MaxVarintLen64]byte
		n := binary.PutUvarint(tmp[:], v)
		return append(b, tmp[:n]...)
	}
	appendBytesField := func(b []byte, fieldNum uint64, data []byte) []byte {
		b = appendVarint(b, (fieldNum<<3)|2)
		b = appendVarint(b, uint64(len(data)))
		return append(b, data...)
	}
	encodeValueStr := func(s string) []byte {
		return appendBytesField(nil, 1, []byte(s))
	}

	// Geometry: MoveTo(count=1) = (1<<3)|1 = 9, dx=zigzag(2048)=4096, dy=zigzag(2048)=4096
	var geomPacked []byte
	for _, cmd := range []uint64{9, 4096, 4096} {
		geomPacked = appendVarint(geomPacked, cmd)
	}
	// Tags: key[0]=val[0], key[1]=val[1]
	var tagsPacked []byte
	for _, idx := range []uint64{0, 0, 1, 1} {
		tagsPacked = appendVarint(tagsPacked, idx)
	}

	// Feature
	var feat []byte
	feat = appendVarint(feat, (1<<3)|0)
	feat = appendVarint(feat, featID)
	feat = appendBytesField(feat, 2, tagsPacked)
	feat = appendVarint(feat, (3<<3)|0)
	feat = appendVarint(feat, 1) // Point
	feat = appendBytesField(feat, 4, geomPacked)

	// Layer
	var layer []byte
	layer = appendBytesField(layer, 1, []byte(layerName))
	layer = appendBytesField(layer, 2, feat)
	layer = appendBytesField(layer, 3, []byte("kind"))
	layer = appendBytesField(layer, 3, []byte("name"))
	layer = appendBytesField(layer, 4, encodeValueStr(kind))
	layer = appendBytesField(layer, 4, encodeValueStr(name))
	layer = appendVarint(layer, (5<<3)|0)
	layer = appendVarint(layer, 4096)

	// Tile
	return appendBytesField(nil, 3, layer)
}

func startMockEmbeddingServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		type item struct {
			Embedding []float32 `json:"embedding"`
			Index     int       `json:"index"`
		}
		var resp struct {
			Data []item `json:"data"`
		}
		for i, text := range req.Input {
			vec := deterministicEmbedding(text)
			resp.Data = append(resp.Data, item{Embedding: vec, Index: i})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func deterministicEmbedding(text string) []float32 {
	low := strings.ToLower(text)
	v := make([]float32, 8)
	switch {
	case strings.Contains(low, "rome") || strings.Contains(low, "italy") || strings.Contains(low, "republic"):
		v[0], v[1] = 0.9, 0.4
	case strings.Contains(low, "caesar") || strings.Contains(low, "rubicon") || strings.Contains(low, "calendar"):
		v[2], v[3] = 0.9, 0.4
	case strings.Contains(low, "alexandria") || strings.Contains(low, "egypt") || strings.Contains(low, "library"):
		v[4], v[5] = 0.9, 0.4
	default:
		v[6], v[7] = 0.8, 0.6
	}
	var ss float64
	for _, x := range v {
		ss += float64(x * x)
	}
	norm := float32(1.0 / math.Sqrt(ss))
	for i := range v {
		v[i] *= norm
	}
	return v
}
