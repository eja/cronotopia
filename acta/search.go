// Copyright (C) by Ubaldo Porcheddu <ubaldo@eja.it>

package acta

import (
	"cronotopia/atlas"
	"cronotopia/corpus"
	"cronotopia/vfs"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"time"
	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

func targetAttrs(query string, p SearchParams) map[string]any {
	m := map[string]any{}
	if query != "" {
		m["query"] = query
	}
	if p.HasSpace || p.Lat != 0 || p.Lon != 0 {
		r := p.RadiusKm
		if r <= 0 {
			r = 100.0
		}
		m["space"] = map[string]any{"latitude": p.Lat, "longitude": p.Lon, "radius": r}
	}
	if p.HasTime || p.Year != 0 || p.Month != 0 || p.Day != 0 {
		m["time"] = map[string]any{"year": p.Year, "month": p.Month, "day": p.Day, "range": p.Range}
	}
	if p.Limit > 0 {
		m["limit"] = p.Limit
	}
	return m
}

func SearchEvents(conn *sqlite.Conn, p SearchParams) ([]EventResult, error) {
	start := time.Now()
	searchType := "events:none"
	candidates := make([]EventResult, 0)
	var err error
	defer func() {
		if err != nil {
			slog.Error("search", "type", searchType, "error", err)
			return
		}
		slog.Debug("search", "type", searchType, "target", targetAttrs("", p), "results", len(candidates), "duration", time.Since(start).Round(time.Microsecond).String())
	}()

	hasSpace := p.HasSpace || (p.Lat != 0 || p.Lon != 0)
	hasTime := p.HasTime || (p.Year != 0 || p.Month != 0 || p.Day != 0)
	rtreeSchema := vfs.TableSchema(conn, "entity_places_rtree")
	placeSchema := vfs.TableSchema(conn, "entity_places")
	timeSchema := vfs.TableSchema(conn, "entity_times")
	entSchema := vfs.TableSchema(conn, "entities")
	artSchema := vfs.TableSchema(conn, "articles")
	hasArticles := vfs.HasSchemaTable(conn, artSchema, "articles")
	articleExpr := func(entityCol string) string {
		if !hasArticles {
			return "0"
		}
		return fmt.Sprintf("(SELECT a.id FROM %s.articles a WHERE a.entity_id = %s ORDER BY a.id LIMIT 1)", artSchema, entityCol)
	}
	if hasSpace && !vfs.HasSchemaTable(conn, rtreeSchema, "entity_places_rtree") {
		hasSpace = false
	}
	if hasTime && !vfs.HasSchemaTable(conn, timeSchema, "entity_times") {
		hasTime = false
	}
	if !hasSpace && !hasTime {
		return []EventResult{}, nil
	}
	switch {
	case hasSpace && hasTime:
		searchType = "events:space+time"
	case hasSpace:
		searchType = "events:space"
	default:
		searchType = "events:time"
	}
	if p.RadiusKm <= 0 {
		p.RadiusKm = 100.0
	}
	if p.Limit <= 0 {
		p.Limit = 100
	}
	targetJD := GetTargetJulianDay(p)
	seenEntity := make(map[int]bool)
	if hasSpace && !hasTime {
		minLat, maxLat, minLon, maxLon := atlas.BoundingBox(p.Lat, p.Lon, p.RadiusKm)
		cosLatSq := math.Pow(math.Cos(p.Lat*math.Pi/180.0), 2)
		sqlQuery := fmt.Sprintf(`
	SELECT
		p.entity_id, p.prop_code,
		p.latitude, p.longitude,
		COALESCE(e.title, 'T' || p.entity_id) as label,
		COALESCE(e.description, '') as description,
		COALESCE(%s, 0)
	FROM %s.entity_places_rtree r
	JOIN %s.entity_places p ON r.id = p.id
	LEFT JOIN %s.entities e ON p.entity_id = e.id
	WHERE r.max_lat >= ? AND r.min_lat <= ? AND r.max_lon >= ? AND r.min_lon <= ?
	ORDER BY ((p.latitude - ?) * (p.latitude - ?) + (p.longitude - ?) * (p.longitude - ?) * ?) ASC
	LIMIT ?
`, articleExpr("p.entity_id"), rtreeSchema, placeSchema, entSchema)
		err = sqlitex.Execute(conn, sqlQuery, &sqlitex.ExecOptions{
			Args: []any{minLat, maxLat, minLon, maxLon, p.Lat, p.Lat, p.Lon, p.Lon, cosLatSq, p.Limit * 8},
			ResultFunc: func(stmt *sqlite.Stmt) error {
				entID := int(stmt.ColumnInt64(0))
				if seenEntity[entID] {
					return nil
				}
				lat := stmt.ColumnFloat(2)
				lon := stmt.ColumnFloat(3)
				dist := atlas.HaversineDistance(p.Lat, p.Lon, lat, lon)
				if dist > p.RadiusKm {
					return nil
				}
				seenEntity[entID] = true
				info := GetEntityInfo(conn, entID, p.Lat, p.Lon)
				propCode := int(stmt.ColumnInt64(1))
				candidates = append(candidates, EventResult{
					ID:          entID,
					ArticleID:   int(stmt.ColumnInt64(6)),
					Code:        propCode,
					CodeLabel:   PropLabel(propCode),
					Lat:         info.Lat,
					Lon:         info.Lon,
					Year:        info.YearBegin,
					Label:       stmt.ColumnText(4),
					Description: stmt.ColumnText(5),
					DistanceKm:  dist,
					DateBegin:   info.DateBegin,
					DateEnd:     info.DateEnd,
					Times:       info.Times,
					Places:      info.Places,
					Media:       info.Media,
				})
				return nil
			},
		})
		if err != nil {
			candidates = nil
			return []EventResult{}, err
		}
		sort.Slice(candidates, func(i, j int) bool {
			return candidates[i].DistanceKm < candidates[j].DistanceKm
		})
	} else if !hasSpace && hasTime {
		var whereClauses []string
		var args []any
		var orderSQL string
		if p.Year != 0 {
			minJD, maxJD := GetJulianDayBounds(p.Year, p.Month, p.Day)
			if p.Range == 0 {
				if minJD == maxJD {
					whereClauses = append(whereClauses, "t.julian_day = ?")
					args = append(args, minJD)
				} else {
					whereClauses = append(whereClauses, "t.julian_day >= ? AND t.julian_day <= ?")
					args = append(args, minJD, maxJD)
				}
				orderSQL = "abs(t.julian_day - ?) ASC"
			} else if p.Range < 0 {
				whereClauses = append(whereClauses, "t.julian_day <= ?")
				args = append(args, minJD)
				orderSQL = "t.julian_day DESC"
			} else if p.Range > 0 {
				whereClauses = append(whereClauses, "t.julian_day >= ?")
				args = append(args, maxJD)
				orderSQL = "t.julian_day ASC"
			}
		} else if p.Month > 0 && p.Day > 0 {
			whereClauses = append(whereClauses, "t.month = ? AND t.day = ?")
			args = append(args, p.Month, p.Day)
			orderSQL = "t.year DESC"
		} else if p.Month > 0 {
			whereClauses = append(whereClauses, "t.month = ?")
			args = append(args, p.Month)
			orderSQL = "t.year DESC"
		} else if p.Day > 0 {
			whereClauses = append(whereClauses, "t.day = ?")
			args = append(args, p.Day)
			orderSQL = "t.year DESC"
		}
		sqlQuery := fmt.Sprintf(`
			SELECT
				t.entity_id, t.prop_code,
				t.day, t.month, t.year, t.julian_day,
				COALESCE(e.title, 'T' || t.entity_id) as label,
				COALESCE(e.description, '') as description,
				COALESCE(%s, 0)
			FROM %s.entity_times t
			LEFT JOIN %s.entities e ON t.entity_id = e.id
			WHERE %s
			ORDER BY %s
			LIMIT ?
		`, articleExpr("t.entity_id"), timeSchema, entSchema, strings.Join(whereClauses, " AND "), orderSQL)
		var finalArgs []any
		finalArgs = append(finalArgs, args...)
		if p.Year != 0 && p.Range == 0 {
			finalArgs = append(finalArgs, targetJD)
		}
		finalArgs = append(finalArgs, p.Limit*8)
		err = sqlitex.Execute(conn, sqlQuery, &sqlitex.ExecOptions{
			Args: finalArgs,
			ResultFunc: func(stmt *sqlite.Stmt) error {
				entID := int(stmt.ColumnInt64(0))
				if seenEntity[entID] {
					return nil
				}
				seenEntity[entID] = true
				jd := stmt.ColumnInt64(5)
				var timeDiff int64
				if p.Year != 0 {
					timeDiff = int64(math.Abs(float64(jd - targetJD)))
				}
				info := GetEntityInfo(conn, entID, 0, 0)
				propCode := int(stmt.ColumnInt64(1))
				candidates = append(candidates, EventResult{
					ID:          entID,
					ArticleID:   int(stmt.ColumnInt64(8)),
					Code:        propCode,
					CodeLabel:   PropLabel(propCode),
					Lat:         info.Lat,
					Lon:         info.Lon,
					Day:         int(stmt.ColumnInt64(2)),
					Month:       int(stmt.ColumnInt64(3)),
					Year:        int(stmt.ColumnInt64(4)),
					JulianDay:   jd,
					Label:       stmt.ColumnText(6),
					Description: stmt.ColumnText(7),
					TimeDiff:    timeDiff,
					DateBegin:   info.DateBegin,
					DateEnd:     info.DateEnd,
					Times:       info.Times,
					Places:      info.Places,
					Media:       info.Media,
				})
				return nil
			},
		})
		if err != nil {
			candidates = nil
			return []EventResult{}, err
		}
		if p.Year != 0 {
			if p.Range < 0 {
				sort.Slice(candidates, func(i, j int) bool {
					return candidates[i].JulianDay > candidates[j].JulianDay
				})
			} else if p.Range > 0 {
				sort.Slice(candidates, func(i, j int) bool {
					return candidates[i].JulianDay < candidates[j].JulianDay
				})
			} else {
				sort.Slice(candidates, func(i, j int) bool {
					return candidates[i].TimeDiff < candidates[j].TimeDiff
				})
			}
		}
	} else {
		minLat, maxLat, minLon, maxLon := atlas.BoundingBox(p.Lat, p.Lon, p.RadiusKm)
		var timeClauses []string
		var timeArgs []any
		var orderSQL string
		if p.Year != 0 {
			minJD, maxJD := GetJulianDayBounds(p.Year, p.Month, p.Day)
			if p.Range == 0 {
				if minJD == maxJD {
					timeClauses = append(timeClauses, "t.julian_day = ?")
					timeArgs = append(timeArgs, minJD)
				} else {
					timeClauses = append(timeClauses, "t.julian_day >= ? AND t.julian_day <= ?")
					timeArgs = append(timeArgs, minJD, maxJD)
				}
				orderSQL = "abs(t.julian_day - ?) ASC"
			} else if p.Range < 0 {
				timeClauses = append(timeClauses, "t.julian_day <= ?")
				timeArgs = append(timeArgs, minJD)
				orderSQL = "t.julian_day DESC"
			} else if p.Range > 0 {
				timeClauses = append(timeClauses, "t.julian_day >= ?")
				timeArgs = append(timeArgs, maxJD)
				orderSQL = "t.julian_day ASC"
			}
		} else if p.Month > 0 && p.Day > 0 {
			timeClauses = append(timeClauses, "t.month = ? AND t.day = ?")
			timeArgs = append(timeArgs, p.Month, p.Day)
			orderSQL = "t.year DESC"
		} else if p.Month > 0 {
			timeClauses = append(timeClauses, "t.month = ?")
			timeArgs = append(timeArgs, p.Month)
			orderSQL = "t.year DESC"
		} else if p.Day > 0 {
			timeClauses = append(timeClauses, "t.day = ?")
			timeArgs = append(timeArgs, p.Day)
			orderSQL = "t.year DESC"
		}
		whereSQL := "r.max_lat >= ? AND r.min_lat <= ? AND r.max_lon >= ? AND r.min_lon <= ? AND " + strings.Join(timeClauses, " AND ")
		sqlQuery := fmt.Sprintf(`
			SELECT
				t.entity_id, t.prop_code,
				p.latitude, p.longitude,
				t.day, t.month, t.year, t.julian_day,
				COALESCE(e.title, 'T' || t.entity_id) as label,
				COALESCE(e.description, '') as description,
				COALESCE(%s, 0)
			FROM %s.entity_places_rtree r
			JOIN %s.entity_places p ON r.id = p.id
			JOIN %s.entity_times t ON p.entity_id = t.entity_id
			LEFT JOIN %s.entities e ON t.entity_id = e.id
			WHERE %s
			ORDER BY %s
			LIMIT ?
		`, articleExpr("t.entity_id"), rtreeSchema, placeSchema, timeSchema, entSchema, whereSQL, orderSQL)
		finalArgs := []any{minLat, maxLat, minLon, maxLon}
		finalArgs = append(finalArgs, timeArgs...)
		if p.Year != 0 && p.Range == 0 {
			finalArgs = append(finalArgs, targetJD)
		}
		finalArgs = append(finalArgs, p.Limit*8)
		err = sqlitex.Execute(conn, sqlQuery, &sqlitex.ExecOptions{
			Args: finalArgs,
			ResultFunc: func(stmt *sqlite.Stmt) error {
				entID := int(stmt.ColumnInt64(0))
				if seenEntity[entID] {
					return nil
				}
				lat := stmt.ColumnFloat(2)
				lon := stmt.ColumnFloat(3)
				dist := atlas.HaversineDistance(p.Lat, p.Lon, lat, lon)
				if dist > p.RadiusKm {
					return nil
				}
				seenEntity[entID] = true
				jd := stmt.ColumnInt64(7)
				var timeDiff int64
				if p.Year != 0 {
					timeDiff = int64(math.Abs(float64(jd - targetJD)))
				}
				info := GetEntityInfo(conn, entID, p.Lat, p.Lon)
				propCode := int(stmt.ColumnInt64(1))
				candidates = append(candidates, EventResult{
					ID:          entID,
					ArticleID:   int(stmt.ColumnInt64(10)),
					Code:        propCode,
					CodeLabel:   PropLabel(propCode),
					Lat:         info.Lat,
					Lon:         info.Lon,
					Day:         int(stmt.ColumnInt64(4)),
					Month:       int(stmt.ColumnInt64(5)),
					Year:        int(stmt.ColumnInt64(6)),
					JulianDay:   jd,
					Label:       stmt.ColumnText(8),
					Description: stmt.ColumnText(9),
					DistanceKm:  dist,
					TimeDiff:    timeDiff,
					DateBegin:   info.DateBegin,
					DateEnd:     info.DateEnd,
					Times:       info.Times,
					Places:      info.Places,
					Media:       info.Media,
				})
				return nil
			},
		})
		if err != nil {
			candidates = nil
			return []EventResult{}, err
		}
		if p.Year != 0 {
			if p.Range < 0 {
				sort.Slice(candidates, func(i, j int) bool {
					return candidates[i].JulianDay > candidates[j].JulianDay
				})
			} else if p.Range > 0 {
				sort.Slice(candidates, func(i, j int) bool {
					return candidates[i].JulianDay < candidates[j].JulianDay
				})
			} else {
				sort.Slice(candidates, func(i, j int) bool {
					if candidates[i].DistanceKm != candidates[j].DistanceKm {
						return candidates[i].DistanceKm < candidates[j].DistanceKm
					}
					return candidates[i].TimeDiff < candidates[j].TimeDiff
				})
			}
		} else {
			sort.Slice(candidates, func(i, j int) bool {
				return candidates[i].DistanceKm < candidates[j].DistanceKm
			})
		}
	}
	if len(candidates) > p.Limit {
		candidates = candidates[:p.Limit]
	}
	return candidates, nil
}

func searchEntityLabels(conn *sqlite.Conn, searchQuery string, limit int, p SearchParams) ([]SearchResult, time.Duration, error) {
	start := time.Now()
	sanitized := corpus.SanitizeQuery(searchQuery)
	if sanitized == "" {
		return nil, time.Since(start), nil
	}
	ftsSchema := vfs.TableSchema(conn, "entity_label_search")
	if !vfs.HasSchemaTable(conn, ftsSchema, "entity_label_search") {
		return nil, time.Since(start), nil
	}
	entSchema := vfs.TableSchema(conn, "entities")
	artSchema := vfs.TableSchema(conn, "articles")
	articleExpr := "0"
	if vfs.HasSchemaTable(conn, artSchema, "articles") {
		articleExpr = fmt.Sprintf("(SELECT a.id FROM %s.articles a WHERE a.entity_id = m.entity_id ORDER BY a.id LIMIT 1)", artSchema)
	}
	hasSpace := p.HasSpace || (p.Lat != 0 || p.Lon != 0)
	hasTime := p.HasTime || (p.Year != 0 || p.Month != 0 || p.Day != 0)
	if p.RadiusKm <= 0 {
		p.RadiusKm = 100.0
	}
	fetchLimit := limit * 6
	if fetchLimit < 60 {
		fetchLimit = 60
	}
	if hasSpace || hasTime {
		fetchLimit = MaxSearchCandidates
	}
	sqlQuery := fmt.Sprintf(`
		WITH matched AS (
			SELECT
				rowid AS entity_id,
				bm25(entity_label_search) AS power,
				snippet(entity_label_search, 0, '<mark>', '</mark>', '...', 16) AS snip
			FROM %s.entity_label_search
			WHERE entity_label_search MATCH ?
		)
		SELECT
			m.entity_id,
			COALESCE(e.title, 'Q' || m.entity_id) AS title,
			COALESCE(e.description, '') AS description,
			COALESCE(%s, 0),
			m.snip,
			m.power
		FROM matched m
		LEFT JOIN %s.entities e ON m.entity_id = e.id
		ORDER BY m.power ASC
		LIMIT ?
	`, ftsSchema, articleExpr, entSchema)
	var results []SearchResult
	seenEntity := make(map[int]bool)
	err := sqlitex.Execute(conn, sqlQuery, &sqlitex.ExecOptions{
		Args: []any{sanitized, fetchLimit},
		ResultFunc: func(stmt *sqlite.Stmt) error {
			if len(results) >= limit {
				return ErrDone
			}
			entID := int(stmt.ColumnInt64(0))
			if seenEntity[entID] {
				return nil
			}
			info := GetEntityInfo(conn, entID, p.Lat, p.Lon)
			matchCode := 0
			if hasSpace {
				if !info.HasCoord || atlas.HaversineDistance(p.Lat, p.Lon, info.Lat, info.Lon) > p.RadiusKm {
					return nil
				}
				matchCode = info.Code
			}
			if hasTime {
				matched, code := MatchesTime(conn, entID, p)
				if !matched {
					return nil
				}
				matchCode = code
			}
			seenEntity[entID] = true
			title := stmt.ColumnText(1)
			desc := stmt.ColumnText(2)
			snip := desc
			if snip == "" {
				snip = stmt.ColumnText(4)
			}
			if snip == "" {
				snip = title
			}
			res := SearchResult{
				EntityID:  entID,
				ArticleID: int(stmt.ColumnInt64(3)),
				Title:     title,
				Text:      desc,
				Snippet:   snip,
				Power:     corpus.NormalizeBM25(stmt.ColumnFloat(5)),
				Lat:       info.Lat,
				Lon:       info.Lon,
				Year:      info.YearBegin,
				Code:      matchCode,
				CodeLabel: PropLabel(matchCode),
				DateBegin: info.DateBegin,
				DateEnd:   info.DateEnd,
				Times:     info.Times,
				Places:    info.Places,
				Media:     info.Media,
				Type:      "T",
			}
			results = append(results, res)
			if len(results) >= limit {
				return ErrDone
			}
			return nil
		},
	})
	if err != nil && !errors.Is(err, ErrDone) {
		return nil, time.Since(start), err
	}
	return results, time.Since(start), nil
}

func SearchEntityLabels(conn *sqlite.Conn, searchQuery string, limit int, searchParams ...SearchParams) ([]SearchResult, error) {
	var p SearchParams
	if len(searchParams) > 0 {
		p = searchParams[0]
	}
	logParams := p
	if logParams.Limit <= 0 {
		logParams.Limit = limit
	}
	results, dur, err := searchEntityLabels(conn, searchQuery, limit, p)
	if err != nil {
		slog.Error("search", "type", "entity", "error", err)
		return nil, err
	}
	slog.Debug("search", "type", "entity", "target", targetAttrs(searchQuery, logParams), "results", len(results), "duration", dur.Round(time.Microsecond).String())
	return results, nil
}

func EnrichMatches(conn *sqlite.Conn, matches []corpus.SectionMatch, matchType string, p SearchParams) []SearchResult {
	hasSpace := p.HasSpace || (p.Lat != 0 || p.Lon != 0)
	hasTime := p.HasTime || (p.Year != 0 || p.Month != 0 || p.Day != 0)
	if hasSpace && p.RadiusKm <= 0 {
		p.RadiusKm = 100.0
	}
	var results []SearchResult
	seen := make(map[string]bool)
	for _, m := range matches {
		var key string
		if m.EntityID != 0 {
			key = fmt.Sprintf("e:%d", m.EntityID)
		} else if m.ArticleID != 0 {
			key = fmt.Sprintf("a:%d", m.ArticleID)
		} else {
			key = fmt.Sprintf("s:%d", m.SectionID)
		}
		if seen[key] {
			continue
		}
		info := GetEntityInfo(conn, m.EntityID, p.Lat, p.Lon)
		matchCode := 0
		if hasSpace {
			if !info.HasCoord || atlas.HaversineDistance(p.Lat, p.Lon, info.Lat, info.Lon) > p.RadiusKm {
				continue
			}
			matchCode = info.Code
		}
		if hasTime {
			matched, code := MatchesTime(conn, m.EntityID, p)
			if !matched {
				continue
			}
			matchCode = code
		}
		seen[key] = true
		results = append(results, SearchResult{
			EntityID:  m.EntityID,
			ArticleID: m.ArticleID,
			Title:     m.Title,
			Text:      m.Content,
			Snippet:   m.Snippet,
			Power:     m.Score,
			Lat:       info.Lat,
			Lon:       info.Lon,
			Year:      info.YearBegin,
			Code:      matchCode,
			CodeLabel: PropLabel(matchCode),
			DateBegin: info.DateBegin,
			DateEnd:   info.DateEnd,
			Times:     info.Times,
			Places:    info.Places,
			Media:     info.Media,
			Type:      matchType,
		})
		if p.Limit > 0 && len(results) >= p.Limit {
			break
		}
	}
	return results
}

func SearchHybrid(conn *sqlite.Conn, eng *corpus.Engine, query string, limit int, searchParams ...SearchParams) ([]SearchResult, error) {
	start := time.Now()
	if limit <= 0 {
		limit = 10
	}
	var p SearchParams
	if len(searchParams) > 0 {
		p = searchParams[0]
	}
	logParams := p
	if logParams.Limit <= 0 {
		logParams.Limit = limit
	}
	candidateLimit := limit * 6
	if candidateLimit < 60 {
		candidateLimit = 60
	}
	if p.HasSpace || p.HasTime || (p.Lat != 0 || p.Lon != 0) || (p.Year != 0 || p.Month != 0 || p.Day != 0) {
		candidateLimit = MaxSearchCandidates
	}
	var lastErr error
	enrichParams := p
	enrichParams.Limit = candidateLimit
	entResults, entDur, err := searchEntityLabels(conn, query, candidateLimit, enrichParams)
	if err != nil {
		lastErr = err
	}
	lexStart := time.Now()
	var lexResults []SearchResult
	rawLex, _, err := corpus.SearchLexicalWithStats(conn, query, candidateLimit)
	if err != nil {
		lastErr = err
	} else {
		lexResults = EnrichMatches(conn, rawLex, "L", enrichParams)
	}
	lexDur := time.Since(lexStart)

	semStart := time.Now()
	var semResults []SearchResult
	vecStats := corpus.VectorSearchStats{Mode: "disabled"}
	if eng != nil {
		rawSem, stats, err := corpus.SearchVectorsWithStats(conn, eng, query, candidateLimit)
		vecStats = stats
		if err != nil {
			lastErr = err
		} else {
			semResults = EnrichMatches(conn, rawSem, "S", enrichParams)
		}
	}
	semDur := time.Since(semStart)

	mergeStart := time.Now()
	type candidate struct {
		item     SearchResult
		rrfScore float64
	}
	candMap := make(map[string]*candidate)
	candKey := func(res SearchResult) string {
		if res.EntityID != 0 {
			return fmt.Sprintf("e:%d", res.EntityID)
		}
		if res.ArticleID != 0 {
			return fmt.Sprintf("a:%d", res.ArticleID)
		}
		return fmt.Sprintf("x:%s:%s", res.Title, res.Text)
	}
	const kRRF = 60.0
	mergeList := func(results []SearchResult) {
		for rank, res := range results {
			key := candKey(res)
			scoreBonus := 1.0 / (kRRF + float64(rank+1))
			if existing, ok := candMap[key]; ok {
				existing.rrfScore += scoreBonus
				if strings.Contains(res.Snippet, "<mark>") || (len(res.Snippet) > len(existing.item.Snippet) && !strings.Contains(existing.item.Snippet, "<mark>")) {
					existing.item.Snippet = res.Snippet
				}
				if existing.item.Text == "" && res.Text != "" {
					existing.item.Text = res.Text
				}
				if existing.item.Lat == 0 && res.Lat != 0 {
					existing.item.Lat = res.Lat
					existing.item.Lon = res.Lon
				}
				if existing.item.Year == 0 && res.Year != 0 {
					existing.item.Year = res.Year
				}
				if existing.item.Code == 0 && res.Code != 0 {
					existing.item.Code = res.Code
					existing.item.CodeLabel = res.CodeLabel
				}
				if existing.item.DateBegin == "" && res.DateBegin != "" {
					existing.item.DateBegin = res.DateBegin
					existing.item.DateEnd = res.DateEnd
				}
				if len(existing.item.Times) == 0 && len(res.Times) > 0 {
					existing.item.Times = res.Times
				}
				if len(existing.item.Places) == 0 && len(res.Places) > 0 {
					existing.item.Places = res.Places
				}
				if existing.item.ArticleID == 0 && res.ArticleID != 0 {
					existing.item.ArticleID = res.ArticleID
				}
				if existing.item.EntityID == 0 && res.EntityID != 0 {
					existing.item.EntityID = res.EntityID
				}
				if len(existing.item.Media) == 0 && len(res.Media) > 0 {
					existing.item.Media = res.Media
				}
				existing.item.Type = "H"
			} else {
				candMap[key] = &candidate{
					item:     res,
					rrfScore: scoreBonus,
				}
			}
		}
	}
	mergeList(entResults)
	mergeList(lexResults)
	mergeList(semResults)
	merged := make([]*candidate, 0, len(candMap))
	for _, c := range candMap {
		merged = append(merged, c)
	}
	sort.Slice(merged, func(i, j int) bool {
		return merged[i].rrfScore > merged[j].rrfScore
	})
	if len(merged) > limit {
		merged = merged[:limit]
	}
	maxPossibleRRF := 0.0
	numActiveLists := 0
	if len(entResults) > 0 {
		numActiveLists++
	}
	if len(lexResults) > 0 {
		numActiveLists++
	}
	if len(semResults) > 0 {
		numActiveLists++
	}
	if numActiveLists > 0 {
		maxPossibleRRF = float64(numActiveLists) / (kRRF + 1.0)
	}
	results := make([]SearchResult, len(merged))
	for i, c := range merged {
		if maxPossibleRRF > 0 {
			c.item.Power = (c.rrfScore / maxPossibleRRF) * 100.0
		}
		results[i] = c.item
	}
	mergeDur := time.Since(mergeStart)
	totalDur := time.Since(start)

	if len(results) == 0 && lastErr != nil {
		slog.Error("search", "type", "hybrid", "error", lastErr)
		return []SearchResult{}, lastErr
	}
	slog.Debug("search", "type", "hybrid",
		"target", targetAttrs(query, logParams),
		"entity", map[string]any{"results": len(entResults), "duration": entDur.Round(time.Microsecond).String()},
		"lexical", map[string]any{"results": len(lexResults), "duration": lexDur.Round(time.Microsecond).String()},
		"semantic", map[string]any{
			"duration":          semDur.Round(time.Microsecond).String(),
			"results":           len(semResults),
			"mode":              vecStats.Mode,
			"embeddingDuration": vecStats.EmbedDuration.Round(time.Microsecond).String(),
			"scanDuration":      vecStats.ScanDuration.Round(time.Microsecond).String()},
		"merge", map[string]any{"results": len(results), "duration": mergeDur.Round(time.Microsecond).String()},
		"results", len(results), "duration", totalDur.Round(time.Microsecond).String())

	return results, nil
}
