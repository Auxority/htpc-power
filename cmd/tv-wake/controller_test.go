package main

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"
)

// Codes as the GuliKit sent them on the HTPC (2026-12-16); Home is KEY_MENU (keyMenu).
const (
	evMsc    = 4
	btnSouth = 304
	btnEast  = 305
	pressed  = 1
	released = 0
)

func TestHomePressWakesTheTV(t *testing.T) {
	stream := events(
		event{evMsc, 4, 589825}, event{evKey, btnSouth, pressed},
		event{evMsc, 4, 589825}, event{evKey, btnSouth, released},
		event{evMsc, 4, 65669}, event{evKey, keyMenu, pressed},
		event{evMsc, 4, 65669}, event{evKey, keyMenu, released},
	)
	presses := 0

	err := watchHomeButton(stream, func() { presses++ })

	if err != nil {
		t.Fatalf("watch ended with %v, want a quiet end when the controller is gone", err)
	}
	if presses != 1 {
		t.Errorf("Home presses = %d, want 1", presses)
	}
}

func TestOtherButtonsDoNotWakeTheTV(t *testing.T) {
	stream := events(
		event{evKey, btnSouth, pressed}, event{evKey, btnSouth, released},
		event{evKey, btnEast, pressed}, event{evKey, btnEast, released},
		event{evKey, keyMenu, 2}, // autorepeat, not a new press
	)
	presses := 0

	watchHomeButton(stream, func() { presses++ })

	if presses != 0 {
		t.Errorf("Home presses = %d, want 0", presses)
	}
}

func TestTheTVIsWokenAtMostOncePer30Seconds(t *testing.T) {
	limiter := &wakeLimiter{every: 30 * time.Second}
	start := time.Now()

	first := limiter.allow(start)
	soon := limiter.allow(start.Add(10 * time.Second))
	later := limiter.allow(start.Add(31 * time.Second))

	if !first || soon || !later {
		t.Errorf("allowed at 0 s, 10 s, 31 s = %v, %v, %v; want true, false, true", first, soon, later)
	}
}

type event struct {
	kind  uint16
	code  uint16
	value int32
}

// events encodes input_event structs as the kernel sends them on 64-bit Linux.
func events(list ...event) *bytes.Reader {
	var buf bytes.Buffer
	for _, e := range list {
		var timestamp [16]byte
		buf.Write(timestamp[:])
		binary.Write(&buf, binary.LittleEndian, e.kind)
		binary.Write(&buf, binary.LittleEndian, e.code)
		binary.Write(&buf, binary.LittleEndian, e.value)
	}
	return bytes.NewReader(buf.Bytes())
}
