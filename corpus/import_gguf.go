// Copyright (C) by Ubaldo Porcheddu <ubaldo@eja.it>

package corpus

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

func ImportGGUF(pool *sqlitex.Pool, filePath string) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()

	conn := pool.Get(context.Background())
	if conn == nil {
		return fmt.Errorf("database busy")
	}
	defer pool.Put(conn)

	return ImportGGUFReader(conn, f)
}

func ImportGGUFReader(conn *sqlite.Conn, r ReadSeekReaderAt) error {
	parser, err := NewGGUFParser(r)
	if err != nil {
		return fmt.Errorf("failed to parse GGUF: %w", err)
	}

	if err := InitSchema(conn); err != nil {
		return err
	}
	if err := ClearModel(conn); err != nil {
		return err
	}

	metaJSON, err := json.Marshal(parser.Metadata)
	if err != nil {
		return fmt.Errorf("failed to serialize metadata: %w", err)
	}
	_ = sqlitex.Execute(conn, "INSERT OR REPLACE INTO settings (key, value) VALUES ('ai_metadata', ?)", &sqlitex.ExecOptions{
		Args: []any{string(metaJSON)},
	})

	arch, _ := parser.Metadata["general.architecture"].(string)
	if arch == "" {
		arch = "qwen2"
	}
	_ = sqlitex.Execute(conn, "INSERT OR REPLACE INTO settings (key, value) VALUES ('ai_arch', ?)", &sqlitex.ExecOptions{
		Args: []any{arch},
	})

	var embDim uint64
	if v, ok := parser.Metadata[arch+".embedding_length"]; ok {
		embDim = toUint64(v)
	}
	if embDim > 0 {
		_ = sqlitex.Execute(conn, "INSERT OR REPLACE INTO settings (key, value) VALUES ('ai_dims', ?)", &sqlitex.ExecOptions{
			Args: []any{strconv.FormatUint(embDim, 10)},
		})
	}

	var numLayers uint64
	if v, ok := parser.Metadata[arch+".block_count"]; ok {
		numLayers = toUint64(v)
	}
	if numLayers > 0 {
		_ = sqlitex.Execute(conn, "INSERT OR REPLACE INTO settings (key, value) VALUES ('ai_layers', ?)", &sqlitex.ExecOptions{
			Args: []any{strconv.FormatUint(numLayers, 10)},
		})
	}

	endTx, err := sqlitex.ImmediateTransaction(conn)
	if err != nil {
		return err
	}
	defer endTx(&err)

	totalTensors := len(parser.Tensors)
	slog.Debug("GGUF importing tensors into database", "count", totalTensors)

	idx := 0
	nextMilestone := 10
	for _, ti := range parser.Tensors {
		idx++

		if ti.Name == "output.weight" {
			slog.Debug("GGUF skipping unused generative tensor", "name", ti.Name)
			continue
		}

		layer := parseLayerIndex(ti.Name)
		sizeBytes, err := tensorSizeBytes(ti.Type, ti.Dimensions)
		if err != nil {
			return fmt.Errorf("tensor %s: %w", ti.Name, err)
		}

		data := make([]byte, sizeBytes)
		offset := parser.DataStart + int64(ti.Offset)
		if _, err := r.ReadAt(data, offset); err != nil {
			return fmt.Errorf("error reading tensor %s: %w", ti.Name, err)
		}

		dimStrs := make([]string, len(ti.Dimensions))
		for i, d := range ti.Dimensions {
			dimStrs[i] = strconv.FormatUint(d, 10)
		}

		tensorRecord := ModelTensor{
			Layer: layer,
			Name:  ti.Name,
			DType: int(ti.Type),
			Dims:  strings.Join(dimStrs, ","),
			Data:  data,
		}

		if err := SaveTensor(conn, tensorRecord); err != nil {
			return fmt.Errorf("error writing tensor %s: %w", ti.Name, err)
		}

		if totalTensors > 0 {
			pct := idx * 100 / totalTensors
			if pct >= nextMilestone && nextMilestone <= 100 {
				slog.Debug("GGUF tensor import progress", "pct", nextMilestone)
				nextMilestone = (pct/10)*10 + 10
			}
		}
	}
	return nil
}
