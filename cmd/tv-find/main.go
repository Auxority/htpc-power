// Command tv-find finds the LG webOS TVs on the local network and prints the settings
// that htpc-power needs for each, as lines for /etc/htpc-power.env:
//
//	tv-find | sudo tee /etc/htpc-power.env
//
// The TV must be on: in standby it does not answer.
package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	ssdpAddress  = "239.255.255.250:1900"
	webOSService = "urn:lge-com:service:webos-second-screen:1"
	tvPort       = "3001"
	searchTime   = 3 * time.Second
	dialTimeout  = 5 * time.Second
	arpTablePath = "/proc/net/arp"
	// ATF_COM in the kernel's ARP flags: the entry has a MAC address.
	arpComplete = 0x2
)

var searchRequest = "M-SEARCH * HTTP/1.1\r\n" +
	"HOST: " + ssdpAddress + "\r\n" +
	"MAN: \"ssdp:discover\"\r\n" +
	"MX: 2\r\n" +
	"ST: " + webOSService + "\r\n\r\n"

type tv struct {
	ip, mac, certSHA256 string
}

func (t tv) settings() string {
	return fmt.Sprintf("TV_IP=%s\nTV_MAC=%s\nTV_CERT_SHA256=%s\n", t.ip, t.mac, t.certSHA256)
}

func main() {
	ips, err := searchTVs()
	if err != nil {
		fmt.Fprintln(os.Stderr, "searching for TVs failed:", err)
		os.Exit(1)
	}
	if len(ips) == 0 {
		fmt.Fprintln(os.Stderr, "no LG webOS TV answered: turn the TV on and try again")
		os.Exit(1)
	}
	printed := 0
	for _, ip := range ips {
		found, err := describe(ip)
		if err != nil {
			fmt.Fprintf(os.Stderr, "TV at %s: %v\n", ip, err)
			continue
		}
		if printed > 0 {
			fmt.Println()
		}
		fmt.Print(found.settings())
		printed++
	}
	if printed < len(ips) {
		os.Exit(1)
	}
}

// searchTVs sends an SSDP search for webOS TVs and returns the addresses that answer.
func searchTVs() ([]string, error) {
	conn, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	target, err := net.ResolveUDPAddr("udp4", ssdpAddress)
	if err != nil {
		return nil, err
	}
	// Twice: SSDP runs over UDP, and one lost packet is enough to miss the TV.
	for range 2 {
		if _, err := conn.WriteTo([]byte(searchRequest), target); err != nil {
			return nil, err
		}
	}
	if err := conn.SetReadDeadline(time.Now().Add(searchTime)); err != nil {
		return nil, err
	}

	seen := map[string]bool{}
	var ips []string
	packet := make([]byte, 2048)
	for {
		n, from, err := conn.ReadFrom(packet)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return ips, nil
		}
		if err != nil {
			return nil, err
		}
		ip := from.(*net.UDPAddr).IP.String()
		if isWebOSResponse(packet[:n]) && !seen[ip] {
			seen[ip] = true
			ips = append(ips, ip)
		}
	}
}

func isWebOSResponse(packet []byte) bool {
	response, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(packet)), nil)
	if err != nil {
		return false
	}
	return response.StatusCode == http.StatusOK && response.Header.Get("ST") == webOSService
}

func describe(ip string) (tv, error) {
	certSHA256, err := certificateSHA256(net.JoinHostPort(ip, tvPort))
	if err != nil {
		return tv{}, fmt.Errorf("reading its certificate: %w", err)
	}
	// The TLS connection above put the TV in the ARP table.
	arpTable, err := os.Open(arpTablePath)
	if err != nil {
		return tv{}, err
	}
	defer arpTable.Close()
	mac, err := macFromARPTable(arpTable, ip)
	if err != nil {
		return tv{}, err
	}
	return tv{ip: ip, mac: mac, certSHA256: certSHA256}, nil
}

// certificateSHA256 returns the SHA-256 of the certificate that address serves.
func certificateSHA256(address string) (string, error) {
	dialer := &net.Dialer{Timeout: dialTimeout}
	// Not verified: this reads the certificate to pin it. The user still confirms the
	// pairing on the TV itself before tv-off-sleep gets access.
	conn, err := tls.DialWithDialer(dialer, "tcp", address, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		return "", err
	}
	defer conn.Close()
	certificates := conn.ConnectionState().PeerCertificates
	if len(certificates) == 0 {
		return "", errors.New("no certificate sent")
	}
	sum := sha256.Sum256(certificates[0].Raw)
	return hex.EncodeToString(sum[:]), nil
}

// macFromARPTable reads /proc/net/arp and returns the MAC address of ip.
func macFromARPTable(table io.Reader, ip string) (string, error) {
	scanner := bufio.NewScanner(table)
	scanner.Scan() // the header line
	for scanner.Scan() {
		// IP address, HW type, Flags, HW address, Mask, Device
		fields := strings.Fields(scanner.Text())
		if len(fields) < 4 || fields[0] != ip {
			continue
		}
		flags, err := strconv.ParseUint(fields[2], 0, 32)
		if err != nil || flags&arpComplete == 0 {
			continue
		}
		return fields[3], nil
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("no MAC address for %s in %s", ip, arpTablePath)
}
