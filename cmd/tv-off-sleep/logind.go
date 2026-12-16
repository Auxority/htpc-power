package main

import (
	"context"
	"log/slog"
	"os"
	"strings"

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

// resumes returns a channel that receives a value after every resume from suspend.
func (l *logind) resumes() (<-chan struct{}, error) {
	err := l.bus.AddMatchSignal(
		dbus.WithMatchObjectPath(logindPath),
		dbus.WithMatchInterface(logindManager),
		dbus.WithMatchMember(prepareForSleep),
	)
	if err != nil {
		return nil, err
	}
	signals := make(chan *dbus.Signal, 8)
	l.bus.Signal(signals)
	resumed := make(chan struct{}, 1)
	go forwardResumes(signals, resumed)
	return resumed, nil
}

func forwardResumes(signals <-chan *dbus.Signal, resumed chan<- struct{}) {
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
			continue
		}
		slog.Info("HTPC resumed from sleep")
		select {
		case resumed <- struct{}{}:
		default: // a resume is already queued
		}
	}
	// Without the bus we would miss every resume; a restart by systemd reconnects.
	slog.Error("lost the D-Bus connection to logind: exiting for a restart")
	os.Exit(1)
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
