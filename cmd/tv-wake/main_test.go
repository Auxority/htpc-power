package main

import (
	"bytes"
	"testing"
)

func TestMagicPacketIsSixFFsThenMACSixteenTimes(t *testing.T) {
	mac, err := parseMAC("00:00:5e:00:53:01")
	if err != nil {
		t.Fatal(err)
	}

	packet := magicPacket(mac)

	if len(packet) != 6+16*6 {
		t.Fatalf("packet length %d, want %d", len(packet), 6+16*6)
	}
	if !bytes.Equal(packet[:6], bytes.Repeat([]byte{0xff}, 6)) {
		t.Errorf("header %x, want six ff bytes", packet[:6])
	}
	for i := range 16 {
		start := 6 + i*6
		if !bytes.Equal(packet[start:start+6], mac) {
			t.Errorf("repetition %d is %x, want %x", i, packet[start:start+6], []byte(mac))
		}
	}
}

func TestParseMACRejectsNonEthernetAddresses(t *testing.T) {
	for _, text := range []string{"", "not-a-mac", "00:00:5e:00:53:01:02:03"} {
		if _, err := parseMAC(text); err == nil {
			t.Errorf("parseMAC(%q) succeeded, want an error", text)
		}
	}
}
