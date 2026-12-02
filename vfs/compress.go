// Copyright (C) by Ubaldo Porcheddu <ubaldo@eja.it>

package vfs

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"runtime"
	"sync/atomic"
	"time"

	seekable "github.com/SaveTheRbtz/zstd-seekable-format-go/pkg"
	"github.com/klauspost/compress/zstd"
)

const seekableFrameSize = 64 * 1024

type decompressCountReader struct {
	r io.Reader
	n int64
}

func (c *decompressCountReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func CompressDB(srcPath, dstPath string, workers int) error {
	if srcPath == dstPath {
		return fmt.Errorf("source and destination paths must be different")
	}

	src, err := os.Open(srcPath)
	if err != nil {
		return fmt.Errorf("failed to open source: %w", err)
	}
	defer src.Close()

	srcStat, err := src.Stat()
	if err != nil {
		return fmt.Errorf("failed to stat source: %w", err)
	}

	dst, err := os.Create(dstPath)
	if err != nil {
		return fmt.Errorf("failed to create destination: %w", err)
	}
	defer dst.Close()

	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedBestCompression))
	if err != nil {
		return fmt.Errorf("failed to create zstd encoder: %w", err)
	}
	defer enc.Close()

	w, err := seekable.NewWriter(dst, enc)
	if err != nil {
		return fmt.Errorf("failed to create seekable writer: %w", err)
	}

	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}

	start := time.Now()
	slog.Debug("DB compression started", "src", srcPath, "srcSize", srcStat.Size(), "dst", dstPath, "workers", workers)

	var readBytes int64
	var nextMilestone int64 = 10

	frameSource := func() ([]byte, error) {
		buf := make([]byte, seekableFrameSize)
		n, rErr := io.ReadFull(src, buf)
		if n > 0 {
			cur := atomic.AddInt64(&readBytes, int64(n))
			if srcStat.Size() > 0 {
				pct := (cur * 100) / srcStat.Size()
				if pct >= nextMilestone && nextMilestone <= 100 {
					slog.Debug("DB compression progress", "pct", nextMilestone, "curMB", cur/(1024*1024), "totalMB", srcStat.Size()/(1024*1024))
					nextMilestone = (pct/10)*10 + 10
				}
			}
			return buf[:n], nil
		}
		if rErr == io.EOF || rErr == io.ErrUnexpectedEOF {
			return nil, nil
		}
		return nil, rErr
	}

	if err := w.WriteMany(context.Background(), frameSource, seekable.WithConcurrency(workers)); err != nil {
		return fmt.Errorf("compression error: %w", err)
	}

	if err := w.Close(); err != nil {
		return fmt.Errorf("failed to finalize seekable table: %w", err)
	}

	dstStat, err := dst.Stat()
	ratio := 0.0
	if srcStat.Size() > 0 && err == nil {
		ratio = float64(dstStat.Size()) / float64(srcStat.Size()) * 100.0
	}

	elapsed := time.Since(start)
	slog.Debug("DB compression completed", "src", srcPath, "dst", dstPath, "duration", elapsed.Round(time.Millisecond).String(), "srcSize", srcStat.Size(), "dstSize", dstStat.Size(), "ratio", math.Round(ratio*1000)/1000)

	return nil
}

func DecompressDB(srcPath, dstPath string) error {
	if srcPath == dstPath {
		return fmt.Errorf("source and destination paths must be different")
	}

	src, err := os.Open(srcPath)
	if err != nil {
		return fmt.Errorf("failed to open source: %w", err)
	}
	defer src.Close()

	srcStat, err := src.Stat()
	if err != nil {
		return fmt.Errorf("failed to stat source: %w", err)
	}

	dst, err := os.Create(dstPath)
	if err != nil {
		return fmt.Errorf("failed to create destination: %w", err)
	}
	defer dst.Close()

	cr := &decompressCountReader{r: src}
	dec, err := zstd.NewReader(cr)
	if err != nil {
		return fmt.Errorf("failed to create zstd reader: %w", err)
	}
	defer dec.Close()

	start := time.Now()
	slog.Debug("DB decompression started", "src", srcPath, "srcSize", srcStat.Size(), "dst", dstPath)

	buf := make([]byte, 1024*1024)
	var written int64
	nextMilestone := 10

	for {
		nr, rErr := dec.Read(buf)
		if nr > 0 {
			nw, wErr := dst.Write(buf[:nr])
			if wErr != nil {
				return fmt.Errorf("write error: %w", wErr)
			}
			written += int64(nw)

			if srcStat.Size() > 0 {
				pct := int(cr.n * 100 / srcStat.Size())
				if pct >= nextMilestone && nextMilestone <= 100 {
					slog.Debug("DB decompression progress", "pct", nextMilestone, "curMB", written/(1024*1024))
					nextMilestone = (pct/10)*10 + 10
				}
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			return fmt.Errorf("decompress error: %w", rErr)
		}
	}

	elapsed := time.Since(start)
	slog.Debug("DB decompression completed", "duration", elapsed.Round(time.Millisecond).String(), "size", written)
	return nil
}
