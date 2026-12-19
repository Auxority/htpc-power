package main

import (
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestLogindSignalsAreReadAsSleepAndShutdownEvents(t *testing.T) {
	cases := []struct {
		name   string
		signal *dbus.Signal
		want   logindEvent
	}{
		{"sleep", logindSignal(prepareForSleep, true), sleepAnnounced},
		{"resume", logindSignal(prepareForSleep, false), resumeAnnounced},
		{"shutdown", logindSignal(prepareForShutdown, true), shutdownAnnounced},
		{"shutdown cancelled", logindSignal(prepareForShutdown, false), shutdownCancelled},
		{"other signal", logindSignal("SessionNew", true), otherSignal},
		{"body not a bool", &dbus.Signal{Name: logindManager + "." + prepareForSleep, Body: []any{"yes"}}, otherSignal},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := readLogindSignal(c.signal); got != c.want {
				t.Errorf("readLogindSignal = %d, want %d", got, c.want)
			}
		})
	}
}

func logindSignal(member string, starting bool) *dbus.Signal {
	return &dbus.Signal{Name: logindManager + "." + member, Body: []any{starting}}
}
