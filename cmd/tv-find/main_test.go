package main

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWebOSResponseAcceptsAnLGSearchAnswer(t *testing.T) {
	packet := "HTTP/1.1 200 OK\r\n" +
		"CACHE-CONTROL: max-age=1800\r\n" +
		"ST: urn:lge-com:service:webos-second-screen:1\r\n" +
		"USN: uuid:1234::urn:lge-com:service:webos-second-screen:1\r\n\r\n"

	if !isWebOSResponse([]byte(packet)) {
		t.Error("LG webOS response not accepted")
	}
}

func TestWebOSResponseIgnoresOtherPackets(t *testing.T) {
	packets := []string{
		"HTTP/1.1 200 OK\r\nST: upnp:rootdevice\r\n\r\n",
		"M-SEARCH * HTTP/1.1\r\nST: urn:lge-com:service:webos-second-screen:1\r\n\r\n",
		"not http at all",
	}
	for _, packet := range packets {
		if isWebOSResponse([]byte(packet)) {
			t.Errorf("accepted %q", packet)
		}
	}
}

func TestMACFromARPTableFindsTheCompleteEntry(t *testing.T) {
	table := "IP address       HW type     Flags       HW address            Mask     Device\n" +
		"192.0.2.1        0x1         0x2         00:00:5e:00:53:aa     *        wlan0\n" +
		"192.0.2.10       0x1         0x2         00:00:5e:00:53:01     *        wlan0\n"

	mac, err := macFromARPTable(strings.NewReader(table), "192.0.2.10")

	if err != nil || mac != "00:00:5e:00:53:01" {
		t.Errorf("got %q, %v; want 00:00:5e:00:53:01", mac, err)
	}
}

func TestMACFromARPTableSkipsAnIncompleteEntry(t *testing.T) {
	table := "IP address       HW type     Flags       HW address            Mask     Device\n" +
		"192.0.2.10       0x1         0x0         00:00:00:00:00:00     *        wlan0\n"

	_, err := macFromARPTable(strings.NewReader(table), "192.0.2.10")

	if err == nil {
		t.Error("incomplete entry accepted")
	}
}

func TestCertificateSHA256MatchesTheServedCertificate(t *testing.T) {
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	want := sha256.Sum256(server.Certificate().Raw)

	got, err := certificateSHA256(server.Listener.Addr().String())

	if err != nil || got != hex.EncodeToString(want[:]) {
		t.Errorf("got %q, %v; want %x", got, err, want)
	}
}

func TestSettingsAreEnvFileLines(t *testing.T) {
	got := tv{ip: "192.0.2.10", mac: "00:00:5e:00:53:01", certSHA256: "ab12"}.settings()

	want := "TV_IP=192.0.2.10\nTV_MAC=00:00:5e:00:53:01\nTV_CERT_SHA256=ab12\n"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
