// Copyright (C) by Ubaldo Porcheddu <ubaldo@eja.it>

package corpus

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

func ImportWikilite(pool *sqlitex.Pool, srcDBPath string) error {
	conn := pool.Get(context.Background())
	if conn == nil {
		return fmt.Errorf("failed to get connection")
	}
	defer pool.Put(conn)

	if err := InitSchema(conn); err != nil {
		return err
	}

	slog.Info("Attaching Wikilite database", "path", srcDBPath)
	err := sqlitex.Execute(conn, "ATTACH DATABASE ? AS wikilite", &sqlitex.ExecOptions{
		Args: []any{srcDBPath},
	})
	if err != nil {
		return fmt.Errorf("failed to attach database: %w", err)
	}
	defer func() {
		_ = sqlitex.ExecuteTransient(conn, "DETACH DATABASE wikilite", nil)
	}()

	var ggufBlob []byte
	_ = sqlitex.Execute(conn, "SELECT value FROM wikilite.setup WHERE key = 'gguf' LIMIT 1", &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			ggufBlob = make([]byte, stmt.ColumnLen(0))
			stmt.ColumnBytes(0, ggufBlob)
			return nil
		},
	})

	endTx, err := sqlitex.ImmediateTransaction(conn)
	if err != nil {
		return err
	}
	defer func() {
		if endTx != nil {
			endTx(&err)
		}
	}()

	slog.Info("Wikilite importing configuration")
	configKeys := []string{"model", "annSize", "modelPrefixSearch", "modelPrefixSave"}
	for _, key := range configKeys {
		_ = sqlitex.Execute(conn, `
			INSERT OR REPLACE INTO main.settings (key, value)
			SELECT key, value FROM wikilite.setup WHERE key = ?
		`, &sqlitex.ExecOptions{Args: []any{key}})
	}

	slog.Info("Wikilite importing articles")
	err = sqlitex.Execute(conn, `
		INSERT INTO main.articles (id, entity_id, title)
		SELECT
			id,
			CAST(SUBSTR(entity, 2) AS INTEGER),
			title
		FROM wikilite.articles
		WHERE entity LIKE 'Q%'
		ON CONFLICT(id) DO UPDATE SET
			entity_id = excluded.entity_id,
			title = excluded.title
	`, nil)
	if err != nil {
		return fmt.Errorf("import articles error: %w", err)
	}

	slog.Info("Wikilite importing sections")
	var hasPow bool
	_ = sqlitex.Execute(conn, "PRAGMA wikilite.table_info(sections)", &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			if stmt.ColumnText(1) == "pow" {
				hasPow = true
			}
			return nil
		},
	})

	powCol := "s.pow"
	if !hasPow {
		powCol = "0"
	}

	sectionsSQL := fmt.Sprintf(`
		INSERT OR REPLACE INTO main.sections (id, article_id, title, content, pow)
		SELECT 
			s.id,
			s.article_id,
			COALESCE(NULLIF(s.title, ''), a.title, ''),
			s.content,
			%s
		FROM wikilite.sections s
		LEFT JOIN wikilite.articles a ON s.article_id = a.id
	`, powCol)

	err = sqlitex.Execute(conn, sectionsSQL, nil)
	if err != nil {
		return fmt.Errorf("import sections error: %w", err)
	}

	slog.Info("Wikilite importing vectors and ANN clusters")
	tables := []string{
		"vectors",
		"vectors_ann_chunks",
		"vectors_ann_centroids",
		"vectors_ann_centroid_chunks",
	}

	for _, tbl := range tables {
		var tableExists bool
		_ = sqlitex.Execute(conn, "SELECT 1 FROM wikilite.sqlite_master WHERE type='table' AND name = ?", &sqlitex.ExecOptions{
			Args: []any{tbl},
			ResultFunc: func(stmt *sqlite.Stmt) error {
				tableExists = true
				return nil
			},
		})

		if !tableExists {
			continue
		}
		q := fmt.Sprintf("INSERT OR REPLACE INTO main.%s SELECT * FROM wikilite.%s", tbl, tbl)
		if err := sqlitex.Execute(conn, q, nil); err != nil {
			return fmt.Errorf("import %s error: %w", tbl, err)
		}
	}

	var hasAnnIndex bool
	_ = sqlitex.Execute(conn, "SELECT 1 FROM wikilite.sqlite_master WHERE type='table' AND name = 'vectors_ann_index'", &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			hasAnnIndex = true
			return nil
		},
	})

	if hasAnnIndex {
		err = sqlitex.Execute(conn, `
			INSERT OR REPLACE INTO main.vectors_ann_index (chunk_id, chunk_position, vectors_id)
			SELECT chunk_id, chunk_position, vectors_id FROM wikilite.vectors_ann_index
		`, nil)
		if err != nil {
			return fmt.Errorf("import vectors_ann_index error: %w", err)
		}
	}

	slog.Info("Wikilite rebuilding full text search indexes (FTS5)")
	err = sqlitex.Execute(conn, "INSERT INTO main.section_search(section_search) VALUES('rebuild')", nil)
	if err != nil {
		return fmt.Errorf("FTS5 section_search rebuild error: %w", err)
	}

	endTx(&err)
	endTx = nil
	if err != nil {
		return err
	}

	if len(ggufBlob) > 0 {
		slog.Info("Wikilite importing embedded GGUF model", "size", len(ggufBlob))
		if err := ImportGGUFReader(conn, bytes.NewReader(ggufBlob)); err != nil {
			return fmt.Errorf("import embedded gguf error: %w", err)
		}
	}
	return nil
}
