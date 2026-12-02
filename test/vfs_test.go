package test

import (
	"context"
	"path/filepath"
	"testing"

	"cronotopia/atlas"
	"cronotopia/media"
	"cronotopia/vfs"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

func TestVFSCompressAndModularAttach(t *testing.T) {
	vfs.InvalidateSchemaCache()
	t.Cleanup(vfs.InvalidateSchemaCache)

	dir := t.TempDir()
	primaryPath := filepath.Join(dir, "primary.db")
	mapPath := filepath.Join(dir, "map.db")
	mapZstPath := mapPath + ".zst"
	mediaPath := filepath.Join(dir, "media.db")

	// Build primary DB
	hPrim, err := vfs.OpenDatabase([]string{primaryPath}, false)
	if err != nil {
		t.Fatalf("open primary: %v", err)
	}
	_ = hPrim.Close()

	// Build map DB and compress it to seekable .zst
	hMap, err := vfs.OpenDatabase([]string{mapPath}, false)
	if err != nil {
		t.Fatalf("open map: %v", err)
	}
	withTestConn(t, hMap.Pool, func(conn *sqlite.Conn) {
		if err := atlas.InitMapSchema(conn); err != nil {
			t.Fatal(err)
		}
		_ = sqlitex.Execute(conn, "INSERT INTO tiles_data (tile_data_id, tile_data) VALUES (1, ?)", &sqlitex.ExecOptions{
			Args: []any{buildSampleMVT(7, "water", "ocean", "Atlantic")},
		})
		_ = sqlitex.Execute(conn, "INSERT INTO tiles_shallow (zoom_level, tile_column, tile_row, tile_data_id) VALUES (0, 0, 0, 1)", nil)
	})
	_ = hMap.Close()

	if err := vfs.CompressDB(mapPath, mapZstPath, 2); err != nil {
		t.Fatalf("CompressDB: %v", err)
	}
	decompressedPath := filepath.Join(dir, "map_dec.db")
	if err := vfs.DecompressDB(mapZstPath, decompressedPath); err != nil {
		t.Fatalf("DecompressDB: %v", err)
	}

	// Build media DB
	hMed, err := vfs.OpenDatabase([]string{mediaPath}, false)
	if err != nil {
		t.Fatalf("open media: %v", err)
	}
	withTestConn(t, hMed.Pool, func(conn *sqlite.Conn) {
		if err := media.InitSchema(conn); err != nil {
			t.Fatal(err)
		}
		_ = sqlitex.Execute(conn, `INSERT INTO media (id, entity_id, language, mode, author, title, content) VALUES (1, 8467, 'en', 'book', 'Livy', 'Ab Urbe Condita', ?)`, &sqlitex.ExecOptions{
			Args: []any{[]byte("History of Rome")},
		})
	})
	_ = hMed.Close()

	// Open primary + compressed map.db.zst + media.db in read-only modular mode
	vfs.InvalidateSchemaCache()
	modular, err := vfs.OpenDatabase([]string{primaryPath, mapZstPath, mediaPath}, true)
	if err != nil {
		t.Fatalf("OpenDatabase modular: %v", err)
	}
	defer modular.Close()

	conn := modular.Pool.Get(context.Background())
	if conn == nil {
		t.Fatal("nil connection")
	}
	defer modular.Pool.Put(conn)

	if got := vfs.TableSchema(conn, "tiles"); got != "map" {
		t.Fatalf("expected tiles in 'map' schema, got %q", got)
	}
	if got := vfs.TableSchema(conn, "media"); got != "media" {
		t.Fatalf("expected media in 'media' schema, got %q", got)
	}

	tile, err := atlas.GetTileData(conn, "map", 0, 0, 0)
	if err != nil || len(tile) == 0 {
		t.Fatalf("failed reading tile from attached .db.zst: len=%d err=%v", len(tile), err)
	}

	items, err := media.Search(conn, "media", "Livy", 10)
	if err != nil || len(items) != 1 || items[0].Title != "Ab Urbe Condita" {
		t.Fatalf("media.Search failed: %+v err=%v", items, err)
	}

	chunk, total, mode, err := media.Get(conn, "media", 1, 11, 4)
	if err != nil || string(chunk) != "Rome" || total != 15 || mode != "book" {
		t.Fatalf("media.Get failed: chunk=%q total=%d mode=%q err=%v", chunk, total, mode, err)
	}
}
