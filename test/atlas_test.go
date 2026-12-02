package test

import (
	"math"
	"testing"

	"cronotopia/atlas"

	"zombiezen.com/go/sqlite"
)

func TestAtlasMathAndCoords(t *testing.T) {
	// Rome to Alexandria ~2,000 km
	d := atlas.HaversineDistance(41.8902, 12.4922, 31.2001, 29.9187)
	if d < 1800 || d > 2100 {
		t.Fatalf("unexpected Haversine distance: %v", d)
	}

	minLat, maxLat, minLon, maxLon := atlas.BoundingBox(41.8902, 12.4922, 50)
	if !(minLat < 41.8902 && maxLat > 41.8902 && minLon < 12.4922 && maxLon > 12.4922) {
		t.Fatalf("invalid bounding box: %v %v %v %v", minLat, maxLat, minLon, maxLon)
	}

	tx, ty := atlas.LatLonToTile(0, 0, 2)
	if tx != 2 || ty != 2 {
		t.Fatalf("expected tile (2,2) at zoom 2 for (0,0), got (%d,%d)", tx, ty)
	}

	pt := atlas.TileXYToLatLon(0, 0, 0, 2048, 2048, 4096)
	if math.Abs(pt[0]) > 1e-6 || math.Abs(pt[1]) > 1e-6 {
		t.Fatalf("expected center (0,0), got %v", pt)
	}
}

func TestMVTDecodeAndTileExtraction(t *testing.T) {
	raw := buildSampleMVT(42, "places", "city", "Null Island")
	feats, err := atlas.DecodeMVT(raw, 0, 0, 0)
	if err != nil {
		t.Fatalf("DecodeMVT: %v", err)
	}
	if len(feats) != 1 || feats[0].RawID != 42 || feats[0].Layer != "places" || feats[0].Type != "Point" {
		t.Fatalf("unexpected decoded MVT feature: %+v", feats)
	}
	if feats[0].Properties["name"] != "Null Island" {
		t.Fatalf("unexpected properties: %+v", feats[0].Properties)
	}

	pool, _ := openTestPool(t)
	withTestConn(t, pool, func(conn *sqlite.Conn) {
		seedFullDatabase(t, conn)

		centroids, err := atlas.ExtractTileCentroids(conn, "main", 0, 0, 1000, 0)
		if err != nil {
			t.Fatalf("ExtractTileCentroids: %v", err)
		}
		if len(centroids) != 1 || centroids[0].ID != "42:places:city" {
			t.Fatalf("unexpected centroids: %+v", centroids)
		}

		feat, err := atlas.ExtractFeatureByID(conn, "main", "42", -1, -1, 1, 1, 0)
		if err != nil || feat == nil || feat.RawID != 42 {
			t.Fatalf("ExtractFeatureByID failed: feat=%+v err=%v", feat, err)
		}

		elev, err := atlas.GetElevationTileData(conn, "main", 0, 0, 0)
		if err != nil || len(elev) == 0 {
			t.Fatalf("GetElevationTileData failed: len=%d err=%v", len(elev), err)
		}
	})
}
