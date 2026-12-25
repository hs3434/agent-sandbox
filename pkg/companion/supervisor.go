package companion

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// ProcState is the supervisor's handle row state (D-21 tri-state on the
// terminal side; running while the process lives).
const (
	ProcRunning  = "running"
	ProcExited   = "exited"
	ProcSignaled = "signaled"
	ProcUnknown  = "exit_unknown"
)

// ProcTableCap is the D-24 hard cap: the 257th CONCURRENT async gets a typed
// refusal — fd exhaustion must be impossible by construction. Terminal rows
// don't count; they GC after RetentionWindow.
const ProcTableCap = 256

// RetentionWindow is how long terminal rows stay queryable (wait/read) before
// the GC deletes map entry + disk file. Long enough for any realistic poll,
// short enough that a long-lived daemon stays bounded.
const RetentionWindow = 10 * time.Minute

// DefaultCaptureRetentionHours is the capture sweep window when the
// handshake carries no value (bare manual server start, task 472d263d D-38).
const DefaultCaptureRetentionHours = 24

// Proc is one supervised process row (disk-backed format, D-23: the table
// survives companion restarts — every field round-trips through JSON).
type Proc struct {
	HandleID  string `json:"handle_id"`
	RequestID string `json:"request_id"` // D-19 idempotency key
	PGID      int    `json:"pgid"`
	Cmd       string `json:"cmd"`
	State     string `json:"state"` // running | exited(N) | signaled(N) | exit_unknown
	StartedAt string `json:"started_at"`
	ExitedAt  string `json:"exited_at,omitempty"`
	OwnerMach string `json:"owner_machine,omitempty"` // which sandboxd declared it
}

// Terminal describes an honest death (never a fabricated 0).
type Terminal struct {
	Code int    // meaningful when Exited
	Sig  int    // meaningful when Signaled
	Kind string // exited | signaled | exit_unknown
}

// Supervisor is the D-06 single loop: one reaper goroutine, one process
// table, batch probes. All state transitions go through the mutex — the
// loop, RPC handlers, and boot rescan are the only writers.
type Supervisor struct {
	mu          sync.Mutex
	procs       map[string]*Proc // handle_id → row
	killMarks   map[string]bool  // Kill intent markers (memory-only, D-21 honesty)
	dir         string           // disk-backed table dir (D-23)
	dead        []func(handleID string, terminal string)
	once        sync.Once
	stop        chan struct{}
	stopOnce    sync.Once
	loopDone    chan struct{}
	exitFileFor func(handleID string) string // wrapper exit file path (nil = no wrapper)
	ttl         time.Duration
	ttlFire     func(why string)

	// capture sweep (task 472d263d, D-38/R3-1): window arrives via the
	// handshake (the server keeps no config file); 0 = default 24h.
	captureRetentionHours int
	sweptCount            int64 // lifetime deleted-capture counter (audit piggyback)
	lastConnAt            time.Time
}

// NewSupervisor opens (or re-scans) the disk-backed table under dir.
// Boot rescan (D-23): every `running` row is probed against /proc truth;
// dead-at-boot rows land exit_unknown — the companion restart never
// fabricates a code it did not observe.
func NewSupervisor(dir string) (*Supervisor, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	sLoopDone := make(chan struct{})
	close(sLoopDone) // "not started" state: Stop() join returns immediately
	s := &Supervisor{procs: map[string]*Proc{}, killMarks: map[string]bool{}, dir: dir, stop: make(chan struct{}), loopDone: sLoopDone, captureRetentionHours: DefaultCaptureRetentionHours}
	s.exitFileFor = s.ExitFilePath
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var p Proc
		if jsonUnmarshal(data, &p) != nil || p.HandleID == "" {
			continue // torn row: skip, never crash boot
		}
		if p.State == ProcRunning {
			// generation sweep (operator ruling 2026-12-23, refined
			// 2026-12-24 — kill-then-judge WITHOUT cross-generation pid
			// trust): the new generation does NOT adopt the old one's
			// children, but it also must NOT kill by recorded pgid — that
			// pid is the OLD generation's kernel identity. On windows the
			// job died with the old daemon (KILL_ON_JOB_CLOSE), so the
			// tree is ALREADY gone and the pid number may have been
			// recycled by an innocent process — a raw-pid kill here is a
			// wrong-kill. On unix the pid may equally be reused after
			// wraparound. So: NO kill based on inherited identity. Judge
			// only — exit_unknown ("the old generation's exit code died
			// with it") — and leave termination to the dead generation's
			// own guarantees (windows: job close; unix: graceful-exit
			// kill-all) or the operator.
			p.State = ProcUnknown
			p.ExitedAt = now()
			s.procs[p.HandleID] = &p
			s.persist(&p)
		} else {
			s.procs[p.HandleID] = &p
		}
	}
	return s, nil
}

// SetTTL arms the idle-exit gate (F8): the daemon may retire itself only
// when BOTH conditions hold — no sandboxd connection alive AND an empty
// process table. A running handle vetoes exit (TTL never orphans work).
func (s *Supervisor) SetTTL(d time.Duration, onExpire func(why string)) {
	s.mu.Lock()
	s.ttl = d
	s.ttlFire = onExpire
	if s.lastConnAt.IsZero() {
		s.lastConnAt = time.Now() // born idle: the window starts at arm time
	}
	s.mu.Unlock()
}

// NoteConn marks connection liveness (server calls on accept/serve; the
// gate reads the timestamp — liveness is a heartbeat, not a counter race).
func (s *Supervisor) NoteConn() {
	s.mu.Lock()
	s.lastConnAt = time.Now()
	s.mu.Unlock()
}

// gcTerminal deletes terminal rows older than the retention window (bounded
// memory + disk for a long-lived daemon; D-24's other half) and sweeps
// expired capture files (task 472d263d, D-38): procs/out-*.log older than
// the handshake-delivered window. C-14: files of running handles are
// exempt — a zero-output long job must not lose its (future) output, and
// Windows can't unlink an open file anyway (silent no-op = unbounded
// growth). C-13: the sweep count piggybacks to the daemon for audit via
// SweptCaptures().
func (s *Supervisor) gcTerminal() {
	cutoff := time.Now().Add(-RetentionWindow)
	s.mu.Lock()
	var doomed []string
	for id, p := range s.procs {
		if p.State == ProcRunning {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, p.ExitedAt); err == nil && t.Before(cutoff) {
			doomed = append(doomed, id)
		}
	}
	for _, id := range doomed {
		delete(s.procs, id)
		delete(s.killMarks, id) // m4: prune kill intent with the row
	}
	// capture sweep (D-38): window = handshake hours (0 → default), age =
	// mtime, running handles exempt (C-14).
	retention := s.captureRetentionHours
	if retention <= 0 {
		retention = DefaultCaptureRetentionHours
	}
	capCutoff := time.Now().Add(-time.Duration(retention) * time.Hour)
	running := map[string]bool{}
	for id, p := range s.procs {
		if p.State == ProcRunning {
			running[id] = true
		}
	}
	var capDoomed []string
	entries, _ := os.ReadDir(s.dir)
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "out-") || !strings.HasSuffix(name, ".log") {
			continue
		}
		handleID := strings.TrimSuffix(strings.TrimPrefix(name, "out-"), ".log")
		if running[handleID] {
			continue // C-14: live handle keeps its capture
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		if fi.ModTime().Before(capCutoff) {
			capDoomed = append(capDoomed, name)
		}
	}
	s.mu.Unlock()
	for _, id := range doomed {
		_ = os.Remove(filepath.Join(s.dir, id+".json"))
		_ = os.Remove(filepath.Join(s.dir, "exit-"+id)) // wrapper file too
	}
	for _, name := range capDoomed {
		if os.Remove(filepath.Join(s.dir, name)) == nil {
			s.mu.Lock()
			s.sweptCount++
			s.mu.Unlock()
		}
	}
}

// SetCaptureRetentionHours installs the handshake-delivered sweep window
// (task 472d263d, D-38/R3-1). Called per connection accept — the next gc
// tick picks it up. ≤0 keeps the default.
func (s *Supervisor) SetCaptureRetentionHours(hours int) {
	if hours <= 0 {
		return
	}
	s.mu.Lock()
	s.captureRetentionHours = hours
	s.mu.Unlock()
}

// SweptCaptures returns the lifetime deleted-capture count (C-13: the
// daemon reads this to land the capture_sweep audit line — the companion
// has no audit bus of its own).
func (s *Supervisor) SweptCaptures() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sweptCount
}

// ttlCheckTick is the reaper-loop entry (exported state guarded here).
func (s *Supervisor) ttlCheckTick() { s.ttlCheck() }

// ttlCheck runs each reaper tick: expired idle + empty table → fire once.
func (s *Supervisor) ttlCheck() {
	s.mu.Lock()
	fire := s.ttl > 0 && s.ttlFire != nil &&
		time.Since(s.lastConnAt) > s.ttl &&
		len(s.runningProcsLocked()) == 0
	s.mu.Unlock()
	if fire {
		s.mu.Lock()
		fn := s.ttlFire
		s.ttlFire = nil // once
		s.mu.Unlock()
		if fn != nil {
			fn("idle")
		}
	}
}

func (s *Supervisor) runningProcsLocked() []string {
	var out []string
	for _, p := range s.procs {
		if p.State == ProcRunning {
			out = append(out, p.HandleID)
		}
	}
	return out
}

// Start runs the reaper loop (one goroutine for the whole table — D-06's
// whole point: O(1) traffic vs per-handle observers).
func (s *Supervisor) Start() {
	s.once.Do(func() {
		s.loopDone = make(chan struct{}) // un-close the constructor's stub: Stop now JOINS
		go func() {
			defer close(s.loopDone) // Stop() joins on this — no post-stop writes
			tick := time.NewTicker(500 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-s.stop:
					return
				case <-tick.C:
					s.reapBatch()
					s.gcTerminal()
					s.ttlCheckTick()
				}
			}
		}()
	})
}

// Stop halts the loop (daemon shutdown).
// Stop signals the loop and JOINS it (a caller tearing down the temp dir
// must not race the reaper's final persist).
func (s *Supervisor) Stop() {
	s.stopOnce.Do(func() { close(s.stop) })
	<-s.loopDone // closed at construction (never started) or by loop exit (joined)
}

// KillAllRunning terminates every RUNNING child using THIS generation's
// own kernel identities (operator ruling 2026-12-24: "the old generation
// kills all its children itself, then updates"): windows — TerminateJobObject
// through the in-memory job registry (no raw-pid fallback: an unregistered
// pid is not ours to kill); unix — SIGKILL the forked process groups. The
// row states are LEFT to the reaper/next-boot sweep (kills land async on
// windows; judging here would race the dying children). Called on graceful
// shutdown so a deploy swap never leaves children to be misjudged by the
// next generation (the boot sweep never kills by inherited pgid — the pid
// number may belong to an innocent recycled process).
func (s *Supervisor) KillAllRunning() {
	s.mu.Lock()
	type victim struct {
		handleID string
		pgid     int
	}
	var doomed []victim
	for id, p := range s.procs {
		if p.State == ProcRunning {
			doomed = append(doomed, victim{id, p.PGID})
			s.killMarks[id] = true // mark-before-kill (R2-7) — reaper reads intent
		}
	}
	s.mu.Unlock()
	for _, v := range doomed {
		_ = killProcFamily(v.pgid) // windows: job registry (safe); unix: -pgid
	}
}

// OnDead registers the death-notification callback (events push).
func (s *Supervisor) OnDead(fn func(handleID string, terminal string)) {
	s.mu.Lock()
	s.dead = append(s.dead, fn)
	s.mu.Unlock()
}

// ExecAsync registers a new process row. The CALLER forks; the supervisor
// only records + reaps. Idempotency (D-19): same request-id within the
// table's lifetime returns the existing handle — retry can never fork twice.
func (s *Supervisor) ExecAsync(requestID, cmd, ownerMachine string, pgid int) (handleID string, existed bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if requestID != "" {
		for _, p := range s.procs {
			if p.RequestID == requestID {
				return p.HandleID, true, nil
			}
		}
	}
	if len(s.runningProcsLocked()) >= ProcTableCap {
		// D-24 typed refusal: legible failure, not resource collapse
		return "", false, fmt.Errorf("process table full (%d): typed cap refused, batch jobs need a config bump", ProcTableCap)
	}
	handleID = fmt.Sprintf("cp-%d", time.Now().UnixNano())
	p := &Proc{
		HandleID:  handleID,
		RequestID: requestID,
		PGID:      pgid,
		Cmd:       cmd,
		State:     ProcRunning,
		StartedAt: now(),
		OwnerMach: ownerMachine,
	}
	s.procs[handleID] = p
	return handleID, false, s.persist(p)
}

// Wait resolves a handle's current truth (running → nil state pending).
func (s *Supervisor) Wait(handleID string) (*Proc, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.procs[handleID]
	if !ok {
		return nil, false
	}
	cp := *p
	return &cp, true
}

// ExitFilePath returns the wrapper exit file for a handle (server wires it
// into exitFileFor at construction — one path discipline, two consumers).
func (s *Supervisor) ExitFilePath(handleID string) string {
	return filepath.Join(s.dir, "exit-"+handleID)
}

// Forensics assembles the post-mortem facts for one handle (2026-12-24:
// spawn-then-instant-death went exit_unknown with no WHY — same command
// reproduced healthy 4/4 afterwards). Read-only, lock-consistent: the row's
// lifecycle fields, whether the wrapper exit file exists, whether a kill
// intent was marked, and the last bytes of the capture log (wrapper/shell
// crashes leave their stderr there). The daemon-side OnDead hook logs this
// whenever a verdict is exit_unknown — next incident carries its evidence.
func (s *Supervisor) Forensics(handleID string) map[string]any {
	s.mu.Lock()
	p, ok := s.procs[handleID]
	var started, exited, state, cmd string
	var pgid int
	if ok {
		started, exited, state, cmd = p.StartedAt, p.ExitedAt, p.State, p.Cmd
		pgid = p.PGID
	}
	marked := s.killMarks[handleID]
	s.mu.Unlock()

	out := map[string]any{"handle_id": handleID}
	if !ok {
		out["row"] = "absent" // pre-ledger or already GC'd: say so
		return out
	}
	out["state"] = state
	out["pgid"] = pgid
	out["cmd"] = cmd
	out["started_at"] = started
	out["exited_at"] = exited
	if t, err := time.Parse(time.RFC3339, started); err == nil && exited != "" {
		if te, err2 := time.Parse(time.RFC3339, exited); err2 == nil {
			out["lifetime_ms"] = te.Sub(t).Milliseconds()
		}
	}
	exitPath := s.ExitFilePath(handleID)
	if _, err := os.Stat(exitPath); err != nil {
		out["exit_file"] = "absent"
	} else if data, err := os.ReadFile(exitPath); err == nil {
		out["exit_file"] = strings.TrimSpace(string(data))
	} else {
		out["exit_file"] = "unreadable"
	}
	out["kill_marked"] = marked
	// capture tail: stdout+stderr of the wrapper (D-41) — a crashing shell
	// or a failing inline command leaves its last words here
	capPath := filepath.Join(s.dir, "out-"+handleID+".log")
	if data, err := os.ReadFile(capPath); err == nil && len(data) > 0 {
		const tail = 512
		if len(data) > tail {
			data = data[len(data)-tail:]
		}
		out["capture_tail"] = strings.TrimSpace(string(data))
	}
	return out
}

// SetPGID backfills the group leader pid after the fork (ExecAsync reserves
// the row first so the cap + idempotency gates see the allocation).
func (s *Supervisor) SetPGID(handleID string, pgid int) {
	s.mu.Lock()
	if p, ok := s.procs[handleID]; ok {
		p.PGID = pgid
	}
	s.mu.Unlock()
	// persist the correction (boot rescan reads pgid)
	s.mu.Lock()
	p, ok := s.procs[handleID]
	s.mu.Unlock()
	if ok {
		_ = s.persist(p)
	}
}

// Remove rolls back a reserved row (fork failed — a processless row would
// make the ledger lie about capacity).
func (s *Supervisor) Remove(handleID string) {
	s.mu.Lock()
	delete(s.procs, handleID)
	delete(s.killMarks, handleID)
	s.mu.Unlock()
	_ = os.Remove(filepath.Join(s.dir, handleID+".json"))
}

// KillByPgid finds the row owning this pgid (cross-axis kill vocabulary).
func (s *Supervisor) KillByPgid(pgid int) error {
	s.mu.Lock()
	var handleID string
	for id, p := range s.procs {
		if p.PGID == pgid {
			handleID = id
			break
		}
	}
	s.mu.Unlock()
	if handleID == "" {
		return fmt.Errorf("no handle owns pgid %d", pgid)
	}
	return s.Kill(handleID)
}

// Kill terminates the handle's process family (platformproc abstraction —
// D-32: unix = process group SIGKILL, windows = Job Object terminate).
// Identity guard: the row's pgid must be an identity the daemon forked
// itself (recorded at ExecAsync); pgids ≤ 1 are refused outright. A full
// starttime comparison lands with the pidfd endgame (D-05) — today the
// fork-origin invariant is the guard.
//
// mark-before-kill lives HERE (task 472d263d, R2-7), not in the RPC
// handler: every kill path (handle- and pgid-addressed) must mark before
// the signal — SIGKILL-equivalent termination leaves no wrapper trace, so
// the reaper resolves the row from the kill-intent marker; a mark that
// lands after the signal loses the race against the 500ms tick and the
// death event lies exit_unknown. The handler's ClearKilledByUs on error
// keeps a failed kill from mislabeling a later natural death.
func (s *Supervisor) Kill(handleID string) error {
	s.mu.Lock()
	p, ok := s.procs[handleID]
	if ok {
		s.killMarks[handleID] = true // mark-before-kill (R2-7)
	}
	// State must be read under the lock: reapBatch writes State
	// concurrently; an unlocked read here is a data race (caught by -race
	// in TestTTLBlockedByRunningProc — Kill vs the reaper tick).
	state := ProcUnknown
	if ok {
		state = p.State
	}
	s.mu.Unlock()
	if !ok {
		return fmt.Errorf("handle %q unknown", handleID)
	}
	if state != ProcRunning {
		return fmt.Errorf("handle %q already terminal (%s)", handleID, state)
	}
	if !pidAlive(p.PGID) {
		return fmt.Errorf("handle %q: process %d gone (reaper will resolve the terminal state)", handleID, p.PGID)
	}
	return killProcFamily(p.PGID)
}

// List returns all rows (sessions.list — L5 reattach's data source).
func (s *Supervisor) List() []Proc {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Proc, 0, len(s.procs))
	for _, p := range s.procs {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt < out[j].StartedAt })
	return out
}

// reapBatch probes every running row once per tick (batch, not per-handle).
func (s *Supervisor) reapBatch() {
	// Snapshot running candidates under lock; wrapper-file reads + persists
	// happen OUTSIDE s.mu (disk I/O under the lock stalls every RPC — m3).
	// killMarks still reads inline in phase 1: pure map lookup, no I/O.
	s.mu.Lock()
	var cands []*Proc
	for _, p := range s.procs {
		// Reservation window (2026-12-25 forensics): ExecAsync allocates the
		// row with PGID 0; the fork + SetPGID happen right after in the
		// handler. A reaper tick landing in between used to call
		// pidAlive(0)=false and judge the fresh row exit_unknown —
		// forensics line: lifetime_ms 4, pgid 0, process actually spawned
		// right after (the original "spawn-instant-death" mystery).
		// PGID<=1 is never a real child process group: not probeable yet.
		if p.State == ProcRunning && p.PGID > 1 && !pidAlive(p.PGID) {
			cands = append(cands, p)
		}
	}
	fns := make([]func(string, string), len(s.dead))
	copy(fns, s.dead)
	s.mu.Unlock()

	type done struct {
		id, state string
	}
	var dones []done
	for _, p := range cands {
		// Terminal truth resolution order (D-21): wrapper exit file first
		// (the child recorded its own code), then our kill-intent marker
		// (signaled), then honest unknown.
		s.mu.Lock()
		marked := s.killMarks[p.HandleID]
		s.mu.Unlock()
		state := ProcUnknown
		if term := s.readWrapperExit(p.HandleID); term != "" { // disk I/O, lock-free
			state = term
		} else if marked {
			state = ProcSignaled
		}
		s.mu.Lock()
		if cur, ok := s.procs[p.HandleID]; ok && cur.State == ProcRunning {
			cur.State = state
			cur.ExitedAt = now()
			dones = append(dones, done{p.HandleID, state})
			s.persist(cur)
		}
		s.mu.Unlock()
	}
	for _, d := range dones {
		for _, fn := range fns {
			fn(d.id, d.state)
		}
	}
}

// MarkKilledByUs records the intent marker.
func (s *Supervisor) MarkKilledByUs(handleID string) {
	s.mu.Lock()
	s.killMarks[handleID] = true
	s.mu.Unlock()
}

// ClearKilledByUs retracts a kill-intent mark whose kill failed (task
// 472d263d mark-before-kill): without this, a failed kill leaves the mark
// up and a later natural death is misattributed as signaled-by-us.
func (s *Supervisor) ClearKilledByUs(handleID string) {
	s.mu.Lock()
	delete(s.killMarks, handleID)
	s.mu.Unlock()
}

// readWrapperExit maps the wrapper file to a terminal state string:
// "7" → exited(7); "sig:9" → signaled(9); missing/garbage → "" (fall through).
func (s *Supervisor) readWrapperExit(handleID string) string {
	if s.exitFileFor == nil {
		return ""
	}
	data, err := os.ReadFile(s.exitFileFor(handleID))
	if err != nil {
		return ""
	}
	out := strings.TrimSpace(string(data))
	if strings.HasPrefix(out, "sig:") {
		return ProcSignaled + "(" + strings.TrimPrefix(out, "sig:") + ")"
	}
	if isDigitsStr(out) {
		return "exited(" + out + ")"
	}
	return ""
}

func isDigitsStr(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// persist writes one row atomically (tmp+rename in-table-dir).
func (s *Supervisor) persist(p *Proc) error {
	data := jsonMarshal(p)
	tmp := filepath.Join(s.dir, p.HandleID+".tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(s.dir, p.HandleID+".json"))
}

// pidAlive is platformproc's liveness probe (os-specific; see
// proc_unix.go / proc_windows.go). Kept here as the single call site shape.

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

// jsonMarshal/jsonUnmarshal isolate the encoding dependency (test doubles).
func jsonMarshal(v any) []byte {
	data, _ := json.Marshal(v)
	return data
}

func jsonUnmarshal(data []byte, v any) error { return json.Unmarshal(data, v) }
