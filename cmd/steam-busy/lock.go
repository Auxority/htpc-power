package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/godbus/dbus/v5"
)

// A crashed download can leave "Update Running" as the last logged state; never hold off sleep forever.
const maxBusy = 4 * time.Hour

// sleepLock holds a logind sleep lock while Steam is busy.
type sleepLock struct {
	inhibit func(why string) (io.Closer, error)

	lock      io.Closer
	why       string
	busySince time.Time
	capped    bool
	failing   bool
}

// update takes, replaces or releases the lock to match what Steam is doing now.
func (s *sleepLock) update(reason string, now time.Time) {
	if reason == "" {
		s.busySince = time.Time{}
		s.capped = false
		s.release()
		return
	}
	if s.busySince.IsZero() {
		s.busySince = now
	}
	if s.capped {
		return
	}
	if now.Sub(s.busySince) > maxBusy {
		slog.Info("busy for too long: letting the HTPC sleep until Steam is idle once", "limit", maxBusy)
		s.capped = true
		s.release()
		return
	}

	why := "Steam: " + reason
	if s.lock != nil && s.why == why {
		return
	}
	// Take the new lock before releasing the old one, so sleep is never allowed in between.
	lock, err := s.inhibit(why)
	if err != nil {
		if !s.failing {
			slog.Error("taking the sleep lock failed: retrying every check", "err", err)
			s.failing = true
		}
		return
	}
	s.failing = false
	s.release()
	s.lock, s.why = lock, why
	slog.Info("holding off sleep", "why", why)
}

func (s *sleepLock) release() {
	if s.lock == nil {
		return
	}
	if err := s.lock.Close(); err != nil {
		slog.Error("releasing the sleep lock failed", "err", err)
	}
	slog.Info("sleep lock released", "was", s.why)
	s.lock, s.why = nil, ""
}

// logindInhibitor returns a function that takes a "block-weak" sleep lock from logind.
//
// block-weak, not block: it does not apply to the lock's own user, so Steam's Sleep (also
// the user) still works. A block lock refused Steam's Sleep and left Steam stuck on its
// suspend screen (2026-12-16); block-weak was tested on the HTPC the same day.
func logindInhibitor() (func(why string) (io.Closer, error), error) {
	bus, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, err
	}
	go exitWhenClosed(bus)
	manager := bus.Object("org.freedesktop.login1", "/org/freedesktop/login1")
	inhibit := func(why string) (io.Closer, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var fd dbus.UnixFD
		call := manager.CallWithContext(ctx, "org.freedesktop.login1.Manager.Inhibit", 0, "sleep", "steam-busy", why, "block-weak")
		if err := call.Store(&fd); err != nil {
			return nil, err
		}
		// The lock lasts until this file is closed, or until the process exits.
		return os.NewFile(uintptr(fd), "logind sleep lock"), nil
	}
	return inhibit, nil
}

// exitWhenClosed exits when the bus connection is lost: no new lock could be taken.
func exitWhenClosed(bus *dbus.Conn) {
	<-bus.Context().Done()
	slog.Error("lost the D-Bus connection to logind: exiting for a restart")
	os.Exit(1)
}
