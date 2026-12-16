package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestContentLogTracksLastStatePerApp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "content_log.txt")
	log := &contentLog{path: path, appStates: map[string]string{}}

	writeFile(t, path, "[2026-12-16 11:00:00] AppID 570 state changed : Update Required,\n"+
		"[2026-12-16 11:00:01] AppID 570 state changed : Update Running,Update Started,\n"+
		"[2026-12-16 11:00:02] AppID 730 state changed : Fully Installed,\n")
	refresh(t, log)
	if got := log.downloadingApps(); !slices.Equal(got, []string{"570"}) {
		t.Fatalf("downloading %v, want [570]", got)
	}

	appendFile(t, path, "[2026-12-16 11:30:00] AppID 570 state changed : Fully Installed,\n")
	refresh(t, log)
	if got := log.downloadingApps(); len(got) != 0 {
		t.Fatalf("downloading %v after the update finished, want none", got)
	}
}

func TestContentLogWaitsForTheEndOfAHalfWrittenLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "content_log.txt")
	log := &contentLog{path: path, appStates: map[string]string{}}

	writeFile(t, path, "[2026-12-16 11:00:01] AppID 570 state changed : Update Run")
	refresh(t, log)
	if got := log.downloadingApps(); len(got) != 0 {
		t.Fatalf("downloading %v from a half-written line, want none", got)
	}

	appendFile(t, path, "ning,Update Started,\n")
	refresh(t, log)
	if got := log.downloadingApps(); !slices.Equal(got, []string{"570"}) {
		t.Fatalf("downloading %v once the line is complete, want [570]", got)
	}
}

func TestContentLogRereadsARotatedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "content_log.txt")
	log := &contentLog{path: path, appStates: map[string]string{}}
	writeFile(t, path, "[2026-12-16 11:00:00] AppID 570 state changed : Fully Installed,\n"+
		"[2026-12-16 11:00:01] AppID 730 state changed : Fully Installed,\n")
	refresh(t, log)

	// Steam rotates by renaming; the new file is shorter than the old offset.
	if err := os.Rename(path, filepath.Join(dir, "content_log.previous.txt")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "[2026-12-16 12:00:00] AppID 570 state changed : Update Running,\n")
	refresh(t, log)

	if got := log.downloadingApps(); !slices.Equal(got, []string{"570"}) {
		t.Fatalf("downloading %v after rotation, want [570]", got)
	}
}

func TestRotatedLogForgetsDownloadsFromTheOldFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "content_log.txt")
	log := &contentLog{path: path, appStates: map[string]string{}}
	writeFile(t, path, "[2026-12-16 11:00:00] AppID 570 state changed : Update Running,\n"+
		"[2026-12-16 11:00:01] AppID 730 state changed : Fully Installed,\n")
	refresh(t, log)

	if err := os.Rename(path, filepath.Join(dir, "content_log.previous.txt")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "[2026-12-16 12:00:00] AppID 730 state changed : Fully Installed,\n")
	refresh(t, log)

	if got := log.downloadingApps(); len(got) != 0 {
		t.Fatalf("downloading %v from the old file, want none", got)
	}
}

func TestBusyReason(t *testing.T) {
	tests := []struct {
		name        string
		commands    []string
		downloading []string
		want        string
	}{
		{"idle", []string{"steam", "bash"}, nil, ""},
		{"shaders", []string{"steam", "fossilize_repla"}, nil, "processing shaders"},
		{"download", []string{"steam"}, []string{"570"}, "downloading app 570"},
		{"both", []string{"steam", "fossilize_repla"}, []string{"570", "730"}, "processing shaders; downloading app 570, 730"},
		{"download left over from a crashed client", []string{"bash"}, []string{"570"}, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := busyReason(test.commands, test.downloading); got != test.want {
				t.Errorf("busyReason = %q, want %q", got, test.want)
			}
		})
	}
}

func TestRunningCommandsReadsCommOfEveryProcess(t *testing.T) {
	proc := t.TempDir()
	writeFile(t, filepath.Join(proc, "1", "comm"), "systemd\n")
	writeFile(t, filepath.Join(proc, "4242", "comm"), "fossilize_repla\n")
	writeFile(t, filepath.Join(proc, "self", "comm"), "not-a-pid\n")

	got := runningCommands(proc)

	slices.Sort(got)
	if want := []string{"fossilize_repla", "systemd"}; !slices.Equal(got, want) {
		t.Errorf("runningCommands = %v, want %v", got, want)
	}
}

func refresh(t *testing.T, log *contentLog) {
	t.Helper()
	if err := log.refresh(); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func appendFile(t *testing.T, path, content string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString(content); err != nil {
		t.Fatal(err)
	}
}
