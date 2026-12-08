// Copyright (C) by Ubaldo Porcheddu <ubaldo@eja.it>

package web

import (
	"fmt"
	"log/slog"
	"net"
	"net/http"

	"cronotopia/atlas"
	"cronotopia/corpus"
	"cronotopia/vfs"
	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

type ServerCapabilities struct {
	Acta      bool `json:"acta"`
	Lexical   bool `json:"lexical"`
	Semantic  bool `json:"semantic"`
	Map       bool `json:"map"`
	Elevation bool `json:"elevation"`
	Media     bool `json:"media"`
}

type SettingsResponse struct {
	Capabilities ServerCapabilities `json:"capabilities"`
	Modes        []string           `json:"modes"`
	Map          *atlas.Config      `json:"map,omitempty"`
}

type Server struct {
	pool    *sqlitex.Pool
	engine  *corpus.Engine
	name    string
	version string
}

func NewServer(pool *sqlitex.Pool, engine *corpus.Engine, name, version string) *Server {
	return &Server{
		pool:    pool,
		engine:  engine,
		name:    name,
		version: version,
	}
}

func hasData(conn *sqlite.Conn, table string) bool {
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

func (s *Server) getCapabilities(conn *sqlite.Conn) ServerCapabilities {
	hasActa := hasData(conn, "entity_times") || hasData(conn, "entity_places") || hasData(conn, "entity_label_search")
	hasLexical := hasData(conn, "section_search")
	hasSemantic := s.engine != nil && (s.engine.HasANN(conn) || s.engine.HasVectors(conn))
	hasMap := hasData(conn, "tiles") || hasData(conn, "tiles_shallow")
	hasElevation := hasData(conn, "elevations")
	hasMedia := hasData(conn, "media")

	return ServerCapabilities{
		Acta:      hasActa,
		Lexical:   hasLexical,
		Semantic:  hasSemantic,
		Map:       hasMap,
		Elevation: hasElevation,
		Media:     hasMedia,
	}
}

func (s *Server) getAvailableModes(caps ServerCapabilities) []string {
	var modes []string
	knowledgeCount := 0
	if caps.Acta {
		knowledgeCount++
	}
	if caps.Lexical {
		knowledgeCount++
	}
	if caps.Semantic {
		knowledgeCount++
	}
	if knowledgeCount >= 2 {
		modes = append(modes, "hybrid")
	}
	if caps.Acta {
		modes = append(modes, "entity")
	}
	if caps.Lexical {
		modes = append(modes, "lexical")
	}
	if caps.Semantic {
		modes = append(modes, "semantic")
	}
	if caps.Media {
		modes = append(modes, "media")
	}
	return modes
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/search", s.handleUnifiedSearch)
	mux.HandleFunc("/api/article", s.handleUnifiedSearch)
	mux.HandleFunc("/api/settings", s.handleSettings)
	mux.HandleFunc("/api/media", s.handleMedia)
	mux.HandleFunc("/api/map", s.handleMap)
	mux.HandleFunc("/tiles/", s.handleTiles)
	mux.HandleFunc("/mcp", s.handleMCP)
	mux.HandleFunc("/", ServeAssets)

	return mux
}

func (s *Server) Start(host string, port int) error {
	addr := fmt.Sprintf("%s:%d", host, port)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	slog.Info("Web server started", "address", addr)
	srv := &http.Server{Handler: s.Routes()}
	return srv.Serve(listener)
}
