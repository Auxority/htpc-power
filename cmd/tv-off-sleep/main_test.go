package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const testKey = "key-from-tv"

// tvSession plays one connection of a fake TV.
type tvSession func(t *testing.T, ctx context.Context, ws *websocket.Conn)

// startFakeTV serves the sessions in order, one per connection, over TLS.
func startFakeTV(t *testing.T, sessions ...tvSession) *tvWatcher {
	t.Helper()
	var next atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("fake TV accept: %v", err)
			return
		}
		defer ws.CloseNow()
		index := int(next.Add(1)) - 1
		if index >= len(sessions) {
			t.Errorf("unexpected connection %d", index+1)
			return
		}
		sessions[index](t, r.Context(), ws)
	}))
	t.Cleanup(server.Close)

	fingerprint := sha256.Sum256(server.Certificate().Raw)
	return &tvWatcher{
		client:         newTVClient(fingerprint[:]),
		address:        strings.TrimPrefix(server.URL, "https://"),
		keyPath:        filepath.Join(t.TempDir(), clientKeyFile),
		retry:          10 * time.Millisecond,
		healthInterval: time.Hour,
		answerTimeout:  time.Second,
	}
}

// acceptRegistration answers the register and subscribe requests like a paired TV.
func acceptRegistration(t *testing.T, ctx context.Context, ws *websocket.Conn) message {
	t.Helper()
	register := readFrom(t, ctx, ws)
	writeTo(t, ctx, ws, message{ID: register.ID, Type: "response", Payload: json.RawMessage(`{"pairingType":"PROMPT","returnValue":true}`)})
	writeTo(t, ctx, ws, message{ID: register.ID, Type: "registered", Payload: json.RawMessage(`{"client-key":"` + testKey + `"}`)})
	subscribe := readFrom(t, ctx, ws)
	if subscribe.Type != "subscribe" || subscribe.URI != powerStateURI {
		t.Errorf("after registering got %+v, want a power state subscription", subscribe)
	}
	return register
}

func sendPower(states ...string) tvSession {
	return func(t *testing.T, ctx context.Context, ws *websocket.Conn) {
		acceptRegistration(t, ctx, ws)
		for _, state := range states {
			writeTo(t, ctx, ws, message{ID: "power", Type: "response", Payload: json.RawMessage(`{"returnValue":true,"state":"` + state + `"}`)})
		}
		ws.Close(websocket.StatusNormalClosure, "")
	}
}

func refuseStandby(t *testing.T, ctx context.Context, ws *websocket.Conn) {
	readFrom(t, ctx, ws)
	ws.Close(websocket.StatusPolicyViolation, "Try Again Later (EWS)")
}

func readFrom(t *testing.T, ctx context.Context, ws *websocket.Conn) message {
	t.Helper()
	var msg message
	if err := wsjson.Read(ctx, ws, &msg); err != nil {
		t.Errorf("fake TV read: %v", err)
	}
	return msg
}

func writeTo(t *testing.T, ctx context.Context, ws *websocket.Conn, msg message) {
	t.Helper()
	if err := wsjson.Write(ctx, ws, msg); err != nil {
		t.Errorf("fake TV write: %v", err)
	}
}

// fakeHost records suspend calls; logind refuses them while a sleep lock is held.
type fakeHost struct {
	suspended chan struct{}
	lockHeld  atomic.Bool
	refusals  atomic.Int32
}

func newDaemon() (*daemon, *fakeHost) {
	host := &fakeHost{suspended: make(chan struct{}, 10)}
	d := &daemon{
		suspend: func(context.Context) error {
			if host.lockHeld.Load() {
				host.refusals.Add(1)
				return errors.New("Access denied as the requested operation requires interactive authentication")
			}
			host.suspended <- struct{}{}
			return nil
		},
		sleepBlockers: func() string { return "steam-busy (Steam: downloading app 570)" },
		suspendRetry:  10 * time.Millisecond,
	}
	return d, host
}

func (h *fakeHost) waitForSuspend(t *testing.T) {
	t.Helper()
	select {
	case <-h.suspended:
	case <-time.After(2 * time.Second):
		t.Fatal("HTPC was not suspended")
	}
}

func TestTurningTheTVOffSuspendsTheHTPC(t *testing.T) {
	tv := startFakeTV(t, sendPower("Active", "Active Standby"))
	d, host := newDaemon()

	tv.watch(context.Background(), d, sleepSignals{})

	host.waitForSuspend(t)
}

func TestTVFoundOffRightAfterResumeKeepsTheHTPCAwake(t *testing.T) {
	tv := startFakeTV(t, sendPower("Active Standby"))
	d, _ := newDaemon()

	tv.watch(context.Background(), d, sleepSignals{})

	if d.sleepPending() {
		t.Error("sleep started for a TV that was never seen on")
	}
}

func TestStandbyFoundOnReconnectSuspendsTheHTPC(t *testing.T) {
	tv := startFakeTV(t, sendPower("Active"), refuseStandby)
	d, host := newDaemon()

	first := tv.watch(context.Background(), d, sleepSignals{})
	d.connectionLost(first)
	second := tv.watch(context.Background(), d, sleepSignals{})
	d.connectionLost(second)

	if !isStandbyRefusal(second) {
		t.Fatalf("second connection failed with %v, want the standby refusal", second)
	}
	host.waitForSuspend(t)
}

func TestStandbyRefusalRightAfterResumeKeepsTheHTPCAwake(t *testing.T) {
	tv := startFakeTV(t, refuseStandby)
	d, _ := newDaemon()

	d.connectionLost(tv.watch(context.Background(), d, sleepSignals{}))

	if d.sleepPending() {
		t.Error("sleep started for a TV that was never seen on")
	}
}

func TestSuspendIsRetriedUntilTheSleepLockIsReleased(t *testing.T) {
	tv := startFakeTV(t, sendPower("Active", "Active Standby"))
	d, host := newDaemon()
	host.lockHeld.Store(true)

	tv.watch(context.Background(), d, sleepSignals{})
	deadline := time.Now().Add(2 * time.Second)
	for host.refusals.Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("suspend was not retried while the lock was held")
		}
		time.Sleep(5 * time.Millisecond)
	}
	host.lockHeld.Store(false)

	host.waitForSuspend(t)
}

func TestTVBackOnWithinTheGracePeriodKeepsTheHTPCAwake(t *testing.T) {
	tv := startFakeTV(t, sendPower("Active", "Active Standby", "Active"))
	d, host := newDaemon()
	d.sleepGrace = time.Second

	tv.watch(context.Background(), d, sleepSignals{})

	select {
	case <-host.suspended:
		t.Error("suspended although the TV came back on within the grace period")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestRefusedSleepIsCancelledWhenTheTVTurnsOnAgain(t *testing.T) {
	tv := startFakeTV(t, sendPower("Active", "Active Standby", "Active"))
	d, host := newDaemon()
	host.lockHeld.Store(true)

	tv.watch(context.Background(), d, sleepSignals{})

	if d.sleepPending() {
		t.Error("sleep still pending after the TV was turned on again")
	}
	select {
	case <-host.suspended:
		t.Error("suspended while a sleep lock was held")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestResumeCancelsPendingSleepAndResetsTheGuard(t *testing.T) {
	d, host := newDaemon()
	host.lockHeld.Store(true)
	d.seenActive = true
	d.turnedOff("test")
	if !d.sleepPending() {
		t.Fatal("no sleep pending after the TV was turned off")
	}

	d.resumed()

	if d.sleepPending() || d.seenActive {
		t.Errorf("after resume: sleep pending %v, seen active %v; want both false", d.sleepPending(), d.seenActive)
	}
}

func TestResumeEndsTheConnection(t *testing.T) {
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	tv := startFakeTV(t, func(t *testing.T, ctx context.Context, ws *websocket.Conn) {
		sendPowerKeepOpen(t, ctx, ws, "Active")
		<-stop
	})
	d, _ := newDaemon()
	resumed := make(chan struct{}, 1)
	resumed <- struct{}{}

	err := tv.watch(context.Background(), d, sleepSignals{resumed: resumed})

	if !errors.Is(err, errResumed) {
		t.Fatalf("watch ended with %v, want errResumed", err)
	}
}

func sendPowerKeepOpen(t *testing.T, ctx context.Context, ws *websocket.Conn, states ...string) {
	acceptRegistration(t, ctx, ws)
	for _, state := range states {
		writeTo(t, ctx, ws, message{ID: "power", Type: "response", Payload: json.RawMessage(`{"returnValue":true,"state":"` + state + `"}`)})
	}
}

func TestUnansweredHealthCheckDropsTheConnection(t *testing.T) {
	tv := startFakeTV(t, func(t *testing.T, ctx context.Context, ws *websocket.Conn) {
		sendPowerKeepOpen(t, ctx, ws, "Active")
		// Like a TV that dropped the socket in standby: reads, never answers.
		for {
			var msg message
			if wsjson.Read(ctx, ws, &msg) != nil {
				return
			}
		}
	})
	tv.healthInterval = 20 * time.Millisecond
	tv.answerTimeout = 50 * time.Millisecond
	d, _ := newDaemon()

	err := tv.watch(context.Background(), d, sleepSignals{})

	if err == nil || !strings.Contains(err.Error(), "health check") {
		t.Fatalf("watch ended with %v, want the health check failure", err)
	}
}

func TestPairingSavesTheKeyAndSendsItNextTime(t *testing.T) {
	registrations := make(chan message, 2)
	register := func(t *testing.T, ctx context.Context, ws *websocket.Conn) {
		registrations <- acceptRegistration(t, ctx, ws)
	}
	tv := startFakeTV(t, register, register)
	d, _ := newDaemon()

	tv.watch(context.Background(), d, sleepSignals{})
	tv.watch(context.Background(), d, sleepSignals{})

	saved, err := os.ReadFile(tv.keyPath)
	if err != nil || strings.TrimSpace(string(saved)) != testKey {
		t.Fatalf("saved key %q, %v; want %q", saved, err, testKey)
	}
	if key := clientKeyIn(t, <-registrations); key != "" {
		t.Errorf("first registration sent key %q, want none", key)
	}
	if key := clientKeyIn(t, <-registrations); key != testKey {
		t.Errorf("second registration sent key %q, want %q", key, testKey)
	}
}

func clientKeyIn(t *testing.T, register message) string {
	t.Helper()
	var payload struct {
		ClientKey   string `json:"client-key"`
		PairingType string `json:"pairingType"`
		Manifest    struct {
			Permissions []string `json:"permissions"`
		} `json:"manifest"`
	}
	if err := json.Unmarshal(register.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.PairingType != "PROMPT" || len(payload.Manifest.Permissions) != 2 {
		t.Errorf("register payload %s, want a PROMPT pairing with the manifest", register.Payload)
	}
	return payload.ClientKey
}

func TestCertificateThatIsNotPinnedIsRefused(t *testing.T) {
	tv := startFakeTV(t)
	tv.client = newTVClient(make([]byte, sha256.Size))
	d, _ := newDaemon()

	err := tv.watch(context.Background(), d, sleepSignals{})

	if err == nil || !strings.Contains(err.Error(), "not the pinned one") {
		t.Fatalf("watch ended with %v, want a pin mismatch", err)
	}
}

func TestOnlyTheStandbyCloseIsARefusal(t *testing.T) {
	tests := []struct {
		err  error
		want bool
	}{
		{websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: "Try Again Later (EWS)"}, true},
		{websocket.CloseError{Code: websocket.StatusNormalClosure}, false},
		{websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: "other"}, false},
		{errors.New("Try Again Later"), false},
	}
	for _, test := range tests {
		if got := isStandbyRefusal(test.err); got != test.want {
			t.Errorf("isStandbyRefusal(%v) = %v, want %v", test.err, got, test.want)
		}
	}
}

func TestRefusedSuspendIsRetriedUntilAllowed(t *testing.T) {
	calls := 0
	suspend := func(context.Context) error {
		calls++
		if calls == 1 {
			return errors.New("Operation denied due to active block inhibitor")
		}
		return nil
	}

	sleepWhenAllowed(context.Background(), suspend, func() string { return "steam-busy" }, time.Millisecond)

	if calls != 2 {
		t.Errorf("suspend called %d times, want 2", calls)
	}
}

// htpcSleeps announces a sleep to watch, like logind does, and reports when watch lets it go on.
func htpcSleeps(sleeping chan<- func()) <-chan struct{} {
	ready := make(chan struct{})
	sleeping <- func() { close(ready) }
	return ready
}

func waitReady(t *testing.T, ready <-chan struct{}, within time.Duration) {
	t.Helper()
	select {
	case <-ready:
	case <-time.After(within):
		t.Fatal("the sleep was held up: watch did not let it go on")
	}
}

func TestHTPCSleepWithTheTVOnTurnsTheTVOff(t *testing.T) {
	turnOffs := make(chan message, 1)
	tvOn := make(chan struct{})
	tv := startFakeTV(t, func(t *testing.T, ctx context.Context, ws *websocket.Conn) {
		sendPowerKeepOpen(t, ctx, ws, "Active")
		close(tvOn)
		readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		turnOff := readFrom(t, readCtx, ws)
		turnOffs <- turnOff
		writeTo(t, ctx, ws, message{ID: turnOff.ID, Type: "response", Payload: json.RawMessage(`{"returnValue":true}`)})
		writeTo(t, ctx, ws, message{ID: "power", Type: "response", Payload: json.RawMessage(`{"returnValue":true,"state":"Suspend"}`)})
		ws.Close(websocket.StatusNormalClosure, "")
	})
	d, _ := newDaemon()
	sleeping := make(chan func(), 1)
	go func() {
		<-tvOn
		time.Sleep(50 * time.Millisecond) // let watch see the TV on first
		waitReady(t, htpcSleeps(sleeping), 2*time.Second)
	}()

	tv.watch(context.Background(), d, sleepSignals{sleeping: sleeping})

	if turnOff := <-turnOffs; turnOff.Type != "request" || turnOff.URI != turnOffURI {
		t.Errorf("after the sleep signal the TV got %+v, want a turn-off request", turnOff)
	}
	if d.sleepPending() {
		t.Error("the TV going off because the HTPC sleeps started another sleep")
	}
}

func TestHTPCSleepWithTheTVOffLeavesTheTVAlone(t *testing.T) {
	tvOff := make(chan struct{})
	tv := startFakeTV(t, func(t *testing.T, ctx context.Context, ws *websocket.Conn) {
		sendPowerKeepOpen(t, ctx, ws, "Active Standby")
		close(tvOff)
		var msg message
		if wsjson.Read(ctx, ws, &msg) == nil {
			t.Errorf("TV got %+v, want nothing", msg)
		}
	})
	d, _ := newDaemon()
	sleeping := make(chan func(), 1)
	resumed := make(chan struct{}, 1)
	go func() {
		<-tvOff
		time.Sleep(50 * time.Millisecond)
		waitReady(t, htpcSleeps(sleeping), 100*time.Millisecond)
		resumed <- struct{}{}
	}()

	tv.watch(context.Background(), d, sleepSignals{resumed: resumed, sleeping: sleeping})
}

func TestUnansweredTurnOffDoesNotHoldUpTheSleep(t *testing.T) {
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	tvOn := make(chan struct{})
	tv := startFakeTV(t, func(t *testing.T, ctx context.Context, ws *websocket.Conn) {
		sendPowerKeepOpen(t, ctx, ws, "Active")
		close(tvOn)
		<-stop
	})
	tv.answerTimeout = 50 * time.Millisecond
	d, _ := newDaemon()
	sleeping := make(chan func(), 1)
	resumed := make(chan struct{}, 1)
	go func() {
		<-tvOn
		time.Sleep(50 * time.Millisecond)
		waitReady(t, htpcSleeps(sleeping), time.Second)
		resumed <- struct{}{}
	}()

	tv.watch(context.Background(), d, sleepSignals{resumed: resumed, sleeping: sleeping})
}
