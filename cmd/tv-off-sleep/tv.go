package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const (
	powerStateURI = "ssap://com.webos.service.tvpower/power/getPowerState"
	turnOffURI    = "ssap://system/turnOff"
	turnOffID     = "turnOff"
)

// LG's signed test manifest, which every webOS remote library sends. The top-level
// permissions ask to read the power state and to turn the TV off.
//
//go:embed manifest.json
var manifest []byte

// message is one SSAP message, the JSON protocol of the webOS TV.
type message struct {
	ID      string          `json:"id,omitempty"`
	Type    string          `json:"type"`
	URI     string          `json:"uri,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   string          `json:"error,omitempty"`
}

type registerPayload struct {
	ClientKey   string          `json:"client-key,omitempty"`
	PairingType string          `json:"pairingType"`
	Manifest    json.RawMessage `json:"manifest"`
}

// newTVClient returns an HTTP client that only trusts the TV's own certificate.
//
// The TV presents LG's firmware certificate, which no CA vouches for and which does
// not name the TV's IP address; pinning it is the only meaningful check.
func newTVClient(certSHA256 []byte) *http.Client {
	tlsConfig := &tls.Config{
		InsecureSkipVerify: true, // replaced by the pin check below
		VerifyConnection: func(state tls.ConnectionState) error {
			return checkPinnedCertificate(state, certSHA256)
		},
	}
	return &http.Client{Transport: &http.Transport{TLSClientConfig: tlsConfig}}
}

func checkPinnedCertificate(state tls.ConnectionState, certSHA256 []byte) error {
	if len(state.PeerCertificates) == 0 {
		return errors.New("TV sent no certificate")
	}
	fingerprint := sha256.Sum256(state.PeerCertificates[0].Raw)
	if !bytes.Equal(fingerprint[:], certSHA256) {
		return fmt.Errorf("TV certificate SHA-256 is %s, not the pinned one", hex.EncodeToString(fingerprint[:]))
	}
	return nil
}

type tvConn struct {
	ws *websocket.Conn
}

func dialTV(ctx context.Context, client *http.Client, address string) (*tvConn, error) {
	ws, _, err := websocket.Dial(ctx, "wss://"+address, &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		return nil, err
	}
	return &tvConn{ws: ws}, nil
}

func (c *tvConn) close() {
	c.ws.CloseNow()
}

func (c *tvConn) send(ctx context.Context, msg message) error {
	return wsjson.Write(ctx, c.ws, msg)
}

func (c *tvConn) next(ctx context.Context) (message, error) {
	var msg message
	err := wsjson.Read(ctx, c.ws, &msg)
	return msg, err
}

// register pairs with the TV and returns the client key to use next time.
//
// Without a key the TV shows a prompt; the "registered" reply only comes once someone
// accepts it with the remote.
func (c *tvConn) register(ctx context.Context, clientKey string) (string, error) {
	payload, err := json.Marshal(registerPayload{ClientKey: clientKey, PairingType: "PROMPT", Manifest: manifest})
	if err != nil {
		return "", err
	}
	if err := c.send(ctx, message{ID: "register", Type: "register", Payload: payload}); err != nil {
		return "", err
	}
	for {
		reply, err := c.next(ctx)
		if err != nil {
			return "", err
		}
		switch reply.Type {
		case "registered":
			var registered struct {
				ClientKey string `json:"client-key"`
			}
			if err := json.Unmarshal(reply.Payload, &registered); err != nil {
				return "", fmt.Errorf("unreadable registration: %w", err)
			}
			if registered.ClientKey == "" {
				return "", errors.New("TV registered us without a client key")
			}
			return registered.ClientKey, nil
		case "error":
			return "", fmt.Errorf("TV refused registration: %s", reply.Error)
		}
		// "response" acknowledges the pairing request; "registered" follows.
	}
}

func (c *tvConn) subscribePower(ctx context.Context) error {
	return c.send(ctx, message{ID: "power", Type: "subscribe", URI: powerStateURI})
}

func (c *tvConn) pollPower(ctx context.Context) error {
	return c.send(ctx, message{ID: "poll", Type: "request", URI: powerStateURI})
}

func (c *tvConn) turnOff(ctx context.Context) error {
	return c.send(ctx, message{ID: turnOffID, Type: "request", URI: turnOffURI})
}

// powerState returns the state in a power message, or "" for a message without one.
func powerState(msg message) (string, error) {
	if msg.Type == "error" {
		return "", fmt.Errorf("TV answered %s with an error: %s", msg.ID, msg.Error)
	}
	var payload struct {
		State string `json:"state"`
	}
	if len(msg.Payload) == 0 {
		return "", nil
	}
	if err := json.Unmarshal(msg.Payload, &payload); err != nil {
		return "", fmt.Errorf("unreadable %s payload: %w", msg.ID, err)
	}
	return payload.State, nil
}

// isStandbyRefusal tells whether the TV refused the connection because it is in standby.
// It closes with "1008 Try Again Later (EWS)" then.
func isStandbyRefusal(err error) bool {
	var closeError websocket.CloseError
	if !errors.As(err, &closeError) {
		return false
	}
	return closeError.Code == websocket.StatusPolicyViolation && strings.Contains(closeError.Reason, "Try Again Later")
}
