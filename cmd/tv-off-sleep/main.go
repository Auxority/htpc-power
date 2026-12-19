// Command tv-off-sleep suspends the HTPC when the LG TV is turned off with its own remote,
// and turns the TV off when the HTPC goes to sleep some other way (Sleep in Steam) or shuts down.
//
// logind refuses the suspend while another program holds a sleep lock (steam-busy does
// while Steam downloads or processes shaders); it retries until allowed, and stops when the
// TV is turned on again.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"htpc-power/internal/journal"
)

const (
	connectTimeout       = 30 * time.Second
	pairingTimeout       = 60 * time.Second
	requestTimeout       = 10 * time.Second
	healthInterval       = 30 * time.Second
	retryInterval        = 3 * time.Second
	suspendRetryInterval = 30 * time.Second
	// Long enough to turn a TV switched off by mistake back on: an LG C5 took 21 s and
	// 43 s from off to reporting "Active" again, the button press included.
	sleepGracePeriod = 60 * time.Second
	clientKeyFile    = "client-key"
)

var offStates = map[string]bool{"Active Standby": true, "Suspend": true, "Power Off": true}

var errResumed = errors.New("resumed from suspend: reconnecting")

func main() {
	journal.SetDefaultLogger()
	address := flag.String("tv", "", "TV address as host:port, for example 192.0.2.10:3001")
	certHex := flag.String("tv-cert-sha256", "", "SHA-256 of the TV's TLS certificate, in hex")
	flag.Parse()
	certSHA256, err := hex.DecodeString(strings.ReplaceAll(*certHex, ":", ""))
	if *address == "" || err != nil || len(certSHA256) != sha256.Size {
		fmt.Fprintln(os.Stderr, "usage: tv-off-sleep -tv HOST:PORT -tv-cert-sha256 HEX")
		os.Exit(2)
	}
	stateDir := os.Getenv("STATE_DIRECTORY")
	if stateDir == "" {
		fmt.Fprintln(os.Stderr, "STATE_DIRECTORY is not set: run under systemd with StateDirectory=")
		os.Exit(2)
	}

	logind, err := connectLogind()
	if err != nil {
		slog.Error("connecting to logind failed", "err", err)
		os.Exit(1)
	}
	signals, err := logind.sleepSignals()
	if err != nil {
		slog.Error("subscribing to logind sleep signals failed", "err", err)
		os.Exit(1)
	}

	d := &daemon{
		suspend:       logind.suspend,
		sleepBlockers: logind.sleepBlockers,
		suspendRetry:  suspendRetryInterval,
		sleepGrace:    sleepGracePeriod,
	}
	tv := &tvWatcher{
		client:         newTVClient(certSHA256),
		address:        *address,
		keyPath:        filepath.Join(stateDir, clientKeyFile),
		retry:          retryInterval,
		healthInterval: healthInterval,
		answerTimeout:  requestTimeout,
	}
	run(context.Background(), d, tv, signals)
}

// run keeps a connection to the TV, reconnecting until ctx ends.
func run(ctx context.Context, d *daemon, tv *tvWatcher, signals sleepSignals) {
	for {
		err := tv.watch(ctx, d, signals)
		if ctx.Err() != nil {
			return
		}
		d.connectionLost(err)
		select {
		case <-time.After(tv.retry):
		case <-signals.resumed:
			d.resumed()
		case ready := <-signals.sleeping:
			// Not connected: the TV cannot be turned off.
			d.goingToSleep()
			ready()
		case <-ctx.Done():
			return
		}
	}
}

// sleepSignals carries logind's announcements. Each sleep or shutdown announcement, both sent
// on sleeping, holds a function that lets it go on; call it once the TV is off.
type sleepSignals struct {
	resumed  <-chan struct{}
	sleeping <-chan func()
}

// daemon decides when to sleep. Only the run loop calls its methods.
type daemon struct {
	suspend       func(context.Context) error
	sleepBlockers func() string
	suspendRetry  time.Duration
	sleepGrace    time.Duration

	// seenActive: the TV was seen on since the last resume. Right after a resume the TV is
	// often still off; only an off after a seen on counts, or the HTPC would go straight
	// back to sleep.
	seenActive    bool
	failureLogged bool
	sleep         *pendingSleep
}

type pendingSleep struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (d *daemon) connected() {
	d.failureLogged = false
	slog.Info("connected to TV")
}

func (d *daemon) connectionLost(err error) {
	// Log only the first failure after a success: the TV refuses connections in standby.
	if !d.failureLogged {
		slog.Info("TV not reachable or connection lost", "err", err)
		d.failureLogged = true
	}
	// An off while we were disconnected is never pushed to us; the refusal tells us.
	if isStandbyRefusal(err) {
		d.turnedOff("found in standby on reconnect")
	}
}

func (d *daemon) tvPower(state string) {
	switch {
	case state == "Active":
		d.seenActive = true
		d.cancelSleep("TV is on again")
	case offStates[state] && !d.seenActive:
		slog.Info("TV is off but was not seen on since the last resume or sleep: staying awake")
	case offStates[state]:
		d.turnedOff("live event")
	}
}

func (d *daemon) turnedOff(how string) {
	if !d.seenActive {
		return
	}
	d.seenActive = false
	slog.Info("TV was turned off: suspending the HTPC", "how", how, "after", d.sleepGrace)
	d.startSleep()
}

// goingToSleep makes the TV going off now not count: the HTPC is the one going to sleep.
func (d *daemon) goingToSleep() {
	d.seenActive = false
}

func (d *daemon) resumed() {
	d.seenActive = false
	d.cancelSleep("resumed from sleep")
}

func (d *daemon) sleepPending() bool {
	if d.sleep == nil {
		return false
	}
	select {
	case <-d.sleep.done:
		return false
	default:
		return true
	}
}

func (d *daemon) startSleep() {
	if d.sleepPending() {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	d.sleep = &pendingSleep{cancel: cancel, done: done}
	go func() {
		defer close(done)
		// A TV turned off by mistake and back on within the grace period never sleeps the
		// HTPC, and steam-busy sees a download clicked just before the TV went off.
		if !wait(ctx, d.sleepGrace) {
			return
		}
		sleepWhenAllowed(ctx, d.suspend, d.sleepBlockers, d.suspendRetry)
	}()
}

func (d *daemon) cancelSleep(reason string) {
	if !d.sleepPending() {
		return
	}
	d.sleep.cancel()
	d.sleep = nil // a new off must start a new sleep, even before this one has stopped
	slog.Info("pending sleep cancelled", "reason", reason)
}

// sleepWhenAllowed suspends, retrying while logind refuses because of a sleep lock.
func sleepWhenAllowed(ctx context.Context, suspend func(context.Context) error, sleepBlockers func() string, retry time.Duration) {
	for attempt := 1; ; attempt++ {
		suspendCtx, cancel := context.WithTimeout(ctx, requestTimeout)
		err := suspend(suspendCtx)
		cancel()
		if err == nil {
			slog.Info("suspend requested", "attempt", attempt)
			return
		}
		if ctx.Err() != nil {
			return
		}
		// logind words a lock refusal as a polkit denial; the lock list says who is busy.
		if attempt == 1 {
			slog.Info("suspend refused, retrying until allowed", "every", retry, "held_off_by", sleepBlockers(), "err", err)
		}
		if !wait(ctx, retry) {
			return
		}
	}
}

// wait sleeps for d and reports whether ctx is still live.
func wait(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// tvWatcher keeps one connection to the TV and feeds its power states to the daemon.
type tvWatcher struct {
	client         *http.Client
	address        string
	keyPath        string
	retry          time.Duration
	healthInterval time.Duration
	answerTimeout  time.Duration
}

// watch connects and follows the TV's power state until the connection fails or the
// HTPC resumes. It always returns an error saying why it stopped.
func (w *tvWatcher) watch(ctx context.Context, d *daemon, signals sleepSignals) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	conn, err := w.connect(ctx)
	if err != nil {
		return err
	}
	defer conn.close()
	d.connected()

	messages, readFailed := readMessages(ctx, conn)
	// The TV can drop the socket in standby without closing it; a request notices.
	health := time.NewTicker(w.healthInterval)
	defer health.Stop()
	var unanswered <-chan time.Time
	lastState := ""
	// While the TV is being turned off, logind holds the suspend until sleepReady is called.
	sleepReady := func() {}
	var turnOffUnanswered <-chan time.Time
	defer func() { sleepReady() }()
	for {
		select {
		case ready := <-signals.sleeping:
			d.goingToSleep()
			tvOn := lastState != "" && !offStates[lastState]
			if !tvOn {
				ready()
				continue
			}
			slog.Info("HTPC is going to sleep or shutting down with the TV on: turning the TV off")
			sleepReady = ready
			turnOffCtx, cancelTurnOff := context.WithTimeout(ctx, w.answerTimeout)
			err := conn.turnOff(turnOffCtx)
			cancelTurnOff()
			if err != nil {
				return err
			}
			turnOffUnanswered = time.After(w.answerTimeout)
		case <-turnOffUnanswered:
			slog.Info("TV did not answer the turn-off: letting the HTPC sleep")
			turnOffUnanswered = nil
			sleepReady()
			sleepReady = func() {}
		case <-signals.resumed:
			d.resumed()
			// The socket from before the suspend is dead; events sent now would be lost.
			return errResumed
		case err := <-readFailed:
			return err
		case <-health.C:
			pollCtx, cancelPoll := context.WithTimeout(ctx, w.answerTimeout)
			err := conn.pollPower(pollCtx)
			cancelPoll()
			if err != nil {
				return err
			}
			if unanswered == nil {
				unanswered = time.After(w.answerTimeout)
			}
		case <-unanswered:
			return errors.New("TV stopped answering the health check")
		case msg := <-messages:
			if msg.ID == "poll" {
				unanswered = nil
			}
			if msg.ID == turnOffID {
				if msg.Type == "error" {
					slog.Error("TV refused to turn off", "err", msg.Error)
				} else {
					slog.Info("TV turned off")
				}
				turnOffUnanswered = nil
				sleepReady()
				sleepReady = func() {}
				continue
			}
			state, err := powerState(msg)
			if err != nil {
				return err
			}
			if state == "" || state == lastState {
				continue
			}
			slog.Info("TV power state", "from", lastState, "to", state)
			lastState = state
			d.tvPower(state)
		}
	}
}

func (w *tvWatcher) connect(ctx context.Context) (*tvConn, error) {
	dialCtx, cancelDial := context.WithTimeout(ctx, connectTimeout)
	defer cancelDial()
	conn, err := dialTV(dialCtx, w.client, w.address)
	if err != nil {
		return nil, err
	}
	if err := w.registerAndSubscribe(ctx, conn); err != nil {
		conn.close()
		return nil, err
	}
	return conn, nil
}

func (w *tvWatcher) registerAndSubscribe(ctx context.Context, conn *tvConn) error {
	key, err := w.loadKey()
	if err != nil {
		return err
	}
	timeout := w.answerTimeout
	if key == "" {
		slog.Info("not paired with the TV yet: accept the prompt on the TV", "within", pairingTimeout)
		timeout = pairingTimeout
	}
	registerCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	newKey, err := conn.register(registerCtx, key)
	if err != nil {
		return err
	}
	if newKey != key {
		if err := os.WriteFile(w.keyPath, []byte(newKey+"\n"), 0o600); err != nil {
			return fmt.Errorf("saving the client key: %w", err)
		}
		slog.Info("paired with the TV")
	}
	return conn.subscribePower(registerCtx)
}

func (w *tvWatcher) loadKey() (string, error) {
	content, err := os.ReadFile(w.keyPath)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading the client key: %w", err)
	}
	return strings.TrimSpace(string(content)), nil
}

// readMessages reads from the TV until the connection fails or ctx ends.
func readMessages(ctx context.Context, conn *tvConn) (<-chan message, <-chan error) {
	messages := make(chan message)
	failed := make(chan error, 1)
	go func() {
		for {
			msg, err := conn.next(ctx)
			if err != nil {
				failed <- err
				return
			}
			select {
			case messages <- msg:
			case <-ctx.Done():
				return
			}
		}
	}()
	return messages, failed
}
