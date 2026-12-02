// Copyright (C) by Ubaldo Porcheddu <ubaldo@eja.it>

package main

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
)

func initLogger(level int, logFile string) error {
	var w io.Writer = io.Discard
	if level > 0 {
		w = os.Stderr
		if logFile != "" {
			f, err := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
			if err != nil {
				return fmt.Errorf("failed to open log file: %w", err)
			}
			w = f
		}
	}

	logLevel := slog.Level(8 - (level-1)*4)
	slog.SetDefault(slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level:     logLevel,
		AddSource: logLevel <= slog.LevelDebug,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.SourceKey {
				if s, ok := a.Value.Any().(*slog.Source); ok {
					p := s.Function
					if i := strings.IndexAny(p, "(["); i != -1 {
						p = p[:i]
					}
					if i := strings.LastIndex(p, "/"); i != -1 {
						if d := strings.IndexByte(p[i:], '.'); d != -1 {
							p = p[:i+d]
						}
					} else if d := strings.IndexByte(p, '.'); d != -1 {
						p = p[:d]
					}
					return slog.String("pkg", p)
				}
			}
			return a
		},
	})))

	return nil
}
