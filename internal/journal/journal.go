// Package journal sets up logging for programs that run under systemd.
package journal

import (
	"log/slog"
	"os"
)

// SetDefaultLogger logs to stdout without a timestamp: the journal adds its own.
func SetDefaultLogger() {
	options := &slog.HandlerOptions{ReplaceAttr: dropTime}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, options)))
}

func dropTime(groups []string, attr slog.Attr) slog.Attr {
	if len(groups) == 0 && attr.Key == slog.TimeKey {
		return slog.Attr{}
	}
	return attr
}
