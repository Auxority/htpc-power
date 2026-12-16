// Command steam-busy holds off sleep while Steam downloads games or processes shaders.
//
// It holds a logind "block-weak" sleep lock while Steam is busy, so tv-off-sleep's suspend
// is refused until Steam is idle, while Steam's own Sleep still works.
package main

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"htpc-power/internal/journal"
)

const (
	procPath        = "/proc"
	steamClientComm = "steam"
	// /proc/<pid>/comm is cut to 15 characters: "fossilize_replay" shows as "fossilize_repla".
	shaderCommPrefix = "fossilize_repl"
	// Short, so a download that starts just before the TV turns off is seen in time.
	// One check costs about 3 ms of CPU.
	checkInterval = time.Second
)

var stateLine = regexp.MustCompile(`AppID (\d+) state changed : (.*)$`)

func main() {
	journal.SetDefaultLogger()
	inhibit, err := logindInhibitor()
	if err != nil {
		slog.Error("connecting to logind failed", "err", err)
		os.Exit(1)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		slog.Error("finding the home folder failed", "err", err)
		os.Exit(1)
	}
	logPath := filepath.Join(home, ".local/share/Steam/logs/content_log.txt")
	lock := &sleepLock{inhibit: inhibit}
	contentLog := &contentLog{path: logPath, appStates: map[string]string{}}
	lastReason := ""
	for {
		if err := contentLog.refresh(); err != nil {
			slog.Error("reading Steam content log failed", "err", err)
		}
		reason := busyReason(runningCommands(procPath), contentLog.downloadingApps())
		if reason != lastReason {
			slog.Info("Steam activity", "reason", orIdle(reason))
			lastReason = reason
		}
		lock.update(reason, time.Now())
		time.Sleep(checkInterval)
	}
}

func orIdle(reason string) string {
	if reason == "" {
		return "idle"
	}
	return reason
}

// contentLog follows Steam's content_log.txt and keeps the last logged state per app.
type contentLog struct {
	path      string
	file      os.FileInfo
	offset    int64
	appStates map[string]string
}

func (c *contentLog) refresh() error {
	info, err := os.Stat(c.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	rotated := c.file == nil || !os.SameFile(c.file, info) || info.Size() < c.offset
	if rotated {
		// A new file is the new truth: states from the old one could block sleep for hours.
		c.offset = 0
		clear(c.appStates)
	}
	c.file = info
	if info.Size() == c.offset {
		return nil
	}

	file, err := os.Open(c.path)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.Seek(c.offset, io.SeekStart); err != nil {
		return err
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return err
	}
	// Only complete lines: Steam may be halfway through writing the last one.
	lastNewline := bytes.LastIndexByte(data, '\n')
	if lastNewline < 0 {
		return nil
	}
	completeLines := data[:lastNewline+1]
	for line := range strings.Lines(string(completeLines)) {
		match := stateLine.FindStringSubmatch(strings.TrimRight(line, "\r\n"))
		if match != nil {
			c.appStates[match[1]] = match[2]
		}
	}
	c.offset += int64(len(completeLines))
	return nil
}

func (c *contentLog) downloadingApps() []string {
	var apps []string
	for app, state := range c.appStates {
		if strings.Contains(state, "Update Running") {
			apps = append(apps, app)
		}
	}
	slices.Sort(apps)
	return apps
}

func runningCommands(procDir string) []string {
	entries, err := os.ReadDir(procDir)
	if err != nil {
		slog.Error("listing processes failed", "err", err)
		return nil
	}
	var commands []string
	for _, entry := range entries {
		if !isPID(entry.Name()) {
			continue
		}
		comm, err := os.ReadFile(filepath.Join(procDir, entry.Name(), "comm"))
		if err != nil {
			continue // process exited while scanning
		}
		commands = append(commands, strings.TrimSpace(string(comm)))
	}
	return commands
}

func isPID(name string) bool {
	return name != "" && strings.Trim(name, "0123456789") == ""
}

func busyReason(commands []string, downloadingApps []string) string {
	var reasons []string
	processingShaders := slices.ContainsFunc(commands, func(command string) bool {
		return strings.HasPrefix(command, shaderCommPrefix)
	})
	if processingShaders {
		reasons = append(reasons, "processing shaders")
	}
	// Without a running client, "Update Running" is a leftover from a crash, not a download.
	steamRunning := slices.Contains(commands, steamClientComm)
	if steamRunning && len(downloadingApps) > 0 {
		reasons = append(reasons, "downloading app "+strings.Join(downloadingApps, ", "))
	}
	return strings.Join(reasons, "; ")
}
