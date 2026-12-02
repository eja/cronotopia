package test

import (
	"math"
	"strings"
	"testing"

	"cronotopia/corpus"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

func TestCorpusHelpers(t *testing.T) {
	if got := corpus.SanitizeQuery(`hello "world"`); got != `"hello" """world"""` {
		t.Fatalf("unexpected SanitizeQuery: %q", got)
	}
	if got := corpus.Snippet("abcdef", 3); got != "abc..." {
		t.Fatalf("unexpected Snippet: %q", got)
	}
	if got := corpus.NormalizeBM25(-10); got <= 0 || got >= 100 {
		t.Fatalf("unexpected NormalizeBM25: %v", got)
	}

	in := []float32{1.5, -2.25, 0.0}
	out := corpus.BytesToFloat32(corpus.Float32ToBytes(in))
	for i := range in {
		if math.Abs(float64(in[i]-out[i])) > 1e-6 {
			t.Fatalf("Float32 round-trip mismatch at %d: %v vs %v", i, in[i], out[i])
		}
	}
}

func TestCorpusLexicalAndVectorANN(t *testing.T) {
	mockAPI := startMockEmbeddingServer(t)

	// 1. Full vector + ANN build test
	pool, _ := openTestPool(t)
	withTestConn(t, pool, func(conn *sqlite.Conn) {
		seedFullDatabase(t, conn)

		matches, err := corpus.SearchLexical(conn, "Rubicon", 10)
		if err != nil {
			t.Fatalf("SearchLexical: %v", err)
		}
		if len(matches) != 1 || matches[0].ArticleID != 101 {
			t.Fatalf("expected Julius Caesar article (101), got %+v", matches)
		}
	})

	eng := corpus.NewEngine(corpus.Config{
		Api:     true,
		ApiUrl:  mockAPI.URL,
		Model:   "mock",
		Ann:     true,
		AnnSize: 8,
		Threads: 2,
	})

	if err := eng.ProcessEmbeddings(pool); err != nil {
		t.Fatalf("ProcessEmbeddings: %v", err)
	}

	withTestConn(t, pool, func(conn *sqlite.Conn) {
		if !eng.HasVectors(conn) || !eng.HasANN(conn) {
			t.Fatal("expected vectors and ANN index to be populated")
		}

		sem, err := corpus.SearchVectors(conn, eng, "Rome", 5)
		if err != nil {
			t.Fatalf("SearchVectors: %v", err)
		}
		if len(sem) == 0 || sem[0].ArticleID != 100 {
			t.Fatalf("expected Rome (100) as top semantic match, got %+v", sem)
		}
	})

	// 2. Incremental SyncANN-only test (empty vectors table)
	pool2, _ := openTestPool(t)
	withTestConn(t, pool2, func(conn *sqlite.Conn) {
		if err := corpus.InitSchema(conn); err != nil {
			t.Fatal(err)
		}
		err := corpus.ImportCorpusReader(conn, strings.NewReader(
			`{"id":1,"entity_id":8467,"title":"Rome","sections":[{"id":1,"title":"Intro","content":"Rome in Italy."}]}`,
		))
		if err != nil {
			t.Fatal(err)
		}
	})

	if err := eng.SyncANN(pool2); err != nil {
		t.Fatalf("SyncANN bootstrap: %v", err)
	}

	withTestConn(t, pool2, func(conn *sqlite.Conn) {
		err := sqlitex.Execute(conn, `INSERT INTO articles (id, entity_id, title) VALUES (2, 1048, 'Julius Caesar')`, nil)
		if err != nil {
			t.Fatal(err)
		}
		err = sqlitex.Execute(conn, `INSERT INTO sections (id, article_id, title, content) VALUES (2, 2, 'Rubicon', 'Caesar crossed the Rubicon.')`, nil)
		if err != nil {
			t.Fatal(err)
		}
	})

	if err := eng.SyncANN(pool2); err != nil {
		t.Fatalf("SyncANN incremental: %v", err)
	}

	withTestConn(t, pool2, func(conn *sqlite.Conn) {
		if eng.HasVectors(conn) {
			t.Fatal("expected vectors table to remain empty after SyncANN")
		}
		if !eng.HasANN(conn) {
			t.Fatal("expected ANN index after SyncANN")
		}
		sem, err := corpus.SearchVectors(conn, eng, "Rubicon", 5)
		if err != nil {
			t.Fatalf("SearchVectors after SyncANN: %v", err)
		}
		if len(sem) == 0 || sem[0].SectionID != 2 {
			t.Fatalf("expected section 2 from incremental ANN, got %+v", sem)
		}
	})
}
