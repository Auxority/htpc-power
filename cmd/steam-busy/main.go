// Command steam-busy publishes whether Steam is downloading games or processing shaders.
//
// It writes the reason to /run/steam-busy/busy while Steam is busy and removes the file
// when Steam is idle; tv-off-sleep reads it and waits before sleeping. Not a logind block
// inhibitor: systemd refuses every sleep while one is held, including Steam's own Sleep,
// which then leaves Steam stuck on its suspend screen (2026-12-16).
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
	contentLogPath  = "/home/user/.local/share/Steam/logs/content_log.txt"
	statusPath      = "/run/steam-busy/busy"
	procPath        = "/proc"
	steamClientComm = "steam"
	// /proc/<pid>/comm is cut to 15 characters: "fossilize_replay" shows as "fossilize_repla".
	shaderCommPrefix = "fossilize_repl"
	pollInterval     = 15 * time.Second
	// A crashed download can leave "Update Running" as the last logged state; never wait forever.
	maxBusy = 4 * time.Hour
)

var stateLine = regexp.MustCompile(`AppID (\d+) state changed : (.*)$`)

func main() {
	journal.SetDefaultLogger()
	contentLog := &contentLog{path: contentLogPath, appStates: map[string]string{}}
	lastReason := ""
	var busySince time.Time
	capLogged := false
	for {
		if err := contentLog.refresh(); err != nil {
			slog.Error("reading Steam content log failed", "err", err)
		}
		reason := busyReason(runningCommands(procPath), contentLog.downloadingApps())
		if reason != lastReason {
			slog.Info("Steam activity", "reason", orIdle(reason))
			lastReason = reason
		}

		if reason == "" {
			busySince = time.Time{}
			capLogged = false
		} else if busySince.IsZero() {
			busySince = time.Now()
		}
		capped := !busySince.IsZero() && time.Since(busySince) > maxBusy
		if capped && !capLogged {
			slog.Info("busy for too long: no longer holding off sleep until Steam is idle once", "limit", maxBusy)
			capLogged = true
		}

		published := reason
		if capped {
			published = ""
		}
		if err := publish(statusPath, published); err != nil {
			slog.Error("publishing status failed", "err", err)
		}
		time.Sleep(pollInterval)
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
		c.offset = 0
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

// publish writes the reason, or removes the file when there is none.
func publish(path, reason string) error {
	if reason == "" {
		err := os.Remove(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, []byte(reason+"\n"), 0o644); err != nil {
		return err
	}
	// Rename is atomic: readers never see a half-written file.
	return os.Rename(temporary, path)
}
