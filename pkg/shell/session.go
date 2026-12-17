package shell

import (
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hs3434/agent-sandbox/pkg/file"
)

// Session is a persistent shell on the target: one long-lived process with
// stdin/stdout pipes. Commands are framed by unique markers (no PTY, no
// prompt scraping) — the drain goroutine watches for the END marker to know
// a command finished and to read its exit code.
//
// This ports the Python predecessor's shell-session design (ShellSession
// + marker framing); the interactive write_stdin half is deliberately NOT
// ported (AD-025: unknown-time stdin interaction is a REPL anti-pattern).
type Session struct {
	ID      string
	Env     string // target selector: env name or machine name
	Dialect Dialect

	write func(data []byte) error // feed the session's stdin
	close func()                  // tear the process down

	mu        sync.Mutex
	pending   string        // marker awaiting its END frame
	count     int           // sends so far (marker uniqueness)
	head      strings.Builder    // output head — capped (bounded memory)
	headDone  bool               // head full → everything goes to tail only
	tail      []string           // output tail — capped line deque
	tailBytes int                // tail byte budget accounting
	exitCode  int           // exit code from the last completed command
	done      chan struct{} // closed when the pending command's marker arrived
	closed    bool
	state     string          // ready | terminated
	deathHook func(id string) // fired once on drain exit (unexpected death, not Close)
}

// Bounded-output model (Python parity: shell head_size/tail_size, 50KB
// each): a hung command spraying output can no longer grow the session
// without limit — head keeps the opening bytes (command echo, first
// errors), tail keeps the latest bytes (where hang diagnostics live),
// the middle is dropped. Both caps are compile-time constants: sessions
// are per-user runtime objects, not config surface (AD-026 keeps config
// minimal); revisit only with a real operator demand.
const (
	headCap = 50 * 1024
	tailCap = 50 * 1024
)

// NewSession wires a session to transport-level pipes.
func NewSession(id, env string, d Dialect, stdin func([]byte) error, stdout io.Reader, teardown func()) *Session {
	s := &Session{
		ID:      id,
		Env:     env,
		Dialect: d,
		write:   stdin,
		close:   teardown,
		state:   "ready",
		done:    make(chan struct{}),
	}
	go s.drain(stdout)
	return s
}

// OnDeath registers the unexpected-death callback (spec D-33): fires when
// the drain goroutine exits with the session not explicitly Closed —
// orchestrator turns this into an audit event so piggyback delivers it.
// One-shot semantics: the drain exit path guards with closed-before-hook.
func (s *Session) OnDeath(fn func(id string)) {
	s.mu.Lock()
	s.deathHook = fn
	s.mu.Unlock()
}

// storeOutput appends one chunk under the head/tail caps. Caller holds mu.
func (s *Session) storeOutput(chunk string) {
	if chunk == "" {
		return
	}
	if !s.headDone {
		room := headCap - s.head.Len()
		if room > 0 {
			if len(chunk) <= room {
				s.head.WriteString(chunk)
				return
			}
			s.head.WriteString(chunk[:room])
			chunk = chunk[room:]
		}
		s.headDone = true
	}
	// tail: keep the LAST tailCap bytes (whole lines preferred — drop from
	// the front of the deque until the budget fits)
	s.tail = append(s.tail, chunk)
	s.tailBytes += len(chunk)
	for s.tailBytes > tailCap && len(s.tail) > 1 {
		s.tailBytes -= len(s.tail[0])
		s.tail = s.tail[1:]
	}
}

// joined returns the bounded view: head + elision marker + tail. Caller
// holds mu.
func (s *Session) joined() string {
	if !s.headDone {
		return s.head.String()
	}
	return s.head.String() + "\n...[output truncated]...\n" + strings.Join(s.tail, "")
}

// Snapshot returns the accumulated residual output WITHOUT clearing it
// (spec C-5: pseudo-handle reads are non-destructive — re-reads are stable,
// and a timed-out Send's late marker can never steal lines from a read).
func (s *Session) Snapshot() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.joined()
}

var (
	markerStartRe = regexp.MustCompile(`__SB_START_[0-9a-f]+__\n?`)
	markerEndRe   = regexp.MustCompile(`__SB_END_([0-9a-f]+)__:(\d+)`)
	ansiRe        = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)
)

// drain reads the session's stdout forever, watching for END markers.
// Output bytes decode through the four-level text detector: a Windows
// target emits in its console codepage (GBK on zh-CN), not UTF-8 — the
// naive string(buf) cast mangled every non-ASCII byte. The detector is
// byte-safe for ASCII (passthrough) and recovers GBK/UTF-8/UTF-16 text.
// A multi-byte sequence split across Read chunks decodes as two chunks;
// at 32KB boundaries this is a cosmetic edge, and the marker grammar
// (pure ASCII) is immune.
func (s *Session) drain(r io.Reader) {
	buf := make([]byte, 32*1024)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			s.consume(string(file.DecodeText(buf[:n])))
		}
		if err != nil {
			s.mu.Lock()
			unexpected := !s.closed // Close() already marked: userland teardown, not death
			s.state = "terminated"
			s.closed = true
			// a pending command ends with whatever we have (process died)
			if s.pending != "" {
				select {
				case <-s.done:
				default:
					close(s.done)
				}
			}
			hook := s.deathHook
			s.mu.Unlock()
			if unexpected && hook != nil {
				hook(s.ID) // orchestrator → audit → piggyback (spec D-33)
			}
			return
		}
	}
}

// consume strips framing noise and updates pending state.
func (s *Session) consume(chunk string) {
	chunk = ansiRe.ReplaceAllString(chunk, "")
	s.mu.Lock()
	defer s.mu.Unlock()

	if m := markerEndRe.FindStringSubmatch(chunk); m != nil && m[1] == s.pending {
		// text before the marker on the same line belongs to the payload
		before := chunk[:strings.Index(chunk, "__SB_END_"+m[1]+"__")]
		s.storeOutput(before)
		fmt.Sscanf(m[2], "%d", &s.exitCode)
		s.pending = ""
		select {
		case <-s.done:
		default:
			close(s.done)
		}
		return
	}
	s.storeOutput(chunk)
}

// Send runs one command inside the session and blocks until its END marker
// (or timeout). The session's state (cwd, exports, background jobs) persists
// across sends — that is the point of the session.
func (s *Session) Send(cmd string, timeout time.Duration) (output string, exitCode int, err error) {
	s.mu.Lock()
	if s.closed || s.state == "terminated" {
		s.mu.Unlock()
		return "", 130, fmt.Errorf("session %s terminated", s.ID)
	}
	if s.pending != "" {
		s.mu.Unlock()
		return "", 0, fmt.Errorf("session %s busy: another command is running", s.ID)
	}
	marker := fmt.Sprintf("%d%x", time.Now().UnixNano(), s.count)
	s.count++
	s.pending = marker
	s.head.Reset()
	s.headDone = false
	s.tail = nil
	s.tailBytes = 0
	s.exitCode = 0
	s.done = make(chan struct{})
	s.mu.Unlock()

	frame := s.Dialect.FrameCommand(cmd, marker)
	if err := s.write([]byte(frame + "\n")); err != nil {
		return "", 130, fmt.Errorf("session write: %w", err)
	}

	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	select {
	case <-s.done:
	case <-time.After(timeout):
		// expiry is a fact, not a hang: report what we have and free the
		// session for the next command (the marker may still land later —
		// its text then shows up in Read())
		s.mu.Lock()
		s.pending = ""
		out := s.joined()
		s.head.Reset()
		s.headDone = false
		s.tail = nil
		s.tailBytes = 0
		s.mu.Unlock()
		return out, 124, fmt.Errorf("session %s: command timed out after %s (session stays alive; output so far kept)", s.ID, timeout)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.joined()
	s.head.Reset()
	s.headDone = false
	s.tail = nil
	s.tailBytes = 0
	return out, s.exitCode, nil
}

// Read returns output accumulated without a pending command (e.g. from
// background jobs started inside the session).
// Health reports the session's liveness.
func (s *Session) Health() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state == "" {
		return "ready"
	}
	return s.state
}

// Close tears the session down (idempotent).
func (s *Session) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.state = "terminated"
	s.mu.Unlock()
	if s.close != nil {
		s.close()
	}
}

// Busy reports whether a command is in flight (registry health display).
func (s *Session) Busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pending != ""
}
