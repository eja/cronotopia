# Cronotopia

An offline-first spatio-temporal database engine, media server, and interactive 3D map visualization platform written in Go.

Cronotopia indexes historical entities from Wikidata, full-text encyclopedic articles from Wikipedia, literature, and interactive musical scores, alongside vector map tiles and global digital elevation models. It includes a pure Go neural inference engine for vector embeddings. All records, full-text indices, geospatial R*Trees, vector embeddings, ANN index clusters, GGUF model weights, vector tiles, elevation rasters, and media objects can reside in a single monolithic SQLite database or across modular, attached databases.

## Overview

Cronotopia is engineered to query historical events, encyclopedic knowledge, literature, musical scores, and geographic data without internet access or external runtime dependencies. It combines historical entity extraction, full-text article search, digital media delivery, 3D terrain elevation, and an integrated vector tile server into a unified binary.

The system includes a pure Go execution engine for quantized embedding models, enabling semantic and hybrid search locally on CPU without external libraries. In addition to a responsive web interface and REST API, Cronotopia implements a Model Context Protocol (MCP) server for deep integration with AI tools and autonomous agents.

## Architecture

Cronotopia is structured around four orthogonal domain packages, a virtual file system layer, and an HTTP/API layer:

*   **`acta`:** The 4D Spatiotemporal Knowledge Graph. Ingests Wikidata dumps, manages entities, computes Julian day calendar mathematics, builds geospatial R\*Tree indices, and executes space-time event queries.
*   **`atlas`:** Cartographic substrate. Manages vector map tiles (PMTiles), raster elevation heightmaps (NOAA ETOPO DEM), MVT Protocol Buffer parsing, and geometric calculations (Haversine distance, bounding boxes, tile coordinates).
*   **`corpus`:** Encyclopedic text and semantic search. Manages Wikipedia articles, custom text corpora, structured sections, SQLite FTS5 full-text indices, GGUF model ingestion, native transformer inference (Qwen3), vector embeddings, Approximate Nearest Neighbor (ANN) clustering, and Reciprocal Rank Fusion (RRF) hybrid search.
*   **`media`:** Primary document archives. Stores and streams paginated books and interactive musical scores (MusicXML) with HTTP byte-range request support.
*   **`vfs`:** Transparent, zero-extraction, random-access virtual file system for seekable compressed Zstandard (`.zst`) SQLite files.
*   **`web`:** Standalone web presentation and API layer. Embeds frontend assets (MapLibre GL, alphaTab, fonts), dynamically detects database capabilities, adapts UI layouts accordingly (including mapless mode), provides REST endpoints, and exposes the Model Context Protocol (MCP) server.
*   **`cmd`:** Minimal command-line interface entrypoint.

## Key Features

*   **100% Offline & Zero-Dependency:** Operates without network access once databases are populated. Self-contained Go binary with embedded web assets.
*   **Flexible Storage Architecture (Monolithic or Modular):**
    *   **Single-File Operation:** All tables (entities, articles, sections, vectors, GGUF tensors, map tiles, elevation rasters, media) can live in a single `.db` file.
    *   **Modular Storage (`--db`):** Attach specialized read-only satellite databases (`.db` or `.zst`) at startup using repeatable or comma-separated `--db` flags. The first path serves as the primary database, while subsequent database schemas (`map`, `elevation`, `media`, `corpus`) are **automatically detected** from their table signatures.
    *   **Transparent Zstandard (`.zst`) Compression:** Zero-extraction, random-access querying directly from seekable compressed (`.zst`) files for the primary database or any attached database.
*   **Media Delivery & Visualization:**
    *   **Books & Texts:** Integrated paginated reader supporting chunked retrieval of long texts.
    *   **Interactive Musical Scores:** Native playback and notation rendering of MusicXML scores via [alphaTab](https://alphatab.net/) with an embedded SoundFont synthesizer.
    *   **HTTP Range Requests:** The media API supports `Range: bytes=` headers for efficient streaming and offset-based access.
*   **Data Ingestion Pipelines:**
    *   **Wikidata:** Parallel streaming ingestion of large Wikidata JSON dumps extracting temporal events, coordinates, and entity links.
    *   **Wikipedia:** Ingestion of Wikipedia Enterprise HTML dumps into structured sections and articles indexed with SQLite FTS5.
    *   **Corpus:** Append-only ingestion of pre-structured JSON Lines files (`.jsonl`, `.gz`, `.bz2`) into articles and sections with incremental FTS5 indexing and automatic 100M ID namespace segregation.
    *   **PMTiles:** Ingestion of vector map tiles up to configurable zoom levels.
    *   **NOAA ETOPO:** Ingestion of ETOPO GeoTIFF elevation rasters into Terrarium-encoded PNG elevation tiles for 3D terrain and dynamic contour generation.
    *   **Media:** Ingestion of external media databases (books, scores).
    *   **GGUF Models:** Direct extraction and ingestion of quantized transformer weights into SQLite BLOBs.
    *   **Wikilite:** One-step import from pre-indexed [Wikilite](https://github.com/eja/wikilite) databases.
*   **Embedded AI & Hybrid Search:**
    *   Native pure-Go transformer inference on CPU for query embeddings at search time.
    *   Low-RAM layer-by-layer reading directly from SQLite BLOBs or full memory caching.
    *   Approximate Nearest Neighbor (ANN) index clustering with Matryoshka Representation Learning (MRL) dimension reduction.
    *   Lightweight incremental ANN synchronization (`--ai-ann-sync`) to index new passages without writing heavy full-dimensional vectors.
    *   Hybrid retrieval combining entity labels, BM25 full-text scoring, vector cosine distance, and spatio-temporal filters via Reciprocal Rank Fusion (RRF).
    *   Optional external HTTP embedding API integration.
*   **Spatio-Temporal Indexing:** SQLite R\*Trees for geographic bounding-box queries, Haversine distance ranking, and Julian day calendar conversions supporting astronomical years (exact, before, after).
*   **Vector Tile Server & 3D Web Map:**
    *   Serves vector tiles and Terrarium elevation tiles.
    *   Embedded MapLibre GL frontend with 3D terrain, hillshading, contours, cluster spiderfication, and layer toggles (3D elevation, contours, buildings, roads, labels).
    *   Direct extraction of vector feature geometries, centroids, and bounding boxes via map APIs and MCP tools.
    *   Graceful fallback to a full-width reading and search interface when map tiles are omitted.
*   **Interactive Database Shell:** Built-in interactive SQLite terminal.
*   **Model Context Protocol (MCP):** Native `/mcp` endpoint dynamically exposing historical, semantic, media, math, and vector map tools over JSON-RPC 2.0 (POST) and Server-Sent Events (GET) based on active database capabilities.

## Installation

### 1. Download Pre-compiled Binaries
Pre-compiled standalone binaries for Linux, macOS, and Windows are available on the [Releases](https://github.com/eja/cronotopia/releases/latest) page.

### 2. Download Preprocessed Datasets
Download prebuilt databases containing historical entities, Wikipedia articles, embeddings, media, and vector tiles from [Hugging Face](https://huggingface.co/datasets/eja/cronotopia).

### 3. Building from Source

Requires Go 1.22+:

```bash
git clone https://github.com/eja/cronotopia.git
cd cronotopia
make
```

The compiled binary will be placed at `./build/cronotopia`.

## Usage

Cronotopia operates in one of five modes:
1.  **Import Mode:** Triggered by any `--import-*` flag (e.g., `--import-corpus`, `--import-wikipedia`). Runs the ingestion pipeline and exits.
2.  **Compression Mode:** Triggered by `--compress` or `--decompress`. Converts databases to/from seekable Zstandard format and exits.
3.  **AI Sync Mode:** Triggered by `--ai-sync` (full vectors and complete ANN clustering) or `--ai-ann-sync` (incremental ANN-only sync without storing full vectors), then exits.
4.  **Interactive Shell Mode:** Triggered by `--db-shell`. Launches an interactive SQLite terminal.
5.  **Server Mode:** Default mode. Initializes the AI engine and starts the web interface, tile server, media server, REST API, and MCP endpoint.

---

### 1. Data Ingestion

#### Import Pre-structured Corpus (JSONL)
```bash
# Supports uncompressed .jsonl, .gz, or .bz2 compressed files
./build/cronotopia --db cronotopia.db --import-corpus ./my-corpus.jsonl.gz
```

#### Import Wikidata Dump
```bash
./build/cronotopia --db cronotopia.db --import-wikidata ./wikidata-latest-all.json.gz --threads 8
```

#### Import Map Tiles (PMTiles)
```bash
./build/cronotopia --db cronotopia.db --import-pmtiles ./planet.pmtiles --zoom 12
```

#### Import ETOPO Elevation Data
```bash
./build/cronotopia --db cronotopia.db --import-etopo ./ETOPO_2022_v1_30s_N90W180_surface.tif --zoom 7 --arc 30
```

#### Import Wikipedia HTML Dump
```bash
./build/cronotopia --db cronotopia.db --import-wikipedia ./enwiki-enterprise-html.tar.gz
```

#### Import Media (Books, Scores)
```bash
./build/cronotopia --db cronotopia.db --import-media ./media.db
```

#### Import a GGUF Embedding Model
```bash
./build/cronotopia --db cronotopia.db --import-gguf ./qwen3-embedding-0.6b-q8_0.gguf
```

#### Import a Wikilite Database
```bash
./build/cronotopia --db cronotopia.db --import-wikilite ./wikilite-en.db
```

---

### 2. Database Compression (`.zst`)

Cronotopia supports transparent, zero-extraction reading from seekable Zstandard compressed databases:

```bash
# Compress cronotopia.db -> cronotopia.db.zst
./build/cronotopia --db cronotopia.db --compress

# Decompress cronotopia.db.zst -> cronotopia.db
./build/cronotopia --db cronotopia.db.zst --decompress
```

> **Note:** Compressed databases (`.zst`) are strictly read-only. Data ingestion, `--ai-sync`, and `--ai-ann-sync` require an uncompressed database.

---

### 3. Embedding Synchronization (`--ai-sync`, `--ai-ann-sync`)

To generate embeddings and compute the ANN index for imported sections:

```bash
# Full sync: Generate full vectors in the database and build complete ANN clusters
./build/cronotopia --db cronotopia.db --ai-sync --ai-ann

# Incremental ANN sync: Process newly imported sections directly into ANN clusters
# (skips storing heavy 1024-dim vectors in the database, saving disk space)
./build/cronotopia --db cronotopia.db --ai-ann-sync

# Using an accelerated external OpenAI-compatible embedding API (highly recommended for large datasets)
./build/cronotopia --db cronotopia.db --ai-ann-sync \
  --ai-api --ai-api-url "http://localhost:9931/v1/embeddings" \
  --ai-model "Qwen3-Embedding-0.6B-Q8_0"
```

---

### 4. Interactive SQLite Shell

Inspect the database and all attached modular schemas using the embedded SQLite shell:

```bash
./build/cronotopia --db cronotopia.db --db-shell
```

---

### 5. Running the Server

#### Monolithic Database
```bash
# Standard SQLite file
./build/cronotopia --db cronotopia.db --web-host 127.0.0.1 --web-port 35248

# Direct read-only execution on compressed database
./build/cronotopia --db cronotopia.db.zst --web-host 127.0.0.1 --web-port 35248
```

#### Modular Attached Databases (`--db`)
You can keep databases separated and attach multiple modular datasets simultaneously using repeatable `--db` flags. The first path is primary; all additional databases have their schemas automatically detected from their contents:

```bash
./build/cronotopia \
  --db cronotopia.db.zst \
  --db /data/map-zoom9.db.zst \
  --db /data/elevation-arc30-zoom7.db.zst \
  --db /data/corpus-italian-ann64.db.zst \
  --db /data/media.db.zst \
  --web-host 0.0.0.0 --web-port 35248
```

Or using comma-separated paths:
```bash
./build/cronotopia --db cronotopia.db.zst,map.db.zst,elevation.db.zst,media.db.zst
```

The web UI will be available at `http://localhost:35248`.

---

## Command-Line Options

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--db` | `cronotopia.db` | SQLite database path (repeatable or comma-separated, `.db` or `.zst`). First path is primary; subsequent databases are attached as modular schemas (`map`, `elevation`, `media`, `corpus`). |
| `--db-shell` | `false` | Start interactive SQLite shell. |
| `--compress` | `false` | Compress primary database (`--db`) to seekable Zstandard (`.zst`). |
| `--decompress` | `false` | Decompress primary database (`--db`) from seekable Zstandard (`.zst`). |
| `--threads` | `0` | Number of worker threads (0 = number of CPU cores). |
| `--zoom` | `12` | Max zoom level for PMTiles/ETOPO import. |
| `--arc` | `30` | Elevation arc size in seconds used by ETOPO import. |
| `--web-host` | `127.0.0.1` | Web and API server listen host. |
| `--web-port` | `35248` | Web and API server listen port. |
| `--import-corpus` | `""` | Append pre-structured corpus from JSON Lines file (`.jsonl`, `.gz`, `.bz2`). |
| `--import-wikidata` | `""` | Path or URL to Wikidata dump (`.json`, `.gz`, `.bz2`). |
| `--import-wikipedia` | `""` | Path or URL to Wikipedia Enterprise HTML dump (`.tar.gz`). |
| `--import-wikilite` | `""` | Path to pre-indexed Wikilite SQLite database. |
| `--import-pmtiles` | `""` | Path or HTTP URL to a PMTiles file. |
| `--import-etopo` | `""` | Path to NOAA ETOPO GeoTIFF raster. |
| `--import-media` | `""` | Path to media SQLite database to import. |
| `--import-gguf` | `""` | Path to a GGUF model file. |
| `--ai-sync` | `false` | Generate vector embeddings and ANN index, then exit. |
| `--ai-ann-sync` | `false` | Generate ANN index only for missing sections (skips storing full vectors). |
| `--ai-ann` | `true` | Generate ANN clustered index during embedding sync. |
| `--ai-ann-size` | `64` | MRL Matryoshka dimension for ANN clustering. |
| `--ai-cache` | `true` | Cache GGUF model weights in memory instead of reading per-layer. |
| `--ai-api` | `false` | Use external HTTP API for embeddings. |
| `--ai-api-url` | `http://localhost:9931/v1/embeddings` | Embeddings API endpoint URL. |
| `--ai-api-key` | `""` | API key for external embedding provider. |
| `--ai-model` | `Qwen3-Embedding-0.6B-Q8_0` | Model identifier string. |
| `--ai-model-prefix-search`| `Instruct: Given a web search query, retrieve relevant passages that answer the query\nQuery: ` | Prefix for query embeddings. |
| `--ai-model-prefix-save`  | `""` | Prefix for stored passage embeddings. |
| `--log-level` | `3` | Detail level: `0`=Off, `1`=Error, `2`=Warn, `3`=Info, `4`=Debug. |
| `--log-file` | `""` | Write application log output to a file. |

> **Note:** When `--ai-model`, `--ai-ann-size`, `--ai-model-prefix-save`, or `--ai-model-prefix-search` are not explicitly set on the command line, Cronotopia automatically falls back to matching values stored in the database `settings` table (such as those imported from Wikilite).

---

## REST API Reference

### Server Settings & Capabilities: `GET /api/settings`

Returns detected database capabilities, active search modes, and map configuration (when vector map tiles are present). Used by the frontend and clients to adapt features dynamically.

```bash
curl "http://localhost:35248/api/settings"
```

**Response Example:**
```json
{
  "capabilities": {
    "acta": true,
    "lexical": true,
    "semantic": true,
    "map": true,
    "elevation": true,
    "media": true
  },
  "modes": ["hybrid", "entity", "lexical", "semantic", "media"],
  "map": {
    "min_zoom": 0,
    "max_zoom": 14,
    "center_lng": 12.4922,
    "center_lat": 41.8902,
    "zoom": 4
  }
}
```

---

### Search & Article Retrieval: `/api/search`, `/api/article`

A unified handler services `/api/search` and `/api/article`. When given article or entity identifiers (`id`, `article_id`, or `entity_id`), it returns full article sections enriched with entity metadata (`latitude`, `longitude`, `year`, `date_begin`, `date_end`, and associated `media` when available). When given query text, coordinates, or time parameters, it performs multi-signal search.

#### Search Query Parameters:

| Parameter | Type | Description |
| :--- | :--- | :--- |
| `query` | string | Text search query. |
| `mode` | string | Search mode: `hybrid` (default: RRF blend of active knowledge sources), `entity` (title/label FTS), `lexical` (section BM25), `semantic` (vector similarity), or `media` (title/author match). |
| `latitude` | float | Center latitude for geographic restriction. |
| `longitude` | float | Center longitude for geographic restriction. |
| `radius` | float | Search radius in kilometers (default: `100.0`). |
| `year` | int | Astronomical year (e.g. `-44` for 44 BCE). |
| `month` | int | Month filter (1–12). |
| `day` | int | Day filter (1–31). |
| `range` | string/int | Date range: `0` (exact), `-1`, `lt`, `lte`, `<` (before), `1`, `gt`, `gte`, `>` (after). |
| `limit` | int | Maximum results to return (default: `10`). |

**Result Object `type` Codes:**
*   `E`: Pure temporal/spatial event match (from Wikidata).
*   `T`: Entity title/label match.
*   `L`: Lexical full-text match in article body (BM25).
*   `S`: Semantic embedding match.
*   `H`: Hybrid multi-signal match (RRF fusion).
*   `M`: Media match (books, musical scores).

Search result objects also include `section_id` (when matched to a section), `code_label`, `date_begin`, `date_end`, `times`, `places`, and `media` where applicable.

**Search Examples:**
```bash
# Search events around Alexandria in 48 BCE
curl "http://localhost:35248/api/search?latitude=31.2001&longitude=29.9187&radius=50&year=-48"

# Hybrid text and geographic search
curl "http://localhost:35248/api/search?query=Archimedes&latitude=37.0755&longitude=15.2866"

# Search media archives for titles or authors
curl "http://localhost:35248/api/search?query=Bach&mode=media"
```

#### Article Retrieval Parameters:
*   `id`: Wikipedia article ID or Wikidata QID integer (e.g. `8467` for Q8467).
*   `article_id`: Specifically filter by Wikipedia article ID.
*   `entity_id`: Specifically filter by Wikidata QID integer.

```bash
curl "http://localhost:35248/api/article?id=8467"
curl "http://localhost:35248/api/article?article_id=10524"
```

---

### Section Retrieval: `GET /api/sections`, `GET /api/section`

Retrieve an article's section list or a single section's full content without fetching the entire article.

**Query Parameters:**
*   `GET /api/sections?id={article_id}`: Returns an array of section metadata (`id`, `title`) for the specified Wikipedia `article_id`.
*   `GET /api/section?id={section_id}`: Returns a single section object (`id`, `title`, `content`) by its `section_id`.

**Examples:**
```bash
# List all sections for article ID 10524
curl "http://localhost:35248/api/sections?id=10524"

# Fetch a single section by section ID
curl "http://localhost:35248/api/section?id=42001"
```

---

### Media Streaming: `GET /api/media`

Streams books or sheet music by media ID, supporting HTTP Range requests for fast pagination and media scrubbing.

**Query Parameters:**
*   `id`: Media row ID (required).
*   `offset`: Starting byte offset (optional).
*   `length`: Number of bytes to read (optional).

**Headers Supported:**
*   `Range: bytes={start}-{end}`
*   Returns `Accept-Ranges: bytes` and `Content-Range: bytes {start}-{end}/{total}`.

**Example:**
```bash
# Fetch the first 50,000 bytes of a book
curl -i "http://localhost:35248/api/media?id=42&offset=0&length=50000"
```

---

### Map Metadata, Tiles & Feature Extraction

#### 1. Map Configuration & Capabilities: `GET /api/settings`
Default map center coordinates, bounds, and zoom levels are retrieved via the settings endpoint:
```bash
curl "http://localhost:35248/api/settings"
```

#### 2. Vector Tile: `GET /tiles/{z}/{x}/{y}.pbf`
Serves vector tiles directly from the `tiles` schema. Returns Protocol Buffers (`application/x-protobuf`, with `Content-Encoding: gzip` when compressed).
```bash
curl "http://localhost:35248/tiles/14/8711/5684.pbf"
```

#### 3. Elevation Raster Tile: `GET /tiles/elevations/{z}/{x}/{y}.png`
Serves Terrarium-encoded PNG elevation tiles for 3D terrain rendering and dynamic client-side contour generation:
```bash
curl "http://localhost:35248/tiles/elevations/4/8/5.png"
```

#### 4. Vector Feature & Centroid Extraction: `GET /api/map`
Decodes MVT vector tiles around given coordinates to return feature centroids, bounding boxes, properties, and optional `height` and `elevation` / `elevation_arc` (from tile properties or interpolated from ETOPO elevation tiles), or retrieves a single feature's full geometry by ID.

**Query Parameters:**
*   `latitude` (float): Center latitude.
*   `longitude` (float): Center longitude.
*   `radius` (float): Search radius in meters (default: `1000.0`).
*   `zoom` (int): Tile zoom level to decode (default: map `max_zoom`).
*   `id` (string, optional): Feature ID to retrieve full geometry coordinates for a specific feature.

**Examples:**
```bash
# List feature centroids within 1,000m
curl "http://localhost:35248/api/map?latitude=41.8902&longitude=12.4922&radius=1000"

# Fetch full geometry for a specific feature ID
curl "http://localhost:35248/api/map?id=123456:buildings&latitude=41.8902&longitude=12.4922&radius=1000"
```

---

## Model Context Protocol (MCP)

Cronotopia exposes a standard Model Context Protocol endpoint at `/mcp` supporting both JSON-RPC 2.0 via HTTP POST and persistent Server-Sent Events via HTTP GET. Available tools are dynamically registered based on the capabilities of attached databases.

### Exposed MCP Tools

1.  **`search_events`** *(Enabled if Acta tables are present)*
    *   Find historical events around given coordinates, radius, and year.
    *   *Parameters:* `latitude` (number, required), `longitude` (number, required), `radius` (number, default: 50), `year` (int), `limit` (int, default: 20).
2.  **`search_knowledge`** *(Enabled if Search modes are available)*
    *   Perform lexical, entity label, semantic, hybrid, or media search over Wikipedia articles, Wikidata entities, and media archives.
    *   *Parameters:* `query` (string, required), `mode` (string: `"hybrid"`, `"entity"`, `"lexical"`, `"semantic"`, or `"media"` depending on active capabilities; defaults to the first active mode), `limit` (int, default: 10).
3.  **`get_article`** *(Enabled if Lexical or Semantic capabilities are active)*
    *   Retrieve full Wikipedia article sections by Wikipedia article ID or Wikidata QID integer.
    *   *Parameters:* `id` (int, optional), `article_id` (int, optional), `entity_id` (int, optional).
4.  **`get_section`** *(Enabled if Lexical or Semantic capabilities are active)*
    *   Retrieve a single article section by its section ID.
    *   *Parameters:* `id` (int, required).
5.  **`get_sections`** *(Enabled if Lexical or Semantic capabilities are active)*
    *   List all sections of an article by article ID.
    *   *Parameters:* `id` (int, required).
6.  **`search_media`** *(Enabled if Media tables are present)*
    *   Search media items (books, scores) by title or author.
    *   *Parameters:* `query` (string, required), `limit` (int, default: 20).
7.  **`get_media`** *(Enabled if Media tables are present)*
    *   Retrieve media content (e.g. book or score) by media ID with optional offset and length.
    *   *Parameters:* `id` (int, required), `offset` (int, optional), `length` (int, optional).
8.  **`get_map_config`** *(Enabled if Map tiles are present)*
    *   Retrieve default center coordinates and min/max available zoom levels.
    *   *Parameters:* None.
9.  **`get_map_centroids`** *(Enabled if Map tiles are present)*
    *   Retrieve centroids, bounding boxes, and metadata of vector map features (roads, buildings, water, places, POIs) within a radius.
    *   *Parameters:* `latitude` (number, required), `longitude` (number, required), `radius` (number, default: 1000), `zoom` (int), `limit` (int, default: 50).
10. **`get_map_feature`** *(Enabled if Map tiles are present)*
    *   Retrieve a specific map feature with its full geometry coordinates and properties by ID around a given location.
    *   *Parameters:* `id` (string, required), `latitude` (number, required), `longitude` (number, required), `radius` (number, default: 1000), `zoom` (int).
11. **`math_calc`** *(Always enabled)*
    *   Evaluate a basic math operation (`add`, `sub`, `mul`, `div`, `sqrt`, `exp`, `log`, `pow`, `abs`, `min`, `max`, `round`, `floor`, `ceil`, `sin`, `cos`, `tan`, `asin`, `acos`, `atan`, `atan2`).
    *   *Parameters:* `operation` (string, required), `a` (number, optional), `b` (number, optional).
12. **`distance`** *(Always enabled)*
    *   Compute the great-circle distance in kilometers between two points using the haversine formula.
    *   *Parameters:* `lat1` (number, required), `lon1` (number, required), `lat2` (number, required), `lon2` (number, required).

---

## Acknowledgments

*   **[Wikidata](https://www.wikidata.org/):** Source for historical entities, claims, coordinates, and dates.
*   **[Wikipedia](https://www.wikipedia.org/):** Source for encyclopedic text and article structure.
*   **[OpenStreetMap](https://www.openstreetmap.org/):** Geospatial data for vector basemap tiles.
*   **[NOAA ETOPO](https://www.ncei.noaa.gov/products/etopo-global-relief-model):** Global relief model for elevations and bathymetry.
*   **[alphaTab](https://alphatab.net/):** Cross-platform music notation and audio synthesis engine.
*   **[MapLibre GL](https://maplibre.org/):** Client-side vector map renderer and 3D terrain engine.
*   **[SQLite](https://www.sqlite.org/):** Embedded storage engine.
*   **[Qwen Team](https://github.com/QwenLM):** Base embedding model architecture.
