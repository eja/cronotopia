// Copyright (C) by Ubaldo Porcheddu <ubaldo@eja.it>

package vfs

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

type sqliteObject struct {
	objType string
	name    string
	tblName string
	sql     string
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func isVirtualTableSQL(sql string) bool {
	return strings.HasPrefix(strings.ToUpper(strings.TrimSpace(sql)), "CREATE VIRTUAL TABLE")
}

func isExternalContentFTS5(sql string) bool {
	upper := strings.ToUpper(sql)
	if !strings.Contains(upper, "USING FTS5") {
		return false
	}
	compact := strings.ReplaceAll(upper, " ", "")
	return strings.Contains(compact, "CONTENT=")
}

func isShadowTable(name string, vtabs map[string]bool) bool {
	suffixes := []string{
		"_data", "_idx", "_content", "_docsize", "_config",
		"_node", "_rowid", "_parent",
		"_segdir", "_segments", "_stat",
	}
	for vtab := range vtabs {
		if !strings.HasPrefix(name, vtab+"_") {
			continue
		}
		rest := strings.TrimPrefix(name, vtab)
		for _, sfx := range suffixes {
			if rest == sfx {
				return true
			}
		}
	}
	return false
}

func dropMainObject(conn *sqlite.Conn, name string) error {
	var objType string
	err := sqlitex.Execute(conn, "SELECT type FROM main.sqlite_master WHERE name = ? LIMIT 1", &sqlitex.ExecOptions{
		Args: []any{name},
		ResultFunc: func(stmt *sqlite.Stmt) error {
			objType = stmt.ColumnText(0)
			return nil
		},
	})
	if err != nil {
		return err
	}
	switch objType {
	case "view":
		return sqlitex.ExecuteTransient(conn, fmt.Sprintf("DROP VIEW IF EXISTS main.%s", quoteIdent(name)), nil)
	case "table":
		return sqlitex.ExecuteTransient(conn, fmt.Sprintf("DROP TABLE IF EXISTS main.%s", quoteIdent(name)), nil)
	case "index":
		return sqlitex.ExecuteTransient(conn, fmt.Sprintf("DROP INDEX IF EXISTS main.%s", quoteIdent(name)), nil)
	}
	return nil
}

func MergeDB(conn *sqlite.Conn, srcPath string) error {
	if srcPath == "" {
		return fmt.Errorf("source database path is required")
	}

	var mainPath string
	_ = sqlitex.Execute(conn, "PRAGMA database_list", &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			if stmt.ColumnText(1) == "main" {
				mainPath = stmt.ColumnText(2)
			}
			return nil
		},
	})
	if mainPath != "" {
		absSrc, srcErr := filepath.Abs(srcPath)
		absMain, mainErr := filepath.Abs(mainPath)
		if srcErr == nil && mainErr == nil && absSrc == absMain {
			return fmt.Errorf("source and destination databases must be different")
		}
	}

	target, err := PrepareTarget(9998, srcPath)
	if err != nil {
		return fmt.Errorf("failed to prepare merge source %s: %w", srcPath, err)
	}
	defer target.Close()

	const srcSchema = "merge_src"
	attachSQL := fmt.Sprintf("ATTACH DATABASE '%s' AS %s;", strings.ReplaceAll(target.URI, "'", "''"), srcSchema)
	if err := sqlitex.ExecuteTransient(conn, attachSQL, nil); err != nil {
		return fmt.Errorf("failed to attach source database: %w", err)
	}
	defer func() {
		_ = sqlitex.ExecuteTransient(conn, fmt.Sprintf("DETACH DATABASE %s;", srcSchema), nil)
	}()

	var allObjects []sqliteObject
	err = sqlitex.Execute(conn, fmt.Sprintf(`
		SELECT type, name, tbl_name, COALESCE(sql, '')
		FROM %s.sqlite_master
		WHERE name NOT LIKE 'sqlite_%%'
		ORDER BY rowid ASC
	`, srcSchema), &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			allObjects = append(allObjects, sqliteObject{
				objType: stmt.ColumnText(0),
				name:    stmt.ColumnText(1),
				tblName: stmt.ColumnText(2),
				sql:     stmt.ColumnText(3),
			})
			return nil
		},
	})
	if err != nil {
		return fmt.Errorf("failed to inspect source schema: %w", err)
	}

	vtabNames := make(map[string]bool)
	for _, obj := range allObjects {
		if obj.objType == "table" && isVirtualTableSQL(obj.sql) {
			vtabNames[obj.name] = true
		}
	}

	var (
		hasSettings   bool
		regularTables []sqliteObject
		virtualTables []sqliteObject
		indexes       []sqliteObject
		views         []sqliteObject
	)

	for _, obj := range allObjects {
		switch obj.objType {
		case "table":
			if obj.name == "settings" {
				hasSettings = true
				continue
			}
			if vtabNames[obj.name] {
				virtualTables = append(virtualTables, obj)
				continue
			}
			if isShadowTable(obj.name, vtabNames) || obj.sql == "" {
				continue
			}
			regularTables = append(regularTables, obj)
		case "index":
			if obj.sql == "" || obj.tblName == "settings" || isShadowTable(obj.tblName, vtabNames) {
				continue
			}
			indexes = append(indexes, obj)
		case "view":
			if obj.sql != "" {
				views = append(views, obj)
			}
		}
	}

	if !hasSettings && len(regularTables) == 0 && len(virtualTables) == 0 && len(views) == 0 {
		return fmt.Errorf("no mergeable tables found in %s", srcPath)
	}

	start := time.Now()
	slog.Info("DB merge started", "src", srcPath, "tables", len(regularTables), "virtualTables", len(virtualTables), "views", len(views))

	endTx, err := sqlitex.ImmediateTransaction(conn)
	if err != nil {
		return err
	}
	defer func() {
		if endTx != nil {
			rollbackErr := fmt.Errorf("merge aborted")
			endTx(&rollbackErr)
		}
	}()

	for _, v := range views {
		if err := dropMainObject(conn, v.name); err != nil {
			return fmt.Errorf("failed dropping view %s: %w", v.name, err)
		}
	}
	for _, vt := range virtualTables {
		if err := dropMainObject(conn, vt.name); err != nil {
			return fmt.Errorf("failed dropping virtual table %s: %w", vt.name, err)
		}
	}
	for _, tbl := range regularTables {
		if err := dropMainObject(conn, tbl.name); err != nil {
			return fmt.Errorf("failed dropping table %s: %w", tbl.name, err)
		}
	}
	for _, idx := range indexes {
		if err := dropMainObject(conn, idx.name); err != nil {
			return fmt.Errorf("failed dropping index %s: %w", idx.name, err)
		}
	}

	for _, tbl := range regularTables {
		if err := sqlitex.ExecuteTransient(conn, tbl.sql, nil); err != nil {
			return fmt.Errorf("failed creating table %s: %w", tbl.name, err)
		}
		copySQL := fmt.Sprintf("INSERT INTO main.%s SELECT * FROM %s.%s", quoteIdent(tbl.name), srcSchema, quoteIdent(tbl.name))
		if err := sqlitex.ExecuteTransient(conn, copySQL, nil); err != nil {
			return fmt.Errorf("failed copying table %s: %w", tbl.name, err)
		}
		slog.Info("Merged table", "table", tbl.name, "changes", conn.Changes())
	}

	for _, idx := range indexes {
		if err := sqlitex.ExecuteTransient(conn, idx.sql, nil); err != nil {
			return fmt.Errorf("failed creating index %s: %w", idx.name, err)
		}
	}

	for _, vt := range virtualTables {
		if err := sqlitex.ExecuteTransient(conn, vt.sql, nil); err != nil {
			return fmt.Errorf("failed creating virtual table %s: %w", vt.name, err)
		}
		if isExternalContentFTS5(vt.sql) {
			qName := quoteIdent(vt.name)
			rebuildSQL := fmt.Sprintf("INSERT INTO main.%s(%s) VALUES('rebuild')", qName, qName)
			if err := sqlitex.ExecuteTransient(conn, rebuildSQL, nil); err != nil {
				return fmt.Errorf("failed rebuilding virtual table %s: %w", vt.name, err)
			}
		} else {
			qName := quoteIdent(vt.name)
			copySQL := fmt.Sprintf("INSERT INTO main.%s SELECT * FROM %s.%s", qName, srcSchema, qName)
			if err := sqlitex.ExecuteTransient(conn, copySQL, nil); err != nil {
				return fmt.Errorf("failed copying virtual table %s: %w", vt.name, err)
			}
		}
		slog.Info("Merged virtual table", "table", vt.name)
	}

	for _, v := range views {
		if err := sqlitex.ExecuteTransient(conn, v.sql, nil); err != nil {
			return fmt.Errorf("failed creating view %s: %w", v.name, err)
		}
		slog.Info("Merged view", "view", v.name)
	}

	if hasSettings {
		if err := sqlitex.ExecuteTransient(conn, "CREATE TABLE IF NOT EXISTS main.settings (key TEXT PRIMARY KEY, value BLOB) WITHOUT ROWID;", nil); err != nil {
			return fmt.Errorf("failed ensuring settings table: %w", err)
		}
		settingsSQL := fmt.Sprintf("INSERT OR REPLACE INTO main.settings (key, value) SELECT key, value FROM %s.settings", srcSchema)
		if err := sqlitex.ExecuteTransient(conn, settingsSQL, nil); err != nil {
			return fmt.Errorf("failed merging settings: %w", err)
		}
		slog.Info("Merged settings", "changes", conn.Changes())
	}

	var commitErr error
	endTx(&commitErr)
	endTx = nil
	if commitErr != nil {
		return fmt.Errorf("failed committing merge: %w", commitErr)
	}

	InvalidateSchemaCache()
	slog.Info("DB merge completed", "src", srcPath, "duration", time.Since(start).Round(time.Millisecond).String())
	return nil
}
