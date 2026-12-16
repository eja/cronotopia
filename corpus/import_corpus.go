// Copyright (C) by Ubaldo Porcheddu <ubaldo@eja.it>

package corpus

import (
	"bufio"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

type corpusImportSection struct {
	ID      int64  `json:"id"`
	Title   string `json:"title"`
	Content string `json:"content"`
}

type corpusImportArticle struct {
	ID       int64                 `json:"id"`
	EntityID int                   `json:"entity_id"`
	Title    string                `json:"title"`
	Sections []corpusImportSection `json:"sections"`
}

func nextBatchBase(maxID int64) int64 {
	const step = int64(100_000_000)
	if maxID <= 0 {
		return 1
	}
	return ((maxID/step)+1)*step + 1
}

func getMaxTableID(conn *sqlite.Conn, table string) (int64, error) {
	var maxID int64
	query := fmt.Sprintf("SELECT COALESCE(MAX(id), 0) FROM %s", table)
	err := sqlitex.Execute(conn, query, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			maxID = stmt.ColumnInt64(0)
			return nil
		},
	})
	return maxID, err
}

func openDecompressed(r io.Reader) (io.Reader, io.Closer, error) {
	br := bufio.NewReader(r)
	magic, err := br.Peek(2)
	if err != nil && err != io.EOF {
		return nil, nil, err
	}

	if len(magic) >= 2 {
		if magic[0] == 0x1f && magic[1] == 0x8b {
			gz, err := gzip.NewReader(br)
			if err != nil {
				return nil, nil, err
			}
			return gz, gz, nil
		}
		if magic[0] == 'B' && magic[1] == 'Z' {
			return bzip2.NewReader(br), nil, nil
		}
	}

	return br, nil, nil
}

func ImportCorpus(pool *sqlitex.Pool, filePath string) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()

	reader, closer, err := openDecompressed(f)
	if err != nil {
		return fmt.Errorf("failed to initialize decompression: %w", err)
	}
	if closer != nil {
		defer closer.Close()
	}

	conn := pool.Get(context.Background())
	if conn == nil {
		return fmt.Errorf("database connection unavailable")
	}
	defer pool.Put(conn)

	return ImportCorpusReader(conn, reader)
}

func ImportCorpusReader(conn *sqlite.Conn, r io.Reader) error {
	if err := InitSchema(conn); err != nil {
		return err
	}

	maxArtID, err := getMaxTableID(conn, "articles")
	if err != nil {
		return fmt.Errorf("failed getting max article id: %w", err)
	}
	maxSecID, err := getMaxTableID(conn, "sections")
	if err != nil {
		return fmt.Errorf("failed getting max section id: %w", err)
	}

	curArtID := nextBatchBase(maxArtID)
	curSecID := nextBatchBase(maxSecID)

	slog.Info("Corpus import ID baselines", "articleId", curArtID, "sectionId", curSecID)

	scanner := bufio.NewScanner(r)
	buf := make([]byte, 1024*1024)
	scanner.Buffer(buf, 128*1024*1024)

	var txErr error
	endTx := sqlitex.Transaction(conn)
	count := 0

	for scanner.Scan() {
		line := scanner.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}

		var art corpusImportArticle
		if err := json.Unmarshal(line, &art); err != nil {
			slog.Warn("Corpus skipping invalid JSON line", "error", err)
			continue
		}

		if art.ID <= 0 {
			art.ID = curArtID
			curArtID++
		} else if art.ID >= curArtID {
			curArtID = art.ID + 1
		}

		err = sqlitex.Execute(conn, `
			INSERT INTO articles (id, entity_id, title)
			VALUES (?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				entity_id = excluded.entity_id,
				title = excluded.title
		`, &sqlitex.ExecOptions{
			Args: []any{art.ID, art.EntityID, art.Title},
		})
		if err != nil {
			endTx(&err)
			return fmt.Errorf("failed inserting article %d: %w", art.ID, err)
		}

		for _, sec := range art.Sections {
			if sec.ID <= 0 {
				sec.ID = curSecID
				curSecID++
			} else if sec.ID >= curSecID {
				curSecID = sec.ID + 1
			}

			secTitle := sec.Title
			if strings.TrimSpace(secTitle) == "" {
				secTitle = art.Title
			}

			err = sqlitex.Execute(conn, `
				INSERT INTO sections (id, article_id, title, content)
				VALUES (?, ?, ?, ?)
				ON CONFLICT(id) DO UPDATE SET
					article_id = excluded.article_id,
					title = excluded.title,
					content = excluded.content
			`, &sqlitex.ExecOptions{
				Args: []any{sec.ID, art.ID, secTitle, sec.Content},
			})
			if err != nil {
				endTx(&err)
				return fmt.Errorf("failed inserting section %d: %w", sec.ID, err)
			}

			err = sqlitex.Execute(conn, `
				INSERT INTO section_search (rowid, title, content)
				VALUES (?, ?, ?)
			`, &sqlitex.ExecOptions{
				Args: []any{sec.ID, secTitle, sec.Content},
			})
			if err != nil {
				endTx(&err)
				return fmt.Errorf("failed indexing section %d in FTS5: %w", sec.ID, err)
			}
		}

		count++
		if count%1000 == 0 {
			endTx(&txErr)
			if txErr != nil {
				return txErr
			}
			endTx = sqlitex.Transaction(conn)
			slog.Info("Corpus imported and indexed articles", "count", count)
		}
	}

	if err := scanner.Err(); err != nil {
		endTx(&err)
		return fmt.Errorf("scanner error: %w", err)
	}

	endTx(&txErr)
	if txErr != nil {
		return txErr
	}

	slog.Info("Corpus import complete", "total", count)
	return nil
}
