// companion_client is the sandboxd-side half of the companion protocol
// (T6, D-02/D-20/D-21): reach the remote unix socket via ssh direct-tcpip,
// handshake with the token from conn.json, and track the L2 state machine
// (connected/disconnected/reconnecting). Routing is exec-only in this
// increment — file ops stay thin (SFTP) until T9 protocolizes them.
package remote

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hs3434/agent-sandbox/pkg/companion"
	"github.com/hs3434/agent-sandbox/pkg/file"
	"github.com/hs3434/agent-sandbox/pkg/protocol"
)

// companion budget (D-02 vscode-derived): dial 10s, ping 5s — 15s total to
// declare disconnected. Anything slower is a dead companion, not a slow one.
const (
	companionDialTO = 10 * time.Second
	companionPingTO = 5 * time.Second
)

// CompanionClient owns one machine's companion channel: dial-on-demand,
// sticky connection, L2 vocabulary for status, typed failures for routing.
type CompanionClient struct {
	mu      sync.Mutex
	backend *Backend // the thin backend whose master/machine we ride
	machine string   // machine name (backend registry key)
	ownerID string   // platform owner for socket addressing (D-18)
	conn    net.Conn // live protocol connection (nil = down)
	br      *bufio.Reader
	state   string // connected | disconnected | reconnecting | parked
	lastErr string
	// parked = explicitly suspended (machine_disconnect / idle sweep,
	// AD-041): NO dialing happens while parked — not from work ops, not
	// from status probes, not from the events loop. machine_connect (or
	// the deployer's upgrade trigger) unparks on demand. Probe paths read
	// the cached state instead of pinging, so "status must not wake the
	// machine" holds (AD-041 ruling 3).
	parked bool
	callMu sync.Mutex // M5: one in-flight call per client — br is not synchronized
	dialMu sync.Mutex // dial queue: concurrent callers serialize and reuse the winner's conn (ruling: ONE connection)

	deadFn     func(handleID, terminal string) // death events → platform ledger
	deadMu     sync.Mutex
	eventsOnce sync.Once
	stopEvents chan struct{}

	// remote-liveness hooks (Q2 ruling 2026-12-23): atomic because wiring
	// happens at compose while fires come from several goroutines. DOWN/UP
	// fire ASYNC through hookQ (single dispatcher, FIFO): fireDown runs on
	// caller goroutines too (Call's transport-error path inside work ops
	// that hold the machine's gate R-lock — a synchronous gate-taking hook
	// deadlocked there, live-caught 2026-12-23), and FIFO keeps down/up
	// from reordering (an up flipping rows online must not be overwritten
	// by a stale down).
	onDown   atomic.Value // func()
	onUp     atomic.Value // func()
	hookQ    chan func()
	hookOnce sync.Once

	captureRetentionHours int    // D-38 sweep window, delivered via handshake (R3-1)
	workdir               string // companion's relative-path anchor (~/.sandboxd/work), ack-delivered

	unparked chan struct{} // Park→Unpark signal for the CURRENT park cycle (nil = none). Park swaps in a fresh channel under mu and closes the old one after unlock; Unpark closes+nils it. Never double-closed: a channel is closed exactly once by whichever path moved it out.

	pendingMu sync.Mutex
	pending   map[string]chan callResult // request-id → reply slot (pump-read mode)
	pumpArmed bool
}

type callResult struct {
	msg *protocol.Message
	err error
}

// NewCompanionClient binds a client to one declared machine.
func (b *Backend) NewCompanionClient(machine, ownerID string) *CompanionClient {
	return &CompanionClient{backend: b, machine: machine, ownerID: ownerID, state: "disconnected", stopEvents: make(chan struct{}), pending: map[string]chan callResult{}}
}

// SetCaptureRetentionHours arms the handshake-delivered sweep window (D-38).
// Must be called before the first dial; later dials pick it up too.
func (c *CompanionClient) SetCaptureRetentionHours(hours int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.captureRetentionHours = hours
}

// Workdir returns the companion's relative-path anchor (empty until the
// first successful handshake).
func (c *CompanionClient) Workdir() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.workdir
}

// Park suspends the channel (AD-041): the live conn (if any) is dropped and
// the client enters the parked state — no dials from ANY path (work ops get
// a typed parked error; the events loop checks the flag instead of
// reconnecting; probes answer from cache). The remote server process is NOT
// touched: the server keeps running and its ledger rows keep accumulating —
// the idle sweep only skips machines with running handles, and machine
// reconnection re-adopts the running server (probe→adopt, D-44).
// The unparked signal is a fresh channel per park cycle, allocated UNDER
// c.mu (the first cut re-assigned a sync.Once in Park while Unpark's Do
// raced it in another goroutine → close of closed channel panic, caught
// live by machine_connect 2026-12-22).
func (c *CompanionClient) Park() {
	c.mu.Lock()
	conn := c.conn
	c.conn, c.br = nil, nil
	c.parked = true
	c.state = "parked"
	c.lastErr = "parked: machine_disconnect / idle disconnect (AD-041)"
	old := c.unparked
	c.unparked = make(chan struct{}) // fresh cycle signal
	c.mu.Unlock()
	if old != nil {
		close(old) // release any events-loop waiter stuck on the previous cycle
	}
	if conn != nil {
		_ = conn.Close()
	}
	c.dropWaiters(fmt.Errorf("companion %q parked (machine_disconnect / idle disconnect)", c.machine))
}

// Unpark lifts the parked suspension (machine_connect path): the channel is
// marked reconnecting and the next work op / probe dials again. Idempotent;
// the events loop is nudged out of its park wait via the current cycle's
// channel (closed under c.mu — no Once race).
func (c *CompanionClient) Unpark() {
	c.mu.Lock()
	was := c.parked || c.state == "parked"
	c.parked = false
	if c.state == "parked" {
		c.state = "disconnected"
	}
	if was {
		c.lastErr = "unparked by machine_connect"
	}
	sig := c.unparked
	c.unparked = nil
	c.mu.Unlock()
	if sig != nil {
		close(sig) // nudge the events loop (nil = already unparked/idempotent)
	}
}

// Parked reports the parked flag (status/sweep read it without dialing).
func (c *CompanionClient) Parked() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.parked || c.state == "parked"
}

// dropWaiters wakes pump-routed waiters (park path twin of drop()).
func (c *CompanionClient) dropWaiters(why error) {
	c.pendingMu.Lock()
	for id, ch := range c.pending {
		ch <- callResult{err: why}
		delete(c.pending, id)
	}
	c.pendingMu.Unlock()
}

// State exposes the L2 vocabulary (§4.3 status reads this).
func (c *CompanionClient) State() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// LastError reports why the channel is down (status honesty).
func (c *CompanionClient) LastError() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastErr
}

// setState records L2 transitions.
func (c *CompanionClient) setState(s, why string) {
	c.mu.Lock()
	c.state = s
	c.lastErr = why
	c.mu.Unlock()
}

// OnChannelDown/OnChannelUp register the REMOTE-LIVENESS callbacks (Q2
// ruling 2026-12-23): the events bridge is the daemon's authoritative
// heartbeat, so its transitions drive the platform's ledger offline/online
// flips. down fires on transport loss (remote gone/offline — never on
// park), up fires on the first healthy round after a loss. Platform-side
// they flip the machine's frozen rows (offline at down, running at up).
func (c *CompanionClient) OnChannelDown(fn func()) { c.onDown.Store(fn) }

// OnChannelUp registers the bridge-recovery callback.
func (c *CompanionClient) OnChannelUp(fn func()) { c.onUp.Store(fn) }

// fireDown/fireUp enqueue on the ordered dispatcher (nil-safe). ASYNC BY
// DESIGN (live-caught deadlock 2026-12-23): fireDown runs on caller
// goroutines (Call's transport-error path) while the caller may hold the
// machine's gate R-lock — a synchronous channelDown that takes the same
// gate's W-lock self-deadlocks. The single dispatcher also guarantees
// down/up ordering.
func (c *CompanionClient) fireDown() {
	c.dispatch(func() {
		if fn, _ := c.onDown.Load().(func()); fn != nil {
			fn()
		}
	})
}

func (c *CompanionClient) fireUp() {
	c.dispatch(func() {
		if fn, _ := c.onUp.Load().(func()); fn != nil {
			fn()
		}
	})
}

// dispatch enqueues on the client's single hook dispatcher (FIFO). The
// queue is created lazily on first fire; the dispatcher goroutine lives
// for the client's lifetime (never parks — parked fires don't happen).
func (c *CompanionClient) dispatch(fn func()) {
	if fn == nil {
		return
	}
	c.hookOnce.Do(func() {
		c.hookQ = make(chan func(), 64)
		go func() {
			for f := range c.hookQ {
				f()
			}
		}()
	})
	// never block the transport path: a full queue means hooks are stuck
	// (platform wedged) — drop the oldest, keep the newest (the newest
	// state is the one worth acting on)
	select {
	case c.hookQ <- fn:
	default:
		select {
		case <-c.hookQ:
		default:
		}
		select {
		case c.hookQ <- fn:
		default:
		}
	}
}

// fetchConn reads conn.json over the thin channel (ssh cat). The file is
// 0600 in a 0700 dir — only our ssh user can read it, which IS the D-16
// bootstrap path: auth rides ssh, not the network.
func (c *CompanionClient) fetchConn(ctx context.Context) (*companion.Conn, error) {
	st, ok := c.backend.machines[c.machine]
	if !ok {
		return nil, fmt.Errorf("machine %q not declared", c.machine)
	}
	if err := c.backend.ensureAlive(st); err != nil {
		return nil, err
	}
	ctx2, cancel := context.WithTimeout(ctx, companionDialTO)
	defer cancel()
	cmd := exec.CommandContext(ctx2, "ssh", append(c.backend.sshBaseArgs(st),
		"cat ~/.sandboxd-server/"+companion.ConnFileName(c.ownerID))...)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("fetch conn.json: %v: %s", err, tailErr(err, 200))
	}
	var conn companion.Conn
	if err := json.Unmarshal(out, &conn); err != nil || conn.Token == "" {
		// D-18: corrupt discovery file is a report, never an install
		return nil, fmt.Errorf("conn.json corrupt on %q (thin until daemon restarts)", c.machine)
	}
	return &conn, nil
}

// dialConn opens a stdio bridge to the remote loopback listener and performs
// the token handshake (D-16 fail-closed) with the 15s budget. The bridge is
// `ssh host -W 127.0.0.1:<port>` (D-31): OpenSSH's -W natively forwards stdio
// to a TCP endpoint on all platforms (Windows ssh.exe included) — no remote
// helper (the nc dependency of the unix-socket era is gone), one process,
// killed with the connection, no listeners left behind.
func (c *CompanionClient) dialConn(ctx context.Context, conn *companion.Conn) (net.Conn, *bufio.Reader, error) {
	st, ok := c.backend.machines[c.machine]
	if !ok {
		return nil, nil, fmt.Errorf("machine %q not declared", c.machine)
	}
	// The bridge process must NOT bind to the caller's per-call context:
	// CommandContext kills the ssh on cancel, and callers cancel when they
	// return (CompanionState's defer) — that severed every reused conn.
	// The conn lives for the client's lifetime; release is sshPipeConn.Close
	// (drop/Close paths). Dial latency still bounded by the handshake ack
	// budget below, which is the honest 15s gate.
	dialCtx := context.Background()
	// TCP stdio bridge: ssh -W connects to the loopback endpoint from inside
	// the remote host (D-31) — same path on linux and windows
	wcmd := exec.CommandContext(dialCtx, "ssh", append(c.backend.sshBaseArgs(st),
		"-W", conn.Endpoint())...)
	wcmd.Stderr = nil // keep stderr silent (quiet posture D-27)
	stdin, err := wcmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	stdout, err := wcmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := wcmd.Start(); err != nil {
		return nil, nil, fmt.Errorf("ssh -W start: %w", err)
	}
	pc := &sshPipeConn{cmd: wcmd, stdin: stdin, stdout: stdout, done: make(chan struct{})}
	go func() { _ = wcmd.Wait(); close(pc.done) }()

	br := bufio.NewReaderSize(pc, 64*1024)
	hs := &protocol.Handshake{
		Token:        conn.Token,
		ProtoVersion: companion.ProtoVersion,
		OS:           hostOSForMatrix(st.target.OSType),
		Arch:         runtime.GOARCH, // truthful matrix field (D-20)
		OwnerID:      c.ownerID,
		// D-38 knob delivery (R3-1): the server has no config file — the
		// capture sweep window rides the handshake on every dial.
		CaptureRetentionHours: c.captureRetentionHours,
	}
	if err := protocol.WriteHandshake(pc, hs); err != nil {
		pc.Close()
		return nil, nil, fmt.Errorf("handshake write: %w", err)
	}
	// the ack line must arrive within the ping budget (fail-closed: no ack
	// = dead companion, the caller degrades to thin)
	ackCtx, ackCancel := context.WithTimeout(ctx, companionPingTO)
	defer ackCancel()
	type ackRes struct {
		line []byte
		err  error
	}
	ackCh := make(chan ackRes, 1)
	go func() {
		line, err := protocol.ReadMessage(br)
		ackCh <- ackRes{rawLine(line), err}
	}()
	select {
	case r := <-ackCh:
		if r.err != nil {
			pc.Close()
			return nil, nil, fmt.Errorf("handshake ack: %w", r.err)
		}
		var ack struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
			// Workdir is the companion's relative-path anchor
			// (~/.sandboxd/work) — surfaced as the machine's workdir
			// disclosure (status) without a probe round-trip.
			Workdir string `json:"workdir"`
		}
		_ = json.Unmarshal(r.line, &ack)
		if !ack.OK {
			pc.Close()
			return nil, nil, fmt.Errorf("handshake refused: %s", ack.Error)
		}
		if ack.Workdir != "" {
			c.workdir = ack.Workdir
		}
		return pc, br, nil
	case <-ackCtx.Done():
		pc.Close()
		return nil, nil, fmt.Errorf("handshake ack timeout (%s): companion dead or stalled", companionPingTO)
	}
}

func rawLine(m *protocol.Message) []byte {
	if m == nil {
		return nil
	}
	return m.Raw
}

func hostOSForMatrix(osType string) string {
	if osType == "" {
		return "linux"
	}
	return osType
}

// ensureConnected implements the sticky-dial contract: reuse a live channel,
// else dial (fetch token → ssh -W → handshake), updating L2 vocabulary.
// Parked clients never dial (AD-041): machine_disconnect / the idle sweep
// parked this channel — only Unpark (machine_connect, deployer) resumes.
func (c *CompanionClient) ensureConnected(ctx context.Context) (net.Conn, *bufio.Reader, error) {
	// ONE connection per (client, daemon) — operator ruling 2026-12-23:
	// there is no "second dialer"; concurrent callers QUEUE on a second
	// mutex and reuse the winner's conn. The old M6 fail-fast made a
	// transient "dial in flight" lie that the reconcile read as "daemon
	// unreachable" (live-caught 2026-12-23). The dial slot is held for the
	// whole dial (fetchConn + handshake); an established conn short-
	// circuits before the queue lock.
	for {
		c.mu.Lock()
		if c.conn != nil {
			conn, br := c.conn, c.br
			c.mu.Unlock()
			return conn, br, nil
		}
		if c.parked {
			c.mu.Unlock()
			return nil, nil, &ProtoError{Code: "parked",
				Message: fmt.Sprintf("companion %q is parked (machine_disconnect / idle disconnect) — call machine_connect(%q) to resume", c.machine, c.machine)}
		}
		c.mu.Unlock()
		// queue for the dial slot (not c.mu: dial does its own locking and
		// takes minutes worst-case; a plain mutex serializes dialers)
		c.dialMu.Lock()
		// re-check under the slot: someone else may have dialed while we
		// queued, or the machine got parked
		c.mu.Lock()
		if c.conn != nil {
			c.mu.Unlock()
			c.dialMu.Unlock()
			return c.conn, c.br, nil
		}
		if c.parked {
			c.mu.Unlock()
			c.dialMu.Unlock()
			return nil, nil, &ProtoError{Code: "parked",
				Message: fmt.Sprintf("companion %q is parked (machine_disconnect / idle disconnect) — call machine_connect(%q) to resume", c.machine, c.machine)}
		}
		c.mu.Unlock()
		conn, br, err := c.dialLocked(ctx)
		c.dialMu.Unlock()
		if err == nil {
			return conn, br, nil
		}
		// dial failed: retry while the caller's budget lasts (the ctx
		// deadline governs; parked flips re-checked at the top). Backoff
		// between rounds (2026-12-24 wedged-deploy incident): a hot loop
		// here pinned the dial slot while hammering ssh at full speed —
		// and with a budgetless caller (boot armer) it spun forever. The
		// 2s gap gives sshd time to breathe; the ctx still governs exit.
		if ctx.Err() != nil {
			return nil, nil, err
		}
		select {
		case <-ctx.Done():
			return nil, nil, err
		case <-time.After(2 * time.Second):
		}
	}
}

// dialLocked performs one dial attempt. Caller holds dialMu (the slot);
// fetchConn/handshake do their own state transitions under c.mu.
func (c *CompanionClient) dialLocked(ctx context.Context) (net.Conn, *bufio.Reader, error) {
	c.setState("reconnecting", "dialing")
	connJSON, err := c.fetchConn(ctx)
	if err != nil {
		c.setState("disconnected", err.Error())
		return nil, nil, err
	}
	pc, br, err := c.dialConn(ctx, connJSON)
	if err != nil {
		c.setState("disconnected", err.Error())
		return nil, nil, err
	}
	c.mu.Lock()
	c.conn, c.br = pc, br
	c.state = "connected"
	c.lastErr = ""
	c.mu.Unlock()
	return pc, br, nil
}

// Call performs one protocol round-trip (request-id correlation is
// protocol-owned). On transport failure the channel drops to disconnected
// and the error carries the machine + reason (fail-fast, no silent retry
// storm — the next Call re-dials).
// OnDead registers the death-event consumer (platform ledger flip). The
// first registration arms the events subscription (one dedicated bridge —
// request/response conns stay synchronous).
func (c *CompanionClient) OnDead(fn func(handleID, terminal string)) {
	c.pendingMu.Lock()
	first := c.deadFn == nil
	c.deadFn = fn
	if first {
		c.pumpArmed = true // Call switches to pump-routed replies
	}
	c.pendingMu.Unlock()
	if first {
		c.eventsOnce.Do(func() { go c.runEvents() })
	}
}

// runEvents holds a dedicated protocol conn, subscribes to "events", and
// forwards process.exited pushes to the hook. Transport errors retry with
// EXPONENTIAL backoff (2s→…→60s cap; the "2s forever" loop used to be a
// connection storm against a dead remote — a weak machine felt it).
// Parked = no retries at all: the loop parks itself alongside the channel
// and stays parked until the current park cycle's unparked channel closes
// (Unpark, machine_connect — AD-041) — the ledger catches up on the next
// push or the next pull (D-21).
func (c *CompanionClient) runEvents() {
	backoff := 2 * time.Second
	for {
		c.mu.Lock()
		parked := c.parked || c.state == "parked"
		sig := c.unparked
		c.mu.Unlock()
		if parked {
			if sig == nil {
				// no open park cycle (park/unpark raced): re-check next tick
				select {
				case <-c.stopEvents:
					return
				case <-time.After(time.Second):
				}
				continue
			}
			select {
			case <-c.stopEvents:
				return
			case <-sig:
				backoff = 2 * time.Second
			}
			continue
		}
		c.deadMu.Lock()
		fn := c.deadFn
		c.deadMu.Unlock()
		if fn == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		ec, ebr, err := c.ensureConnected(ctx)
		cancel()
		if err == nil {
			req := &protocol.Request{ID: fmt.Sprintf("ev-%d", time.Now().UnixNano()), Method: "events"}
			if err := protocol.WriteMessage(ec, req); err == nil {
				backoff = 2 * time.Second // healthy round: reset the ladder
				// remote is REACHABLE again (Q2): the bridge survived an
				// outage and re-subscribed — platform flips frozen rows
				// back online (truth retrievable once more)
				c.fireUp()
				// consume THIS conn's replies until death; each pushed line
				// that names process.exited goes to the hook
				c.pumpEvents(ec, ebr, req.ID, fn)
			}
		}
		c.mu.Lock()
		sig = c.unparked
		c.mu.Unlock()
		select {
		case <-time.After(backoff):
		case <-c.stopEvents:
			return
		case <-sig:
		}
		if backoff < 60*time.Second {
			backoff *= 2
		}
	}
}

// pumpEvents reads pushed lines on the events conn (request replies on the
// main conn are untouched). Returns when the conn dies.
func (c *CompanionClient) pumpEvents(ec net.Conn, br *bufio.Reader, subID string, fn func(handleID, terminal string)) {
	for {
		m, err := protocol.ReadMessage(br)
		if err != nil {
			// identity-guarded drop (2026-12-25 stale-drop incident): this
			// pump reads THIS round's conn; if Park+redial already replaced
			// it, the late EOF must not tear down the fresh channel or
			// re-freeze a reconnected machine's rows
			c.dropConn(ec, err)
			return
		}
		if m.ID == subID {
			continue // subscription ack
		}
		// request reply? route to the pending waiter (callViaPump)
		if m.ID != "" {
			c.pendingMu.Lock()
			ch, ok := c.pending[m.ID]
			c.pendingMu.Unlock()
			if ok {
				ch <- callResult{msg: m}
				continue
			}
		}
		var ev struct {
			Event    string `json:"event"`
			HandleID string `json:"handle_id"`
			Terminal string `json:"terminal"`
		}
		if jsonErr := json.Unmarshal(m.Raw, &ev); jsonErr == nil && ev.Event == "process.exited" && ev.HandleID != "" {
			fn(ev.HandleID, ev.Terminal)
		}
	}
}

func (c *CompanionClient) Call(ctx context.Context, method string, params map[string]any) (map[string]any, error) {
	// ONE reader (the events pump when OnDead is armed; direct read here
	// otherwise) owns the conn. With the pump armed, Call registers a
	// pending reply slot and the pump routes the response to it — two
	// competing readers on one conn was the recovery deadlock (each held
	// the other's EOF/drop; every post-restart dial starved).
	c.pendingMu.Lock()
	pumpArmed := c.pumpArmed
	c.pendingMu.Unlock()
	if pumpArmed {
		return c.callViaPump(ctx, method, params)
	}
	c.callMu.Lock()
	defer c.callMu.Unlock()
	pc, br, err := c.ensureConnected(ctx)
	if err != nil {
		return nil, err
	}
	req := &protocol.Request{ID: fmt.Sprintf("r-%d", time.Now().UnixNano()), Method: method, Params: params}
	if err := protocol.WriteMessage(pc, req); err != nil {
		c.drop(err)
		return nil, err
	}
	type res struct {
		msg *protocol.Message
		err error
	}
	ch := make(chan res, 1)
	go func() {
		m, err := protocol.ReadMessage(br)
		ch <- res{m, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			c.drop(r.err)
			return nil, fmt.Errorf("companion %q: transport: %w", c.machine, r.err)
		}
		return c.interpret(r.msg, req.ID)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// callViaPump writes the request and waits for the pump to route our reply.
func (c *CompanionClient) callViaPump(ctx context.Context, method string, params map[string]any) (map[string]any, error) {
	pc, _, err := c.ensureConnected(ctx)
	if err != nil {
		return nil, err
	}
	req := &protocol.Request{ID: fmt.Sprintf("r-%d", time.Now().UnixNano()), Method: method, Params: params}
	if err := protocol.WriteMessage(pc, req); err != nil {
		c.drop(err)
		return nil, err
	}
	ch := make(chan callResult, 1)
	c.pendingMu.Lock()
	c.pending[req.ID] = ch
	c.pendingMu.Unlock()
	defer func() {
		c.pendingMu.Lock()
		delete(c.pending, req.ID)
		c.pendingMu.Unlock()
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			return nil, fmt.Errorf("companion %q: transport: %w", c.machine, r.err)
		}
		return c.interpret(r.msg, req.ID)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// interpret decodes one correlated response (shared by both read paths).
// Correlation is verified, not assumed (ghost-handle lesson, 2026-12-18):
// a reply whose envelope carries neither result nor error — or whose id
// answers a different request — used to fall through as (nil, nil), and
// the ExecAsync caller wrote a ledger row keyed on the empty string: a
// handle that could never be read or killed, stuck "running" forever.
// Shapeless or mismatched replies are now typed protocol violations; the
// caller's own guard (adapters.ExecAsync) keeps the ledger clean.
func (c *CompanionClient) interpret(msg *protocol.Message, wantID string) (map[string]any, error) {
	if wantID != "" && msg.ID != "" && msg.ID != wantID {
		return nil, &ProtoError{Code: "reply_mismatch",
			Message: fmt.Sprintf("reply id %q does not answer request %q", msg.ID, wantID)}
	}
	if raw := msg.Raw; raw != nil {
		var envelope struct {
			Result map[string]any       `json:"result"`
			Error  *protocol.ProtoError `json:"error"`
		}
		if err := json.Unmarshal(raw, &envelope); err == nil {
			if envelope.Error != nil {
				return nil, envelope.Error
			}
			if envelope.Result != nil {
				return envelope.Result, nil
			}
		}
	}
	return nil, &ProtoError{Code: "bad_reply",
		Message: "response carries neither result nor error (protocol violation)"}
}

// interpretForTest exposes interpret to package-internal tests (nil
// receiver-safe: interpret touches no client state).
func (c *CompanionClient) interpretForTest(msg *protocol.Message, wantID string) (map[string]any, error) {
	return c.interpret(msg, wantID)
}

// drop tears the channel down and records the L2 flip. Guarded by
// connection identity (2026-12-25 stale-drop incident): callers hold a
// possibly-outdated conn — an OLD connection's EOF arriving after Park +
// redial must NOT nil the fresh conn or fire channelDown (it froze an
// already-reconnected machine's rows until the next work op reconciled
// them). Only a drop of the CURRENT connection is a live event; stale
// drops are logged and ignored.
func (c *CompanionClient) drop(why error) {
	c.dropConn(nil, why)
}

// dropConn is drop with identity verification: only when current == nil
// (unconditional — direct paths that just failed on whatever is current)
// or current == c.conn does the tear-down proceed.
func (c *CompanionClient) dropConn(current net.Conn, why error) {
	c.mu.Lock()
	if current != nil && c.conn != current {
		c.mu.Unlock()
		log.Printf("companion %q stale drop ignored (%v): the failed conn is no longer current", c.machine, why)
		return
	}
	conn := c.conn
	c.conn, c.br = nil, nil
	c.state = "disconnected"
	c.lastErr = why.Error()
	c.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
	// wake pump-routed waiters: their conn died; hanging to ctx is a lie
	c.pendingMu.Lock()
	for id, ch := range c.pending {
		ch <- callResult{err: why}
		delete(c.pending, id)
	}
	c.pendingMu.Unlock()
	// remote-liveness signal (Q2 ruling): the bridge died on its own —
	// the REMOTE went offline, nobody here chose to disconnect. The
	// platform flips the machine's frozen rows to ledger-offline. Park
	// does NOT go through drop (it nils the conn directly), so deliberate
	// disconnects never double-fire this.
	c.fireDown()
}

// ProtoError reports typed (policy) failures from the companion side —
// binary refusal, cap refusal — which must SURFACE, never fall back to a
// channel that lacks the semantics (thin would happily return binary text).
type ProtoError struct{ Code, Message string }

func (e *ProtoError) Error() string { return e.Code + ": " + e.Message }

// IsTransportErr distinguishes channel failures (fall back to thin is
// correct) from typed policy failures (falling back would bypass D-08/D-07).
func IsTransportErr(err error) bool {
	if _, ok := err.(*ProtoError); ok {
		return false
	}
	if _, ok := err.(*protocol.ProtoError); ok {
		return false // typed envelope = policy, not transport
	}
	return true
}

// FileReadViaProtocol reads a file through the companion (T9 routing):
// returns decoded text + the durable fact. Typed errors propagate so the
// caller can fall back to thin explicitly (never silently). Text-only
// contract: image binaries are refused by the companion when allow_image
// is absent.
func (c *CompanionClient) FileReadViaProtocol(ctx context.Context, path string) (string, bool, error) {
	raw, durable, err := c.fileReadRaw(ctx, path, false)
	if err != nil {
		return "", false, err
	}
	if file.IsBinary(raw) {
		return "", false, file.ErrBinary
	}
	return string(file.DecodeText(raw)), durable, nil
}

// FileReadBytesViaProtocol is the image-aware companion read: asks the
// companion to let recognized image signatures through (supported or
// known-but-unsupported, so the tool can answer with advice); every other
// binary remains a typed refusal. Transport errors let the caller fall back
// to thin SFTP explicitly.
func (c *CompanionClient) FileReadBytesViaProtocol(ctx context.Context, path string) ([]byte, bool, error) {
	return c.fileReadRaw(ctx, path, true)
}

func (c *CompanionClient) fileReadRaw(ctx context.Context, path string, allowImage bool) ([]byte, bool, error) {
	params := map[string]any{"path": path}
	if allowImage {
		params["allow_image"] = true
	}
	res, err := c.Call(ctx, "file.read", params)
	if err != nil {
		return nil, false, err
	}
	b64, _ := res["b64"].(string)
	raw, derr := base64.StdEncoding.DecodeString(b64)
	if derr != nil {
		return nil, false, fmt.Errorf("file.read: b64 decode: %w", derr)
	}
	durable, _ := res["durable"].(bool)
	return raw, durable, nil
}

// FileTailViaProtocol reads the last ≤maxBytes bytes of a capture file
// through the companion (task 472d263d, D-39): bounded tail for the
// async_read capture branch. The server clamps max_bytes and enforces the
// procs/out-*.log containment whitelist (C-15) — this side just sends.
func (c *CompanionClient) FileTailViaProtocol(ctx context.Context, path string, maxBytes int64) ([]byte, error) {
	res, err := c.Call(ctx, "file.tail", map[string]any{"path": path, "max_bytes": maxBytes})
	if err != nil {
		return nil, err
	}
	b64, _ := res["b64"].(string)
	raw, derr := base64.StdEncoding.DecodeString(b64)
	if derr != nil {
		return nil, fmt.Errorf("file.tail: b64 decode: %w", derr)
	}
	return raw, nil
}

// FileWriteViaProtocol writes through the companion (normalized on arrival
// server-side by pkg/file-equivalent semantics — the wire is bytes).
func (c *CompanionClient) FileWriteViaProtocol(ctx context.Context, path, content string) (bool, error) {
	res, err := c.Call(ctx, "file.write", map[string]any{
		"path": path, "b64": base64.StdEncoding.EncodeToString([]byte(content))})
	if err != nil {
		return false, err
	}
	durable, _ := res["durable"].(bool)
	return durable, nil
}

// FilePatchViaProtocol applies old→new on the companion (read-modify-write
// happens target-side — the file text never crosses the wire twice).
func (c *CompanionClient) FilePatchViaProtocol(ctx context.Context, path, oldS, newS string, all bool) (int, error) {
	res, err := c.Call(ctx, "file.patch", map[string]any{
		"path": path, "old": oldS, "new": newS, "all": all})
	if err != nil {
		return 0, err
	}
	n, _ := res["replacements"].(float64)
	return int(n), nil
}

// FileSearchViaProtocol runs the search ON THE TARGET (truth T5): the
// daemon executes rg→grep locally; only match lines cross the wire.
// FileSearchQuery is the public search request (unexported types in public
// signatures are unusable — code-quality m2).
type FileSearchQuery struct {
	Root     string
	Pattern  string
	FileGlob string
	Limit    int
	Mode     string // "content" (default) | "files"
}

func (c *CompanionClient) FileSearchViaProtocol(ctx context.Context, p FileSearchQuery) (string, string, error) {
	res, err := c.Call(ctx, "file.search", map[string]any{
		"root": p.Root, "pattern": p.Pattern, "glob": p.FileGlob, "limit": p.Limit, "mode": p.Mode})
	if err != nil {
		return "", "", err
	}
	matches, _ := res["matches"].(string)
	diag, _ := res["diagnostics"].(string)
	return matches, diag, nil
}

// Close releases the channel (machine shutdown path).
func (c *CompanionClient) Close() error {
	c.mu.Lock()
	conn := c.conn
	c.conn, c.br = nil, nil
	c.mu.Unlock()
	if conn != nil {
		return conn.Close()
	}
	return nil
}

// sshPipeConn adapts an `ssh -W` process's stdio to net.Conn semantics
// (protocol codec needs Read/Write/Close; deadlines are best-effort).
type sshPipeConn struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	done   chan struct{}
	once   sync.Once
}

func (p *sshPipeConn) Read(b []byte) (int, error)  { return p.stdout.Read(b) }
func (p *sshPipeConn) Write(b []byte) (int, error) { return p.stdin.Write(b) }

// net.Conn deadline methods: no real deadlines over a process pipe — the
// protocol layer enforces its own via context/goroutine timeouts.
func (p *sshPipeConn) LocalAddr() net.Addr                { return pipeAddr{} }
func (p *sshPipeConn) RemoteAddr() net.Addr               { return pipeAddr{} }
func (p *sshPipeConn) SetDeadline(t time.Time) error      { return nil }
func (p *sshPipeConn) SetReadDeadline(t time.Time) error  { return nil }
func (p *sshPipeConn) SetWriteDeadline(t time.Time) error { return nil }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "ssh-pipe" }
func (pipeAddr) String() string  { return "ssh-pipe" }

func (p *sshPipeConn) Close() error {
	var err error
	p.once.Do(func() {
		_ = p.stdin.Close()
		_ = p.cmd.Process.Kill()
		select {
		case <-p.done:
		case <-time.After(2 * time.Second):
		}
		err = p.stdout.Close()
	})
	return err
}

func tailErr(err error, n int) string {
	if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
		s := string(ee.Stderr)
		if len(s) > n {
			s = s[len(s)-n:]
		}
		return s
	}
	return err.Error()
}
