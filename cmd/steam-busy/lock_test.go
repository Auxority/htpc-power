package main

import (
	"errors"
	"io"
	"testing"
	"time"
)

// fakeLogind hands out locks and records which are still held.
type fakeLogind struct {
	held []*fakeLock
	fail bool
}

type fakeLock struct {
	why    string
	closed bool
}

func (l *fakeLock) Close() error {
	l.closed = true
	return nil
}

func (f *fakeLogind) inhibit(why string) (io.Closer, error) {
	if f.fail {
		return nil, errors.New("logind unavailable")
	}
	lock := &fakeLock{why: why}
	f.held = append(f.held, lock)
	return lock, nil
}

func (f *fakeLogind) open() []string {
	var whys []string
	for _, lock := range f.held {
		if !lock.closed {
			whys = append(whys, lock.why)
		}
	}
	return whys
}

func TestBusySteamHoldsOneSleepLockWithTheReason(t *testing.T) {
	logind := &fakeLogind{}
	holder := &sleepLock{inhibit: logind.inhibit}
	now := time.Now()

	holder.update("downloading app 648800", now)

	if open := logind.open(); len(open) != 1 || open[0] != "Steam: downloading app 648800" {
		t.Fatalf("open locks %q, want one for the download", open)
	}
}

func TestNewReasonReplacesTheLockWithoutAGap(t *testing.T) {
	logind := &fakeLogind{}
	holder := &sleepLock{inhibit: logind.inhibit}
	now := time.Now()

	holder.update("downloading app 570", now)
	holder.update("processing shaders", now.Add(time.Second))

	if open := logind.open(); len(open) != 1 || open[0] != "Steam: processing shaders" {
		t.Fatalf("open locks %q, want only the shader one", open)
	}
	if first := logind.held[0]; !first.closed {
		t.Error("old lock still held")
	}
}

func TestIdleSteamReleasesTheLock(t *testing.T) {
	logind := &fakeLogind{}
	holder := &sleepLock{inhibit: logind.inhibit}
	now := time.Now()

	holder.update("downloading app 570", now)
	holder.update("", now.Add(time.Second))

	if open := logind.open(); len(open) != 0 {
		t.Fatalf("open locks %q after Steam went idle, want none", open)
	}
}

func TestLockIsReleasedAfterTheLongestWait(t *testing.T) {
	logind := &fakeLogind{}
	holder := &sleepLock{inhibit: logind.inhibit}
	start := time.Now()

	holder.update("downloading app 570", start)
	holder.update("downloading app 570", start.Add(maxBusy+time.Second))

	if open := logind.open(); len(open) != 0 {
		t.Fatalf("open locks %q after %v busy, want none", open, maxBusy)
	}

	holder.update("", start.Add(maxBusy+2*time.Second))
	holder.update("downloading app 570", start.Add(maxBusy+3*time.Second))
	if open := logind.open(); len(open) != 1 {
		t.Fatalf("open locks %q after Steam was idle once, want the lock back", open)
	}
}

func TestFailedLockIsRetriedOnTheNextCheck(t *testing.T) {
	logind := &fakeLogind{fail: true}
	holder := &sleepLock{inhibit: logind.inhibit}
	now := time.Now()

	holder.update("downloading app 570", now)
	logind.fail = false
	holder.update("downloading app 570", now.Add(time.Second))

	if open := logind.open(); len(open) != 1 {
		t.Fatalf("open locks %q, want the lock once logind answers", open)
	}
}
