package main

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"sync"

	"github.com/godbus/dbus/v5"
)

const (
	logindService   = "org.freedesktop.login1"
	logindPath      = dbus.ObjectPath("/org/freedesktop/login1")
	logindManager   = "org.freedesktop.login1.Manager"
	prepareForSleep = "PrepareForSleep"
)

type logind struct {
	bus *dbus.Conn
}

func connectLogind() (*logind, error) {
	bus, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, err
	}
	return &logind{bus: bus}, nil
}

// suspend asks logind to suspend; polkit lets only this service do so.
func (l *logind) suspend(ctx context.Context) error {
	manager := l.bus.Object(logindService, logindPath)
	const interactive = false
	return manager.CallWithContext(ctx, logindManager+".Suspend", 0, interactive).Err
}

// sleepSignals follows logind's sleep and resume announcements. It holds a delay lock, so
// logind waits up to InhibitDelayMaxSec (5 s by default) after announcing a sleep until
// the lock is released: time to turn the TV off.
func (l *logind) sleepSignals() (sleepSignals, error) {
	err := l.bus.AddMatchSignal(
		dbus.WithMatchObjectPath(logindPath),
		dbus.WithMatchInterface(logindManager),
		dbus.WithMatchMember(prepareForSleep),
	)
	if err != nil {
		return sleepSignals{}, err
	}
	signals := make(chan *dbus.Signal, 8)
	l.bus.Signal(signals)
	resumed := make(chan struct{}, 1)
	sleeping := make(chan func(), 1)
	go l.forwardSleepSignals(signals, resumed, sleeping)
	return sleepSignals{resumed: resumed, sleeping: sleeping}, nil
}

func (l *logind) forwardSleepSignals(signals <-chan *dbus.Signal, resumed chan<- struct{}, sleeping chan<- func()) {
	releaseDelay := l.takeDelayLock()
	for signal := range signals {
		if signal.Name != logindManager+"."+prepareForSleep || len(signal.Body) != 1 {
			continue
		}
		goingToSleep, ok := signal.Body[0].(bool)
		if !ok {
			continue
		}
		if goingToSleep {
			slog.Info("HTPC is going to sleep")
			select {
			case sleeping <- releaseDelay:
			default: // an earlier sleep is still being handled
				releaseDelay()
			}
			continue
		}
		slog.Info("HTPC resumed from sleep")
		releaseDelay = l.takeDelayLock()
		select {
		case resumed <- struct{}{}:
		default: // a resume is already queued
		}
	}
	// Without the bus we would miss every resume; a restart by systemd reconnects.
	slog.Error("lost the D-Bus connection to logind: exiting for a restart")
	os.Exit(1)
}

// takeDelayLock takes a logind delay lock on sleep and returns the function that releases it.
// Without the lock the HTPC still sleeps; the TV just may not be turned off in time.
func (l *logind) takeDelayLock() func() {
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	var fd dbus.UnixFD
	call := l.bus.Object(logindService, logindPath).CallWithContext(ctx, logindManager+".Inhibit", 0,
		"sleep", "tv-off-sleep", "Turning the TV off", "delay")
	if err := call.Store(&fd); err != nil {
		slog.Error("taking the sleep delay lock failed: the TV may stay on when the HTPC sleeps", "err", err)
		return func() {}
	}
	// The lock lasts until this file is closed.
	lock := os.NewFile(uintptr(fd), "logind sleep delay lock")
	var once sync.Once
	return func() {
		once.Do(func() {
			if err := lock.Close(); err != nil {
				slog.Error("releasing the sleep delay lock failed", "err", err)
			}
		})
	}
}

// sleepBlockers lists who holds a sleep lock that refuses suspend, for the log.
func (l *logind) sleepBlockers() string {
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	var inhibitors []struct {
		What, Who, Why, Mode string
		UID, PID             uint32
	}
	call := l.bus.Object(logindService, logindPath).CallWithContext(ctx, logindManager+".ListInhibitors", 0)
	if err := call.Store(&inhibitors); err != nil {
		return "unknown: " + err.Error()
	}
	var blockers []string
	for _, inhibitor := range inhibitors {
		blocksSleep := strings.Contains(inhibitor.What, "sleep") && inhibitor.Mode != "delay"
		if blocksSleep {
			blockers = append(blockers, inhibitor.Who+" ("+inhibitor.Why+")")
		}
	}
	if len(blockers) == 0 {
		return "none"
	}
	return strings.Join(blockers, ", ")
}
