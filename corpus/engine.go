// Copyright (C) by Ubaldo Porcheddu <ubaldo@eja.it>

package corpus

import (
	"bytes"
	"context"
	"cronotopia/vfs"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

type Config struct {
	Model             string
	ModelPrefixSave   string
	ModelPrefixSearch string
	Ann               bool
	AnnSize           int
	Api               bool
	ApiKey            string
	ApiUrl            string
	Cache             bool
	Threads           int
}

type Engine struct {
	mu         sync.RWMutex
	tok        *bpeTokenizer
	mdl        *qwen3Model
	config     Config
	httpClient *http.Client
}

type VectorDistance struct {
	ID            int64
	ChunkRowID    int64
	ChunkPosition int
	Distance      float32
}

type annItem struct {
	id  int
	emb []float32
}

type sectionItem struct {
	id   int
	text string
}

type apiStatusError struct {
	StatusCode int
	Body       string
}

func (e *apiStatusError) Error() string {
	return fmt.Sprintf("API HTTP %d: %s", e.StatusCode, e.Body)
}

func NewEngine(cfg Config) *Engine {
	return &Engine{
		config: cfg,
		httpClient: &http.Client{
			Timeout: 120 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        16,
				MaxIdleConnsPerHost: 16,
				IdleConnTimeout:     90 * time.Second,
			},
		},
	}
}

func (e *Engine) getHTTPClient() *http.Client {
	if e.httpClient != nil {
		return e.httpClient
	}
	return &http.Client{Timeout: 120 * time.Second}
}

func InitSchema(conn *sqlite.Conn) error {
	sqls := []string{
		`CREATE TABLE IF NOT EXISTS articles (
			id INTEGER PRIMARY KEY,
			entity_id INTEGER,
			title TEXT
		);`,
		`CREATE INDEX IF NOT EXISTS idx_articles_entity ON articles(entity_id);`,
		`CREATE TABLE IF NOT EXISTS sections (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			article_id INTEGER NOT NULL,
			title TEXT,
			content TEXT,
			pow INTEGER DEFAULT 0
		);`,
		`CREATE INDEX IF NOT EXISTS idx_sections_article ON sections(article_id);`,
		`CREATE VIRTUAL TABLE IF NOT EXISTS section_search USING fts5(
			title,
			content,
			content='sections',
			content_rowid='id'
		);`,
		`CREATE TABLE IF NOT EXISTS vectors (
			id INTEGER PRIMARY KEY,
			embedding BLOB
		);`,
		`CREATE TABLE IF NOT EXISTS vectors_ann_chunks (
			id INTEGER PRIMARY KEY,
			chunk BLOB
		);`,
		`CREATE TABLE IF NOT EXISTS vectors_ann_index (
			vectors_id INTEGER NOT NULL,
			chunk_id INTEGER NOT NULL,
			chunk_position INTEGER NOT NULL,
			PRIMARY KEY (chunk_id, chunk_position)
		) WITHOUT ROWID;`,
		`CREATE TABLE IF NOT EXISTS vectors_ann_centroids (
			id INTEGER PRIMARY KEY,
			centroid BLOB
		);`,
		`CREATE TABLE IF NOT EXISTS vectors_ann_centroid_chunks (
			centroid_id INTEGER NOT NULL,
			chunk_id INTEGER NOT NULL,
			PRIMARY KEY(centroid_id, chunk_id)
		) WITHOUT ROWID;`,
		`CREATE TABLE IF NOT EXISTS tensors (
			layer INTEGER NOT NULL,
			name TEXT NOT NULL,
			dtype INTEGER NOT NULL,
			dims TEXT NOT NULL,
			data BLOB NOT NULL
		);`,
	}
	for _, s := range sqls {
		if err := sqlitex.ExecuteTransient(conn, s, nil); err != nil {
			return fmt.Errorf("error creating corpus schema: %w", err)
		}
	}
	return nil
}

func (e *Engine) Init(conn *sqlite.Conn) error {
	if e.config.Api {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	schema := vfs.TableSchema(conn, "tensors")
	if !HasModel(conn, schema) {
		return fmt.Errorf("no AI model found in database")
	}
	metaJSON := vfs.GetSetting(conn, "ai_metadata")
	if metaJSON == "" {
		return fmt.Errorf("ai_metadata not found in database")
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(metaJSON), &meta); err != nil {
		return fmt.Errorf("failed to unmarshal metadata: %w", err)
	}
	tensors, err := LoadTensorInfos(conn, schema)
	if err != nil {
		return fmt.Errorf("failed to load tensor info: %w", err)
	}
	p := &GGUFParser{
		Metadata: meta,
		Tensors:  tensors,
		ReadBlob: func(rowID int64, offset int64, dest []byte) error {
			return GetTensorBlob(conn, schema, rowID, offset, dest)
		},
	}
	tok, err := loadTokenizer(p)
	if err != nil {
		return fmt.Errorf("failed to load tokenizer: %w", err)
	}
	mdl, err := loadModel(p, e.config.Cache)
	if err != nil {
		return fmt.Errorf("failed to load model: %w", err)
	}
	slog.Debug("AI model", "cache", e.config.Cache)
	e.tok = tok
	e.mdl = mdl
	return nil
}

func (e *Engine) Embeddings(input string) ([]float32, error) {
	if e.config.Api {
		return e.apiEmbeddings(input)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.tok == nil || e.mdl == nil {
		return nil, fmt.Errorf("local AI model not loaded")
	}
	ids := e.tok.encode(input)
	if len(ids) == 0 {
		return nil, fmt.Errorf("empty input tokens")
	}
	return e.mdl.embed(ids)
}

func (e *Engine) apiEmbeddings(input string) ([]float32, error) {
	res, err := e.apiEmbeddingsBatch([]string{input})
	if err != nil {
		return nil, err
	}
	if len(res) == 0 || len(res[0]) == 0 {
		return nil, fmt.Errorf("empty embedding returned")
	}
	return res[0], nil
}

func (e *Engine) apiEmbeddingsBatch(inputs []string) ([][]float32, error) {
	if len(inputs) == 0 {
		return nil, nil
	}
	type reqPayload struct {
		Model string   `json:"model"`
		Input []string `json:"input"`
	}
	type respPayload struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
			Index     int       `json:"index"`
		} `json:"data"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	payload := reqPayload{Model: e.config.Model, Input: inputs}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(context.Background(), "POST", e.config.ApiUrl, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if e.config.ApiKey != "" {
		req.Header.Set("Authorization", "Bearer "+e.config.ApiKey)
	}
	resp, err := e.getHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, &apiStatusError{
			StatusCode: resp.StatusCode,
			Body:       strings.TrimSpace(string(raw)),
		}
	}

	var res respPayload
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, err
	}
	if len(res.Data) == 0 {
		return nil, fmt.Errorf("no embedding returned: %s", res.Error.Message)
	}

	out := make([][]float32, len(inputs))
	for _, d := range res.Data {
		if d.Index >= 0 && d.Index < len(out) {
			out[d.Index] = d.Embedding
		}
	}
	return out, nil
}

func truncateRunes(s string, maxRunes int) string {
	n := 0
	for i := range s {
		if n == maxRunes {
			return s[:i]
		}
		n++
	}
	return s
}

func (e *Engine) embedBatchSafe(inputs []string) ([][]float32, error) {
	embs, err := e.apiEmbeddingsBatch(inputs)
	if err == nil {
		return embs, nil
	}

	var statusErr *apiStatusError
	if !errors.As(err, &statusErr) || (statusErr.StatusCode != 400 && statusErr.StatusCode != 413 && statusErr.StatusCode != 500) {
		return nil, err
	}

	if len(inputs) == 1 {
		n := utf8.RuneCountInString(inputs[0])
		for attempt := 0; attempt < 4 && n > 256; attempt++ {
			n /= 2
			short := truncateRunes(inputs[0], n)
			if retry, retryErr := e.apiEmbeddingsBatch([]string{short}); retryErr == nil {
				return retry, nil
			}
		}
		return nil, err
	}

	mid := len(inputs) / 2
	left, errL := e.embedBatchSafe(inputs[:mid])
	right, errR := e.embedBatchSafe(inputs[mid:])
	if errL != nil && errR != nil {
		return nil, errL
	}

	out := make([][]float32, len(inputs))
	if errL == nil {
		copy(out[:mid], left)
	}
	if errR == nil {
		copy(out[mid:], right)
	}
	return out, nil
}

func (e *Engine) embedSections(items []sectionItem) ([][]float32, error) {
	if len(items) == 0 {
		return nil, nil
	}
	if e.config.Api {
		inputs := make([]string, len(items))
		for i, item := range items {
			inputs[i] = e.config.ModelPrefixSave + item.text
		}
		return e.embedBatchSafe(inputs)
	}

	out := make([][]float32, len(items))
	for i, item := range items {
		emb, err := e.Embeddings(e.config.ModelPrefixSave + item.text)
		if err != nil {
			slog.Error("Embedding error", "section", item.id, "error", err)
			continue
		}
		out[i] = emb
	}
	return out, nil
}

func (e *Engine) ProcessEmbeddings(pool *sqlitex.Pool) error {
	const batchSize = 250
	conn := pool.Get(context.Background())
	if conn == nil {
		return fmt.Errorf("failed to get connection")
	}
	defer pool.Put(conn)
	if err := InitSchema(conn); err != nil {
		return err
	}
	var pendingSectionIDs []int
	err := sqlitex.Execute(conn, `
		SELECT s.id FROM sections s
		WHERE s.id NOT IN (SELECT id FROM vectors)
		ORDER BY s.id
	`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			pendingSectionIDs = append(pendingSectionIDs, int(stmt.ColumnInt64(0)))
			return nil
		},
	})
	if err != nil {
		return err
	}
	total := len(pendingSectionIDs)
	slog.Debug("Processing embeddings", "sections", total)
	if total == 0 {
		return nil
	}
	artSchema := vfs.TableSchema(conn, "articles")
	secSchema := vfs.TableSchema(conn, "sections")
	for i := 0; i < total; i += batchSize {
		end := min(i+batchSize, total)
		chunkIDs := pendingSectionIDs[i:end]
		placeholders := make([]string, len(chunkIDs))
		args := make([]any, len(chunkIDs))
		for idx, id := range chunkIDs {
			placeholders[idx] = "?"
			args[idx] = id
		}
		var items []sectionItem
		query := fmt.Sprintf(`
			SELECT s.id, COALESCE(a.title, s.title), s.content
			FROM %s.sections s
			LEFT JOIN %s.articles a ON s.article_id = a.id
			WHERE s.id IN (%s)
		`, secSchema, artSchema, strings.Join(placeholders, ","))
		_ = sqlitex.Execute(conn, query, &sqlitex.ExecOptions{
			Args: args,
			ResultFunc: func(stmt *sqlite.Stmt) error {
				items = append(items, sectionItem{
					id:   int(stmt.ColumnInt64(0)),
					text: stmt.ColumnText(1) + "\n\n" + stmt.ColumnText(2),
				})
				return nil
			},
		})
		embs, embErr := e.embedSections(items)
		if embErr != nil {
			slog.Error("Batch embedding error", "error", embErr)
			continue
		}
		endTx, txErr := sqlitex.ImmediateTransaction(conn)
		if txErr != nil {
			slog.Error("Transaction start error", "error", txErr)
			continue
		}
		inserted := 0
		for idx, item := range items {
			emb := embs[idx]
			if len(emb) == 0 {
				continue
			}
			insertErr := sqlitex.Execute(conn, "INSERT OR REPLACE INTO vectors (id, embedding) VALUES (?, ?)", &sqlitex.ExecOptions{
				Args: []any{item.id, Float32ToBytes(emb)},
			})
			if insertErr != nil {
				slog.Error("Vector insert error", "section", item.id, "error", insertErr)
			} else {
				inserted++
			}
		}
		var commitErr error
		endTx(&commitErr)
		if commitErr != nil {
			slog.Error("Transaction commit error", "error", commitErr)
		}
		slog.Debug("Embedding progress", "step", end, "total", total, "pct", int(float64(end)/float64(total)*100.0), "done", inserted)
	}
	if e.config.Ann {
		return e.ProcessANN(conn)
	}
	return nil
}

func (e *Engine) ProcessANN(conn *sqlite.Conn) error {
	size := e.config.AnnSize
	if size <= 0 {
		size = 64
	}
	_ = sqlitex.Execute(conn, "DELETE FROM vectors_ann_index", nil)
	_ = sqlitex.Execute(conn, "DELETE FROM vectors_ann_chunks", nil)
	_ = sqlitex.Execute(conn, "DELETE FROM vectors_ann_centroids", nil)
	_ = sqlitex.Execute(conn, "DELETE FROM vectors_ann_centroid_chunks", nil)
	var items []annItem
	_ = sqlitex.Execute(conn, "SELECT id, embedding FROM vectors ORDER BY id", &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			b := make([]byte, stmt.ColumnLen(1))
			stmt.ColumnBytes(1, b)
			full := BytesToFloat32(b)
			if len(full) < size {
				return nil
			}
			cut := make([]float32, size)
			copy(cut, full[:size])
			l2Norm(cut)
			items = append(items, annItem{id: int(stmt.ColumnInt64(0)), emb: cut})
			return nil
		},
	})
	return e.buildANNIndex(conn, items, size)
}

func (e *Engine) buildANNIndex(conn *sqlite.Conn, items []annItem, size int) error {
	total := len(items)
	if total == 0 {
		return nil
	}
	const vectorsPerCentroid = 2500
	k := total / vectorsPerCentroid
	if k < 1 {
		k = 1
	}
	centroids := make([][]float32, k)
	for i := range k {
		centroids[i] = make([]float32, size)
		copy(centroids[i], items[(i*total)/k].emb)
	}
	assignments := make([]int, total)
	workers := e.config.Threads
	if workers <= 0 {
		workers = 4
	}
	for iter := 0; iter < 10; iter++ {
		var wg sync.WaitGroup
		chunk := (total + workers - 1) / workers
		for w := 0; w < workers; w++ {
			s := w * chunk
			endIdx := min(s+chunk, total)
			if s >= total {
				break
			}
			wg.Add(1)
			go func(start, end int) {
				defer wg.Done()
				for i := start; i < end; i++ {
					best := 0
					var bestSim float32 = -1.0
					for cIdx, c := range centroids {
						sim := dot(items[i].emb, c)
						if sim > bestSim {
							bestSim = sim
							best = cIdx
						}
					}
					assignments[i] = best
				}
			}(s, endIdx)
		}
		wg.Wait()
		next := make([][]float32, k)
		counts := make([]int, k)
		for i := range k {
			next[i] = make([]float32, size)
		}
		for i, it := range items {
			c := assignments[i]
			for d := range size {
				next[c][d] += it.emb[d]
			}
			counts[c]++
		}
		for i := range k {
			if counts[i] > 0 {
				l2Norm(next[i])
				centroids[i] = next[i]
			}
		}
	}
	endTx, err := sqlitex.ImmediateTransaction(conn)
	if err != nil {
		return err
	}
	defer endTx(&err)
	for cIdx, c := range centroids {
		_ = sqlitex.Execute(conn, "INSERT INTO vectors_ann_centroids (id, centroid) VALUES (?, ?)", &sqlitex.ExecOptions{
			Args: []any{cIdx + 1, Float32ToBytes(c)},
		})
	}
	groups := make([][]annItem, k)
	for i, it := range items {
		groups[assignments[i]] = append(groups[assignments[i]], it)
	}
	var chunkID int
	for cIdx, group := range groups {
		for start := 0; start < len(group); start += vectorsPerCentroid {
			end := min(start+vectorsPerCentroid, len(group))
			sub := group[start:end]
			chunkID++
			var chunkBlob []byte
			for pos, it := range sub {
				chunkBlob = append(chunkBlob, Float32ToBytes(it.emb)...)
				_ = sqlitex.Execute(conn, "INSERT INTO vectors_ann_index (chunk_id, chunk_position, vectors_id) VALUES (?, ?, ?)", &sqlitex.ExecOptions{
					Args: []any{chunkID, pos, it.id},
				})
			}
			_ = sqlitex.Execute(conn, "INSERT INTO vectors_ann_chunks (id, chunk) VALUES (?, ?)", &sqlitex.ExecOptions{
				Args: []any{chunkID, chunkBlob},
			})
			_ = sqlitex.Execute(conn, "INSERT INTO vectors_ann_centroid_chunks (centroid_id, chunk_id) VALUES (?, ?)", &sqlitex.ExecOptions{
				Args: []any{cIdx + 1, chunkID},
			})
		}
	}
	slog.Debug("ANN indexing complete", "centroids", k, "chunks", chunkID)
	return nil
}

func hasTableRows(conn *sqlite.Conn, table string) bool {
	schema := vfs.TableSchema(conn, table)
	if !vfs.HasSchemaTable(conn, schema, table) {
		return false
	}
	var exists bool
	_ = sqlitex.Execute(conn, fmt.Sprintf("SELECT 1 FROM %s.%s LIMIT 1", schema, table), &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			exists = true
			return nil
		},
	})
	return exists
}

func (e *Engine) HasANN(conn *sqlite.Conn) bool {
	return hasTableRows(conn, "vectors_ann_index")
}

func (e *Engine) HasANNCentroids(conn *sqlite.Conn) bool {
	return hasTableRows(conn, "vectors_ann_centroids")
}

func (e *Engine) HasVectors(conn *sqlite.Conn) bool {
	return hasTableRows(conn, "vectors")
}

func (e *Engine) SearchAnn(conn *sqlite.Conn, vectors []float32, size int, limit int) ([]VectorDistance, error) {
	if size <= 0 || size > len(vectors) {
		size = len(vectors)
	}
	mrlQuery := make([]float32, size)
	copy(mrlQuery, vectors[:size])
	l2Norm(mrlQuery)
	centSchema := vfs.TableSchema(conn, "vectors_ann_centroids")
	chunkSchema := vfs.TableSchema(conn, "vectors_ann_chunks")
	linkSchema := vfs.TableSchema(conn, "vectors_ann_centroid_chunks")
	type centroidDist struct {
		id   int
		dist float32
	}
	var cDists []centroidDist
	_ = sqlitex.Execute(conn, fmt.Sprintf("SELECT id, centroid FROM %s.vectors_ann_centroids", centSchema), &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			cLen := stmt.ColumnLen(1)
			cBytes := make([]byte, cLen)
			stmt.ColumnBytes(1, cBytes)
			cFloats := BytesToFloat32(cBytes)
			if len(cFloats) < size {
				return nil
			}
			cDists = append(cDists, centroidDist{
				id:   int(stmt.ColumnInt64(0)),
				dist: dot(mrlQuery, cFloats[:size]),
			})
			return nil
		},
	})
	if len(cDists) == 0 {
		return nil, nil
	}
	sort.Slice(cDists, func(i, j int) bool {
		return cDists[i].dist > cDists[j].dist
	})
	totalCentroids := len(cDists)
	nprobe := totalCentroids / 10
	if nprobe < 16 {
		nprobe = 16
	}
	if nprobe > 64 {
		nprobe = 64
	}
	if nprobe > totalCentroids {
		nprobe = totalCentroids
	}
	var selectedChunks []string
	for i := 0; i < len(cDists) && i < nprobe; i++ {
		_ = sqlitex.Execute(conn, fmt.Sprintf("SELECT chunk_id FROM %s.vectors_ann_centroid_chunks WHERE centroid_id = ?", linkSchema), &sqlitex.ExecOptions{
			Args: []any{cDists[i].id},
			ResultFunc: func(stmt *sqlite.Stmt) error {
				selectedChunks = append(selectedChunks, strconv.FormatInt(stmt.ColumnInt64(0), 10))
				return nil
			},
		})
	}
	if len(selectedChunks) == 0 {
		return nil, nil
	}
	chunkSize := size * 4
	queryStr := fmt.Sprintf("SELECT id, chunk FROM %s.vectors_ann_chunks WHERE id IN ("+strings.Join(selectedChunks, ",")+")", chunkSchema)
	var annResults []VectorDistance
	_ = sqlitex.Execute(conn, queryStr, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			chunkID := stmt.ColumnInt64(0)
			bLen := stmt.ColumnLen(1)
			chunkBlob := make([]byte, bLen)
			stmt.ColumnBytes(1, chunkBlob)
			for pos := 0; pos+chunkSize <= len(chunkBlob); pos += chunkSize {
				storedFloats := BytesToFloat32(chunkBlob[pos : pos+chunkSize])
				annResults = append(annResults, VectorDistance{
					ChunkRowID:    chunkID,
					ChunkPosition: pos / chunkSize,
					Distance:      dot(mrlQuery, storedFloats),
				})
			}
			return nil
		},
	})
	sort.Slice(annResults, func(i, j int) bool {
		return annResults[i].Distance > annResults[j].Distance
	})
	if limit > 0 && len(annResults) > limit {
		annResults = annResults[:limit]
	}
	return annResults, nil
}

func (e *Engine) SearchVectorsLinear(conn *sqlite.Conn, vectors []float32, size int, limit int) ([]VectorDistance, error) {
	if size <= 0 || size > len(vectors) {
		size = len(vectors)
	}
	mrlQuery := make([]float32, size)
	copy(mrlQuery, vectors[:size])
	l2Norm(mrlQuery)
	vecSchema := vfs.TableSchema(conn, "vectors")
	var results []VectorDistance
	_ = sqlitex.Execute(conn, fmt.Sprintf("SELECT id, embedding FROM %s.vectors", vecSchema), &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			b := make([]byte, stmt.ColumnLen(1))
			stmt.ColumnBytes(1, b)
			full := BytesToFloat32(b)
			if len(full) < size {
				return nil
			}
			cut := make([]float32, size)
			copy(cut, full[:size])
			l2Norm(cut)
			results = append(results, VectorDistance{
				ID:       stmt.ColumnInt64(0),
				Distance: dot(mrlQuery, cut),
			})
			return nil
		},
	})
	sort.Slice(results, func(i, j int) bool {
		return results[i].Distance > results[j].Distance
	})
	if limit > 0 && len(results) > limit {
		results = results[:limit]
	}
	return results, nil
}

func (e *Engine) bootstrapANN(conn *sqlite.Conn, size int, secSchema, artSchema string) error {
	const batchSize = 250
	_ = sqlitex.Execute(conn, "DELETE FROM vectors_ann_index", nil)
	_ = sqlitex.Execute(conn, "DELETE FROM vectors_ann_chunks", nil)
	_ = sqlitex.Execute(conn, "DELETE FROM vectors_ann_centroids", nil)
	_ = sqlitex.Execute(conn, "DELETE FROM vectors_ann_centroid_chunks", nil)
	var sectionIDs []int
	_ = sqlitex.Execute(conn, fmt.Sprintf("SELECT id FROM %s.sections ORDER BY id", secSchema), &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			sectionIDs = append(sectionIDs, int(stmt.ColumnInt64(0)))
			return nil
		},
	})
	total := len(sectionIDs)
	slog.Debug("Bootstrapping ANN (no centroids found)", "total", total)
	if total == 0 {
		return nil
	}
	var items []annItem
	for i := 0; i < total; i += batchSize {
		end := min(i+batchSize, total)
		chunkIDs := sectionIDs[i:end]
		placeholders := make([]string, len(chunkIDs))
		args := make([]any, len(chunkIDs))
		for idx, id := range chunkIDs {
			placeholders[idx] = "?"
			args[idx] = id
		}
		var batch []sectionItem
		query := fmt.Sprintf(`
			SELECT s.id, COALESCE(a.title, s.title), s.content
			FROM %s.sections s
			LEFT JOIN %s.articles a ON s.article_id = a.id
			WHERE s.id IN (%s)
		`, secSchema, artSchema, strings.Join(placeholders, ","))
		_ = sqlitex.Execute(conn, query, &sqlitex.ExecOptions{
			Args: args,
			ResultFunc: func(stmt *sqlite.Stmt) error {
				batch = append(batch, sectionItem{
					id:   int(stmt.ColumnInt64(0)),
					text: stmt.ColumnText(1) + "\n\n" + stmt.ColumnText(2),
				})
				return nil
			},
		})
		embs, embErr := e.embedSections(batch)
		if embErr != nil {
			slog.Error("ANN bootstrap batch embedding error", "error", embErr)
			continue
		}
		for idx, item := range batch {
			emb := embs[idx]
			if len(emb) < size {
				continue
			}
			cut := make([]float32, size)
			copy(cut, emb[:size])
			l2Norm(cut)
			items = append(items, annItem{id: item.id, emb: cut})
		}
		slog.Debug("ANN bootstrap embedding progress", "step", end, "total", total, "pct", int(float64(end)/float64(total)*100.0))
	}
	return e.buildANNIndex(conn, items, size)
}

func (e *Engine) SyncANN(pool *sqlitex.Pool) error {
	const batchSize = 250
	const vectorsPerCentroid = 2500
	conn := pool.Get(context.Background())
	if conn == nil {
		return fmt.Errorf("failed to get connection")
	}
	defer pool.Put(conn)
	if err := InitSchema(conn); err != nil {
		return err
	}
	if e.HasVectors(conn) {
		return fmt.Errorf("vectors table is not empty; cannot proceed when full vectors already exist")
	}
	size := e.config.AnnSize
	if size <= 0 {
		size = 64
	}
	centSchema := vfs.TableSchema(conn, "vectors_ann_centroids")
	annIndexSchema := vfs.TableSchema(conn, "vectors_ann_index")
	chunkSchema := vfs.TableSchema(conn, "vectors_ann_chunks")
	linkSchema := vfs.TableSchema(conn, "vectors_ann_centroid_chunks")
	secSchema := vfs.TableSchema(conn, "sections")
	artSchema := vfs.TableSchema(conn, "articles")
	type centroidInfo struct {
		id  int
		emb []float32
	}
	var centroids []centroidInfo
	err := sqlitex.Execute(conn, fmt.Sprintf("SELECT id, centroid FROM %s.vectors_ann_centroids ORDER BY id", centSchema), &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			b := make([]byte, stmt.ColumnLen(1))
			stmt.ColumnBytes(1, b)
			centroids = append(centroids, centroidInfo{
				id:  int(stmt.ColumnInt64(0)),
				emb: BytesToFloat32(b),
			})
			return nil
		},
	})
	if err != nil {
		return fmt.Errorf("failed to load centroids: %w", err)
	}
	if len(centroids) == 0 {
		return e.bootstrapANN(conn, size, secSchema, artSchema)
	}
	var pendingSectionIDs []int
	queryPending := fmt.Sprintf(`
		SELECT s.id FROM %s.sections s
		WHERE s.id NOT IN (SELECT vectors_id FROM %s.vectors_ann_index)
		ORDER BY s.id
	`, secSchema, annIndexSchema)
	err = sqlitex.Execute(conn, queryPending, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			pendingSectionIDs = append(pendingSectionIDs, int(stmt.ColumnInt64(0)))
			return nil
		},
	})
	if err != nil {
		return fmt.Errorf("failed to find pending sections: %w", err)
	}
	total := len(pendingSectionIDs)
	slog.Debug("Syncing ANN (skipping full vectors)...", "total", total)
	if total == 0 {
		return nil
	}
	var maxChunkID int64
	_ = sqlitex.Execute(conn, fmt.Sprintf("SELECT COALESCE(MAX(id), 0) FROM %s.vectors_ann_chunks", chunkSchema), &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			maxChunkID = stmt.ColumnInt64(0)
			return nil
		},
	})
	type activeChunk struct {
		chunkID int64
		count   int
	}
	centroidActiveChunks := make(map[int]*activeChunk)
	for _, c := range centroids {
		var lastChunkID int64
		_ = sqlitex.Execute(conn, fmt.Sprintf(`
			SELECT chunk_id FROM %s.vectors_ann_centroid_chunks
			WHERE centroid_id = ?
			ORDER BY chunk_id DESC LIMIT 1
		`, linkSchema), &sqlitex.ExecOptions{
			Args: []any{c.id},
			ResultFunc: func(stmt *sqlite.Stmt) error {
				lastChunkID = stmt.ColumnInt64(0)
				return nil
			},
		})
		if lastChunkID > 0 {
			var vectorCount int
			_ = sqlitex.Execute(conn, fmt.Sprintf(`
				SELECT COUNT(*) FROM %s.vectors_ann_index WHERE chunk_id = ?
			`, annIndexSchema), &sqlitex.ExecOptions{
				Args: []any{lastChunkID},
				ResultFunc: func(stmt *sqlite.Stmt) error {
					vectorCount = int(stmt.ColumnInt64(0))
					return nil
				},
			})
			centroidActiveChunks[c.id] = &activeChunk{chunkID: lastChunkID, count: vectorCount}
		}
	}
	for i := 0; i < total; i += batchSize {
		end := min(i+batchSize, total)
		chunkIDs := pendingSectionIDs[i:end]
		placeholders := make([]string, len(chunkIDs))
		args := make([]any, len(chunkIDs))
		for idx, id := range chunkIDs {
			placeholders[idx] = "?"
			args[idx] = id
		}
		var items []sectionItem
		query := fmt.Sprintf(`
			SELECT s.id, COALESCE(a.title, s.title), s.content
			FROM %s.sections s
			LEFT JOIN %s.articles a ON s.article_id = a.id
			WHERE s.id IN (%s)
		`, secSchema, artSchema, strings.Join(placeholders, ","))
		_ = sqlitex.Execute(conn, query, &sqlitex.ExecOptions{
			Args: args,
			ResultFunc: func(stmt *sqlite.Stmt) error {
				items = append(items, sectionItem{
					id:   int(stmt.ColumnInt64(0)),
					text: stmt.ColumnText(1) + "\n\n" + stmt.ColumnText(2),
				})
				return nil
			},
		})
		embs, embErr := e.embedSections(items)
		if embErr != nil {
			slog.Error("ANN sync batch embedding error", "error", embErr)
			continue
		}
		endTx, txErr := sqlitex.ImmediateTransaction(conn)
		if txErr != nil {
			slog.Error("Transaction start error", "error", txErr)
			continue
		}
		pendingChunks := make(map[int64][]byte)
		inserted := 0
		for idx, item := range items {
			emb := embs[idx]
			if len(emb) < size {
				continue
			}
			cut := make([]float32, size)
			copy(cut, emb[:size])
			l2Norm(cut)
			bestCentroid := centroids[0].id
			var bestSim float32 = -2.0
			for _, c := range centroids {
				sim := dot(cut, c.emb)
				if sim > bestSim {
					bestSim = sim
					bestCentroid = c.id
				}
			}
			ac := centroidActiveChunks[bestCentroid]
			if ac == nil || ac.count >= vectorsPerCentroid {
				maxChunkID++
				ac = &activeChunk{chunkID: maxChunkID, count: 0}
				centroidActiveChunks[bestCentroid] = ac
				_ = sqlitex.Execute(conn, "INSERT INTO vectors_ann_chunks (id, chunk) VALUES (?, ?)", &sqlitex.ExecOptions{
					Args: []any{ac.chunkID, []byte{}},
				})
				_ = sqlitex.Execute(conn, "INSERT INTO vectors_ann_centroid_chunks (centroid_id, chunk_id) VALUES (?, ?)", &sqlitex.ExecOptions{
					Args: []any{bestCentroid, ac.chunkID},
				})
			}
			cutBytes := Float32ToBytes(cut)
			pendingChunks[ac.chunkID] = append(pendingChunks[ac.chunkID], cutBytes...)
			_ = sqlitex.Execute(conn, "INSERT INTO vectors_ann_index (chunk_id, chunk_position, vectors_id) VALUES (?, ?, ?)", &sqlitex.ExecOptions{
				Args: []any{ac.chunkID, ac.count, item.id},
			})
			ac.count++
			inserted++
		}
		for chunkID, blob := range pendingChunks {
			_ = sqlitex.Execute(conn, "UPDATE vectors_ann_chunks SET chunk = chunk || ? WHERE id = ?", &sqlitex.ExecOptions{
				Args: []any{blob, chunkID},
			})
		}
		var commitErr error
		endTx(&commitErr)
		if commitErr != nil {
			slog.Error("Transaction commit error", "error", commitErr)
		}
		slog.Debug("ANN sync progress", "step", end, "total", total, "pct", int(float64(end)/float64(total)*100.0), "done", inserted)
	}
	slog.Debug("ANN sync complete", "total", total)
	return nil
}
