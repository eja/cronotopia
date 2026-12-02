package test

import (
	"testing"

	"cronotopia/acta"
	"cronotopia/corpus"

	"zombiezen.com/go/sqlite"
)

func TestJulianDayAndFormatting(t *testing.T) {
	if got := acta.DateToJulianDay(2000, 1, 1); got != 2451545 {
		t.Fatalf("expected J2000 = 2451545, got %d", got)
	}
	if got := acta.FormatDateTime(-44, 3, 15); got != "-0044-03-15" {
		t.Fatalf("unexpected FormatDateTime: %q", got)
	}
	if got := acta.FormatDateTime(1914, 0, 0); got != "1914" {
		t.Fatalf("unexpected FormatDateTime year-only: %q", got)
	}

	minJD, maxJD := acta.GetJulianDayBounds(2024, 2, 0)
	if maxJD-minJD+1 != 29 {
		t.Fatalf("expected 29 days in leap Feb 2024, got %d", maxJD-minJD+1)
	}
}

func TestActaSpatiotemporalSearches(t *testing.T) {
	pool, _ := openTestPool(t)
	withTestConn(t, pool, func(conn *sqlite.Conn) {
		seedFullDatabase(t, conn)

		// Space-only search near Rome
		evSpace, err := acta.SearchEvents(conn, acta.SearchParams{
			Lat: 41.90, Lon: 12.50, RadiusKm: 20, HasSpace: true, Limit: 10,
		})
		if err != nil {
			t.Fatalf("SearchEvents(space): %v", err)
		}
		if len(evSpace) != 2 {
			t.Fatalf("expected 2 events near Rome, got %d", len(evSpace))
		}

		// Time-only search (-44-03-15)
		evTime, err := acta.SearchEvents(conn, acta.SearchParams{
			Year: -44, Month: 3, Day: 15, HasTime: true, Limit: 10,
		})
		if err != nil {
			t.Fatalf("SearchEvents(time): %v", err)
		}
		if len(evTime) != 1 || evTime[0].ID != 1048 {
			t.Fatalf("expected Julius Caesar (1048), got %+v", evTime)
		}

		// Range before -300 -> Rome (-753) and Alexandria (-331)
		evBefore, err := acta.SearchEvents(conn, acta.SearchParams{
			Year: -300, Range: -1, HasTime: true, Limit: 10,
		})
		if err != nil {
			t.Fatalf("SearchEvents(before): %v", err)
		}
		if len(evBefore) != 2 {
			t.Fatalf("expected 2 events before -300, got %d", len(evBefore))
		}

		// Space + time combined near Alexandria
		evBoth, err := acta.SearchEvents(conn, acta.SearchParams{
			Lat: 31.2, Lon: 29.9, RadiusKm: 20, Year: -331, HasSpace: true, HasTime: true, Limit: 10,
		})
		if err != nil {
			t.Fatalf("SearchEvents(space+time): %v", err)
		}
		if len(evBoth) != 1 || evBoth[0].ID != 801 {
			t.Fatalf("expected Alexandria (801), got %+v", evBoth)
		}

		// Entity label search
		ents, err := acta.SearchEntityLabels(conn, "Caesar", 10)
		if err != nil {
			t.Fatalf("SearchEntityLabels: %v", err)
		}
		if len(ents) != 1 || ents[0].EntityID != 1048 {
			t.Fatalf("expected Caesar entity match, got %+v", ents)
		}

		// Hybrid search without AI engine (entity + lexical RRF)
		hyb, err := acta.SearchHybrid(conn, (*corpus.Engine)(nil), "Rome", 10)
		if err != nil {
			t.Fatalf("SearchHybrid: %v", err)
		}
		if len(hyb) == 0 || hyb[0].EntityID != 8467 || hyb[0].Type != "H" {
			t.Fatalf("expected top hybrid hit for Rome (H), got %+v", hyb)
		}

		// Article hydration with entity metadata & media
		art, err := acta.GetArticleByEntity(conn, 1048)
		if err != nil {
			t.Fatalf("GetArticleByEntity: %v", err)
		}
		if art.ID != 101 || len(art.Sections) != 1 || len(art.Media) != 1 {
			t.Fatalf("unexpected article payload: %+v", art)
		}
	})
}
