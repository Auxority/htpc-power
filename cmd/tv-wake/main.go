// Command tv-wake turns on the LG TV with Wake-on-LAN.
//
// The TV needs its setting "Turn on via Wi-Fi" enabled.
package main

import (
	"bytes"
	"fmt"
	"log/slog"
	"net"
	"os"
	"time"

	"htpc-power/internal/journal"
)

const (
	wolPort  = 9
	attempts = 3
)

var broadcastAddresses = []string{"192.0.2.255", "255.255.255.255"}

func main() {
	journal.SetDefaultLogger()
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: tv-wake AA:BB:CC:DD:EE:FF")
		os.Exit(2)
	}
	mac, err := parseMAC(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if err := wake(mac); err != nil {
		slog.Error("wake failed", "err", err)
		os.Exit(1)
	}
}

func parseMAC(text string) (net.HardwareAddr, error) {
	mac, err := net.ParseMAC(text)
	if err != nil {
		return nil, err
	}
	if len(mac) != 6 {
		return nil, fmt.Errorf("%s is not a 6-byte MAC address", text)
	}
	return mac, nil
}

func magicPacket(mac net.HardwareAddr) []byte {
	header := bytes.Repeat([]byte{0xff}, 6)
	body := bytes.Repeat(mac, 16)
	return append(header, body...)
}

func wake(mac net.HardwareAddr) error {
	// Go sets SO_BROADCAST on IPv4 UDP sockets, so broadcast addresses work as is.
	conn, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return err
	}
	defer conn.Close()

	packet := magicPacket(mac)
	// Repeat: right after resume the Wi-Fi link can still be settling.
	for attempt := 1; attempt <= attempts; attempt++ {
		for _, address := range broadcastAddresses {
			target := &net.UDPAddr{IP: net.ParseIP(address), Port: wolPort}
			if _, err := conn.WriteTo(packet, target); err != nil {
				return fmt.Errorf("send to %s: %w", address, err)
			}
		}
		slog.Info("wake packet sent", "attempt", attempt, "of", attempts, "mac", mac.String())
		time.Sleep(time.Second)
	}
	return nil
}
