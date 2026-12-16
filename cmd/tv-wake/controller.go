package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"syscall"
	"time"
)

const (
	evKey = 1
	// The Home button: Xbox-mode Bluetooth pads send KEY_MENU (HID "System Main Menu";
	// the GuliKit on the HTPC, 2026-12-16), others BTN_MODE or KEY_HOMEPAGE.
	keyMenu     = 139
	keyHomepage = 172
	btnMode     = 316
	keyPressed  = 1
	// One input_event on 64-bit Linux: 16-byte timestamp, type, code, value.
	inputEventSize = 24
	wakeEvery      = 30 * time.Second
)

// watchController turns the TV on when the controller connects and whenever its Home
// button is pressed, like a console. It returns when the controller disconnects.
func watchController(path string, mac net.HardwareAddr) error {
	device, err := os.Open(path)
	if err != nil {
		return err
	}
	defer device.Close()

	limiter := &wakeLimiter{every: wakeEvery}
	wakeTV := func(why string) {
		if !limiter.allow(time.Now()) {
			slog.Info("TV woken recently: not waking it again", "why", why)
			return
		}
		slog.Info("waking the TV", "why", why)
		if err := wake(mac); err != nil {
			slog.Error("waking the TV failed", "err", err)
		}
	}

	wakeTV("controller connected")
	err = watchHomeButton(device, func() { wakeTV("Home button pressed") })
	if err != nil {
		return err
	}
	slog.Info("controller disconnected")
	return nil
}

// watchHomeButton calls onHome for every Home press until the controller is gone.
func watchHomeButton(r io.Reader, onHome func()) error {
	var buf [inputEventSize]byte
	for {
		_, err := io.ReadFull(r, buf[:])
		if isDisconnect(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading the controller: %w", err)
		}
		kind := binary.LittleEndian.Uint16(buf[16:18])
		code := binary.LittleEndian.Uint16(buf[18:20])
		value := int32(binary.LittleEndian.Uint32(buf[20:24]))
		if kind == evKey && value == keyPressed && isHomeButton(code) {
			onHome()
		}
	}
}

func isHomeButton(code uint16) bool {
	return code == keyMenu || code == keyHomepage || code == btnMode
}

// isDisconnect: the kernel answers ENODEV once a Bluetooth controller is gone.
func isDisconnect(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, syscall.ENODEV)
}

// wakeLimiter keeps Home presses during play from sending a wake signal each time.
type wakeLimiter struct {
	every time.Duration
	last  time.Time
}

func (l *wakeLimiter) allow(now time.Time) bool {
	if !l.last.IsZero() && now.Sub(l.last) < l.every {
		return false
	}
	l.last = now
	return true
}
