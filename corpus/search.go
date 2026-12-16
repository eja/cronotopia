// Copyright (C) by Ubaldo Porcheddu <ubaldo@eja.it>

package corpus

import (
	"cronotopia/vfs"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

type SectionMatch struct {
	EntityID  int
	ArticleID int
	SectionID int
	Title     string
	Content   string
	Snippet   string
	Score     float64
}

type VectorSearchStats struct {
	Mode          string
	EmbedDuration time.Duration
	ScanDuration  time.Duration
	TotalDuration time.Duration
}

func SanitizeQuery(query string) string {
	words := strings.Fields(query)
	if len(words) == 0 {
		return ""
	}
	var sanitized []string
	for _, w := range words {
		clean := strings.ReplaceAll(w, `"`, `""`)
		sanitized = append(sanitized, `"`+clean+`"`)
	}
	return strings.Join(sanitized, " ")
}

func Snippet(val string, maxLen int) string {
	if utf8.RuneCountInString(val) > maxLen {
		runes := []rune(val)
		return string(runes[:maxLen]) + "..."
	}
	return val
}

func NormalizeBM25(score float64) float64 {
	rawScore := -score
	if rawScore < 0 {
		rawScore = 0
	}
	const c = 0.1
	return (1.0 - math.Exp(-c*rawScore)) * 100.0
}

func SearchLexicalWithStats(conn *sqlite.Conn, searchQuery string, limit int) ([]SectionMatch, time.Duration, error) {
	start := time.Now()
	sanitized := SanitizeQuery(searchQuery)
	if sanitized == "" {
		return nil, time.Since(start), nil
	}
	ftsSchema := vfs.TableSchema(conn, "section_search")
	if !vfs.HasSchemaTable(conn, ftsSchema, "section_search") {
		return nil, time.Since(start), nil
	}
	secSchema := vfs.TableSchema(conn, "sections")
	artSchema := vfs.TableSchema(conn, "articles")
	if limit <= 0 {
		limit = 10
	}

	cleanQuery := strings.TrimSpace(searchQuery)
	candLimit := max(limit*15, 200)

	sqlQuery := fmt.Sprintf(`
		SELECT
			COALESCE(a.entity_id, 0),
			COALESCE(a.title, s.title),
			COALESCE(a.id, 0),
			s.content,
			snippet(section_search, 1, '<mark>', '</mark>', '...', 32) as snippet,
			(
				bm25(section_search, 10.0, 1.0)
				* (CASE WHEN LOWER(COALESCE(a.title, s.title)) = LOWER(?) THEN 2.0 ELSE 1.0 END)
				/ ((1.0 + 0.2 * COALESCE(s.pow, 0)) * (1.0 + 0.02 * LENGTH(COALESCE(a.title, s.title))))
			) as power,
			s.id,
			COALESCE(s.pow, 0)
		FROM %s.section_search
		JOIN %s.sections s ON section_search.rowid = s.id
		LEFT JOIN %s.articles a ON s.article_id = a.id
		WHERE section_search MATCH ?
		ORDER BY power ASC
		LIMIT ?
	`, ftsSchema, secSchema, artSchema)

	type candidate struct {
		match    SectionMatch
		rawPower float64
		adjPower float64
		pow      int
	}

	var candidates []candidate
	var articleIDs []int
	seenEntity := make(map[int]bool)
	seenArticle := make(map[int]bool)

	err := sqlitex.Execute(conn, sqlQuery, &sqlitex.ExecOptions{
		Args: []any{cleanQuery, sanitized, candLimit},
		ResultFunc: func(stmt *sqlite.Stmt) error {
			res := SectionMatch{
				EntityID:  int(stmt.ColumnInt64(0)),
				Title:     stmt.ColumnText(1),
				ArticleID: int(stmt.ColumnInt64(2)),
				Content:   stmt.ColumnText(3),
				Snippet:   stmt.ColumnText(4),
				SectionID: int(stmt.ColumnInt64(6)),
			}
			if res.Snippet == "" {
				res.Snippet = Snippet(res.Content, 160)
			}

			dedupKey := res.EntityID
			if dedupKey == 0 {
				dedupKey = -res.ArticleID
			}
			if dedupKey == 0 {
				dedupKey = -res.SectionID
			}
			if seenEntity[dedupKey] {
				return nil
			}
			seenEntity[dedupKey] = true

			if res.ArticleID > 0 && !seenArticle[res.ArticleID] {
				seenArticle[res.ArticleID] = true
				articleIDs = append(articleIDs, res.ArticleID)
			}

			candidates = append(candidates, candidate{
				match:    res,
				rawPower: stmt.ColumnFloat(5),
				pow:      int(stmt.ColumnInt64(7)),
			})
			return nil
		},
	})
	if err != nil {
		return nil, time.Since(start), err
	}
	if len(candidates) == 0 {
		return nil, time.Since(start), nil
	}

	articleChars := make(map[int]int64, len(articleIDs))
	for i := 0; i < len(articleIDs); i += 500 {
		end := min(i+500, len(articleIDs))
		chunk := articleIDs[i:end]
		placeholders := make([]string, len(chunk))
		args := make([]any, len(chunk))
		for idx, id := range chunk {
			placeholders[idx] = "?"
			args[idx] = id
		}
		lenQuery := fmt.Sprintf(`
			SELECT article_id, COALESCE(SUM(LENGTH(content)), 0)
			FROM %s.sections
			WHERE article_id IN (%s)
			GROUP BY article_id
		`, secSchema, strings.Join(placeholders, ","))
		if err := sqlitex.Execute(conn, lenQuery, &sqlitex.ExecOptions{
			Args: args,
			ResultFunc: func(stmt *sqlite.Stmt) error {
				articleChars[int(stmt.ColumnInt64(0))] = stmt.ColumnInt64(1)
				return nil
			},
		}); err != nil {
			return nil, time.Since(start), err
		}
	}

	for i := range candidates {
		c := &candidates[i]
		totalChars := articleChars[c.match.ArticleID]
		if totalChars == 0 {
			totalChars = int64(len(c.match.Content))
		}
		weight := math.Log1p(float64(totalChars) / 1000.0)
		boost := 1.0 + 0.15*weight
		if strings.EqualFold(c.match.Title, cleanQuery) {
			boost += 0.25
		}
		c.adjPower = c.rawPower * boost
		c.match.Score = NormalizeBM25(c.adjPower)
	}

	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].adjPower < candidates[j].adjPower
	})

	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	results := make([]SectionMatch, len(candidates))
	for i, c := range candidates {
		results[i] = c.match
	}
	return results, time.Since(start), nil
}

func SearchLexical(conn *sqlite.Conn, searchQuery string, limit int) ([]SectionMatch, error) {
	results, dur, err := SearchLexicalWithStats(conn, searchQuery, limit)
	attrs := []any{
		slog.String("type", "lexical"),
		slog.Group("target",
			slog.String("query", searchQuery),
			slog.Int("limit", limit),
		),
		slog.Int("results", len(results)),
		slog.String("duration", dur.Round(time.Microsecond).String()),
	}
	if err != nil {
		attrs = append(attrs, slog.String("error", err.Error()))
		slog.Error("search", attrs...)
	}
	if err != nil {
		return nil, err
	}
	return results, nil
}

func SearchVectorsWithStats(conn *sqlite.Conn, eng *Engine, query string, limit int) ([]SectionMatch, VectorSearchStats, error) {
	start := time.Now()
	var stats VectorSearchStats
	if eng == nil {
		stats.Mode = "disabled"
		stats.TotalDuration = time.Since(start)
		return []SectionMatch{}, stats, nil
	}
	if limit <= 0 {
		limit = 10
	}
	fullQuery := eng.config.ModelPrefixSearch + query
	embedStart := time.Now()
	queryEmbedding, err := eng.Embeddings(fullQuery)
	stats.EmbedDuration = time.Since(embedStart)
	if err != nil {
		stats.Mode = "error"
		stats.TotalDuration = time.Since(start)
		return nil, stats, err
	}
	scanStart := time.Now()
	var candidates []VectorDistance
	switch {
	case eng.HasANN(conn) && eng.HasANNCentroids(conn):
		stats.Mode = "ann"
		candidates, err = eng.SearchAnn(conn, queryEmbedding, eng.config.AnnSize, limit*6)
		if err != nil {
			stats.ScanDuration = time.Since(scanStart)
			stats.TotalDuration = time.Since(start)
			return nil, stats, err
		}
	case eng.HasVectors(conn):
		stats.Mode = "linear"
		candidates, err = eng.SearchVectorsLinear(conn, queryEmbedding, eng.config.AnnSize, limit*6)
		if err != nil {
			stats.ScanDuration = time.Since(scanStart)
			stats.TotalDuration = time.Since(start)
			return nil, stats, err
		}
	default:
		stats.Mode = "none"
		stats.ScanDuration = time.Since(scanStart)
		stats.TotalDuration = time.Since(start)
		return []SectionMatch{}, stats, nil
	}
	annIndexSchema := vfs.TableSchema(conn, "vectors_ann_index")
	secSchema := vfs.TableSchema(conn, "sections")
	artSchema := vfs.TableSchema(conn, "articles")
	results := make([]SectionMatch, 0, limit)
	seenEntity := make(map[int]bool)
	for _, v := range candidates {
		var vectorID int64
		if v.ID != 0 {
			vectorID = v.ID
		} else {
			_ = sqlitex.Execute(conn, fmt.Sprintf("SELECT vectors_id FROM %s.vectors_ann_index WHERE chunk_id = ? AND chunk_position = ? LIMIT 1", annIndexSchema), &sqlitex.ExecOptions{
				Args: []any{v.ChunkRowID, v.ChunkPosition},
				ResultFunc: func(stmt *sqlite.Stmt) error {
					vectorID = stmt.ColumnInt64(0)
					return nil
				},
			})
		}
		if vectorID == 0 {
			continue
		}
		var res SectionMatch
		querySQL := fmt.Sprintf(`
			SELECT COALESCE(a.entity_id, 0), COALESCE(a.title, s.title), s.content, COALESCE(a.id, 0), s.id
			FROM %s.sections s
			LEFT JOIN %s.articles a ON s.article_id = a.id
			WHERE s.id = ?
		`, secSchema, artSchema)
		_ = sqlitex.Execute(conn, querySQL, &sqlitex.ExecOptions{
			Args: []any{vectorID},
			ResultFunc: func(stmt *sqlite.Stmt) error {
				res.EntityID = int(stmt.ColumnInt64(0))
				res.Title = stmt.ColumnText(1)
				res.Content = stmt.ColumnText(2)
				res.ArticleID = int(stmt.ColumnInt64(3))
				res.SectionID = int(stmt.ColumnInt64(4))
				return nil
			},
		})
		dedupKey := res.EntityID
		if dedupKey == 0 {
			dedupKey = -res.ArticleID
		}
		if dedupKey == 0 {
			dedupKey = -res.SectionID
		}
		if seenEntity[dedupKey] {
			continue
		}
		seenEntity[dedupKey] = true
		if res.EntityID != 0 {
			seenEntity[res.EntityID] = true
		}
		res.Snippet = Snippet(res.Content, 160)
		res.Score = math.Max(0, math.Min(100, float64((v.Distance+1.0)/2.0*100.0)))
		results = append(results, res)
		if len(results) >= limit {
			break
		}
	}
	stats.ScanDuration = time.Since(scanStart)
	stats.TotalDuration = time.Since(start)
	return results, stats, nil
}

func SearchVectors(conn *sqlite.Conn, eng *Engine, query string, limit int) ([]SectionMatch, error) {
	results, stats, err := SearchVectorsWithStats(conn, eng, query, limit)
	attrs := []any{
		slog.String("type", "semantic"),
		slog.String("mode", stats.Mode),
		slog.Group("target",
			slog.String("query", query),
			slog.Int("limit", limit),
		),
		slog.Int("results", len(results)),
		slog.String("embeddingDuration", stats.EmbedDuration.Round(time.Microsecond).String()),
		slog.String("scanningDuration", stats.ScanDuration.Round(time.Microsecond).String()),
		slog.String("duration", stats.TotalDuration.Round(time.Microsecond).String()),
	}
	if err != nil {
		attrs = append(attrs, slog.String("error", err.Error()))
		slog.Error("search", attrs...)
	}
	if err != nil {
		return nil, err
	}
	return results, nil
}
