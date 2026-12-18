// Copyright (C) by Ubaldo Porcheddu <ubaldo@eja.it>

package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"os"
	"strconv"
	"strings"

	"cronotopia/acta"
	"cronotopia/atlas"
	"cronotopia/corpus"
	"cronotopia/media"
	"cronotopia/vfs"
	"cronotopia/web"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/shell"
)

const (
	Name    = "Cronotopia"
	Version = "8.12.18"
)

var (
	options *Config
)

func main() {
	options = &Config{}

	flag.Var(&options.dbPath, "db", "SQLite database path (repeatable or comma-separated)")
	flag.BoolVar(&options.dbShell, "db-shell", false, "Start interactive SQLite shell")
	flag.BoolVar(&options.compress, "compress", false, "Compress database (-db) to seekable zstd")
	flag.BoolVar(&options.decompress, "decompress", false, "Decompress database (-db) from seekable zstd")
	flag.StringVar(&options.merge, "merge", "", "Merge existing SQLite or seekable zstd database into target database (-db)")
	flag.StringVar(&options.corpusImport, "import-corpus", "", "Append pre-structured corpus from JSON Lines file (.jsonl, .gz, .bz2)")
	flag.StringVar(&options.wikidataImport, "import-wikidata", "", "Wikidata dump URL or file (.json, .gz, .bz2)")
	flag.StringVar(&options.wikipediaImport, "import-wikipedia", "", "Wikipedia Enterprise HTML dump URL or tar.gz file")
	flag.StringVar(&options.wikiliteImport, "import-wikilite", "", "Import pre-indexed Wikilite SQLite database")
	flag.StringVar(&options.ggufImport, "import-gguf", "", "Import GGUF model directly into the db")
	flag.StringVar(&options.pmtilesImport, "import-pmtiles", "", "Import PMTiles file into the tiles table")
	flag.StringVar(&options.etopoImport, "import-etopo", "", "Import NOAA ETOPO GeoTIFF into elevations table")
	flag.StringVar(&options.mediaImport, "import-media", "", "Import media SQLite database")
	flag.IntVar(&options.zoom, "zoom", 12, "Max zoom level")
	flag.IntVar(&options.arc, "arc", 30, "Elevation arc size in seconds used by the ETOPO import")

	flag.BoolVar(&options.aiSync, "ai-sync", false, "Generate vector embeddings for imported articles")
	flag.BoolVar(&options.aiAnn, "ai-ann", true, "Generate ANN clustered vector index")
	flag.IntVar(&options.aiAnnSize, "ai-ann-size", 64, "MRL Matryoshka dimensionality")
	flag.BoolVar(&options.aiAnnSync, "ai-ann-sync", false, "Generate ANN index only for missing sections")
	flag.BoolVar(&options.aiApi, "ai-api", false, "Use HTTP API for embeddings")
	flag.StringVar(&options.aiApiKey, "ai-api-key", "", "API Key for AI provider")
	flag.StringVar(&options.aiApiUrl, "ai-api-url", "http://localhost:9931/v1/embeddings", "AI API URL")
	flag.StringVar(&options.aiModel, "ai-model", "Qwen3-Embedding-0.6B-Q8_0", "Model identifier")
	flag.StringVar(&options.aiModelPrefixSave, "ai-model-prefix-save", "", "Prefix for passage embeddings")
	flag.StringVar(&options.aiModelPrefixSearch, "ai-model-prefix-search", "Instruct: Given a web search query, retrieve relevant passages that answer the query\nQuery: ", "Prefix for query embeddings")
	flag.BoolVar(&options.aiCache, "ai-cache", true, "Keep model weights cached in RAM")

	flag.IntVar(&options.threads, "threads", 0, "Number of CPU threads to use (0 = auto)")
	flag.StringVar(&options.webHost, "web-host", "127.0.0.1", "Web API server host")
	flag.IntVar(&options.webPort, "web-port", 35248, "Web API server port")
	flag.IntVar(&options.logLevel, "log-level", 3, "Detail level: 1=Error, 2=Warn, 3=Info, 4=Debug")
	flag.StringVar(&options.logFile, "log-file", "", "Log file output path")

	flag.Usage = func() {
		fmt.Printf("%s v%s\n", Name, Version)
		fmt.Println("Usage: cronotopia [options]")
		fmt.Println("\nOptions:")
		flag.PrintDefaults()
	}
	flag.Parse()

	if err := initLogger(options.logLevel, options.logFile); err != nil {
		log.Fatal(err)
	}

	if len(options.dbPath) == 0 {
		options.dbPath = stringSlice{"cronotopia.db"}
	}
	primaryDB := options.dbPath[0]

	if options.compress && options.decompress {
		fmt.Fprintln(os.Stderr, "Error: cannot specify both -decompress and -compress")
		os.Exit(1)
	}

	if options.compress {
		if strings.HasSuffix(primaryDB, ".zst") {
			fmt.Fprintf(os.Stderr, "Error: database %q already ends in .zst\n", primaryDB)
			os.Exit(1)
		}
		dst := primaryDB + ".zst"
		if err := vfs.CompressDB(primaryDB, dst, numWorkers()); err != nil {
			fmt.Fprintf(os.Stderr, "Compress error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if options.decompress {
		if !strings.HasSuffix(primaryDB, ".zst") {
			fmt.Fprintf(os.Stderr, "Error: cannot decompress %q (expected .zst suffix)\n", primaryDB)
			os.Exit(1)
		}
		dst := strings.TrimSuffix(primaryDB, ".zst")
		if err := vfs.DecompressDB(primaryDB, dst); err != nil {
			fmt.Fprintf(os.Stderr, "Decompress error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	readOnly := !options.aiSync && !options.aiAnnSync &&
		options.merge == "" &&
		options.corpusImport == "" &&
		options.wikipediaImport == "" &&
		options.wikidataImport == "" &&
		options.wikiliteImport == "" &&
		options.ggufImport == "" &&
		options.pmtilesImport == "" &&
		options.mediaImport == "" &&
		options.etopoImport == ""

	handler, err := vfs.OpenDatabase(options.dbPath, readOnly)
	if err != nil {
		log.Fatalf("Failed to initialize database: %v", err)
	}
	defer handler.Close()

	withConn := func(fn func(conn *sqlite.Conn) error) error {
		conn := handler.Pool.Get(context.Background())
		if conn == nil {
			return fmt.Errorf("database pool busy")
		}
		defer handler.Pool.Put(conn)
		return fn(conn)
	}

	if options.merge != "" {
		if len(options.dbPath) > 1 {
			log.Fatalf("Merge error: -merge cannot be used with multiple -db paths")
		}
		err := withConn(func(conn *sqlite.Conn) error {
			return vfs.MergeDB(conn, options.merge)
		})
		if err != nil {
			log.Fatalf("Merge error: %v", err)
		}
		slog.Info("Database merge completed successfully")
		return
	}

	if options.ggufImport != "" {
		if err := corpus.ImportGGUF(handler.Pool, options.ggufImport); err != nil {
			log.Fatalf("Model import error: %v", err)
		}
		slog.Info("Model imported into database")
		return
	}

	if options.corpusImport != "" {
		if err := corpus.ImportCorpus(handler.Pool, options.corpusImport); err != nil {
			log.Fatalf("Corpus import error: %v", err)
		}
		slog.Info("Corpus import completed successfully")
		return
	}

	if options.wikipediaImport != "" {
		if err := corpus.ImportWikipedia(handler.Pool, options.wikipediaImport); err != nil {
			log.Fatalf("Wikipedia import error: %v", err)
		}
		slog.Info("Wikipedia import completed successfully")
		return
	}

	if options.wikiliteImport != "" {
		if err := corpus.ImportWikilite(handler.Pool, options.wikiliteImport); err != nil {
			log.Fatalf("Wikilite import error: %v", err)
		}
		slog.Info("Wikilite import completed successfully")
		return
	}

	if options.pmtilesImport != "" {
		err := withConn(func(conn *sqlite.Conn) error {
			return atlas.ImportPMTiles(conn, options.pmtilesImport, options.zoom)
		})
		if err != nil {
			log.Fatalf("PMTiles import error: %v", err)
		}
		slog.Info("PMTiles import completed successfully")
		return
	}

	if options.etopoImport != "" {
		err := withConn(func(conn *sqlite.Conn) error {
			return atlas.ImportETOPO(conn, options.etopoImport, options.zoom, options.arc, numWorkers())
		})
		if err != nil {
			log.Fatalf("ETOPO import error: %v", err)
		}
		slog.Info("ETOPO import completed successfully")
		return
	}

	if options.wikidataImport != "" {
		err := withConn(func(conn *sqlite.Conn) error {
			return acta.ImportWikidata(conn, options.wikidataImport, numWorkers())
		})
		if err != nil {
			log.Fatalf("Wikidata import error: %v", err)
		}
		slog.Info("Wikidata import completed successfully")
		return
	}

	if options.mediaImport != "" {
		err := withConn(func(conn *sqlite.Conn) error {
			return media.Import(conn, options.mediaImport)
		})
		if err != nil {
			log.Fatalf("Media import error: %v", err)
		}
		slog.Info("Media import completed successfully")
		return
	}

	if options.dbShell {
		_ = withConn(func(conn *sqlite.Conn) error {
			shell.Run(conn)
			return nil
		})
		return
	}

	explicitFlags := make(map[string]bool)
	flag.Visit(func(f *flag.Flag) {
		explicitFlags[f.Name] = true
	})

	_ = withConn(func(conn *sqlite.Conn) error {
		if !explicitFlags["ai-ann-size"] {
			if v := vfs.GetSetting(conn, "annSize"); v != "" {
				if n, err := strconv.Atoi(v); err == nil && n > 0 {
					options.aiAnnSize = n
				}
			}
		}
		if !explicitFlags["ai-model-prefix-save"] {
			if v := vfs.GetSetting(conn, "modelPrefixSave"); v != "" {
				options.aiModelPrefixSave = v
			}
		}
		if !explicitFlags["ai-model-prefix-search"] {
			if v := vfs.GetSetting(conn, "modelPrefixSearch"); v != "" {
				options.aiModelPrefixSearch = v
			}
		}
		if !explicitFlags["ai-model"] {
			if v := vfs.GetSetting(conn, "model"); v != "" {
				options.aiModel = v
			}
		}
		return nil
	})

	corpusCfg := corpus.Config{
		Model:             options.aiModel,
		ModelPrefixSave:   options.aiModelPrefixSave,
		ModelPrefixSearch: options.aiModelPrefixSearch,
		Ann:               options.aiAnn,
		AnnSize:           options.aiAnnSize,
		Api:               options.aiApi,
		ApiKey:            options.aiApiKey,
		ApiUrl:            options.aiApiUrl,
		Cache:             options.aiCache,
		Threads:           numWorkers(),
	}

	aiEngine := corpus.NewEngine(corpusCfg)
	initErr := withConn(func(conn *sqlite.Conn) error {
		return aiEngine.Init(conn)
	})
	if initErr != nil {
		slog.Warn("AI initialization warning", "error", initErr)
		aiEngine = nil
	}

	if options.aiSync {
		if aiEngine == nil {
			log.Fatalf("AI engine failed to initialize: %v", initErr)
		}
		if err := aiEngine.ProcessEmbeddings(handler.Pool); err != nil {
			log.Fatalf("Embeddings processing error: %v", err)
		}
		slog.Info("AI sync completed successfully")
		return
	}

	if options.aiAnnSync {
		if aiEngine == nil {
			log.Fatalf("AI engine failed to initialize: %v", initErr)
		}
		if err := aiEngine.SyncANN(handler.Pool); err != nil {
			log.Fatalf("ANN sync error: %v", err)
		}
		slog.Info("ANN sync completed successfully")
		return
	}

	server := web.NewServer(handler.Pool, aiEngine, Name, Version)
	if err := server.Start(options.webHost, options.webPort); err != nil {
		log.Fatalf("Server error: %v", err)
	}
}
