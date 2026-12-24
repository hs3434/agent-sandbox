// Package store persists control-plane state: the resource registry
// (name-keyed, design-spec-v3 AD-021/AD-022) and the async process handle
// ledger (spec §4.2 — data, not tools; survives daemon restarts).
//
// SQLite (pure-Go driver) is the P0 store; everything here is keyed by
// canonical ResourceID except the name-keyed registry index that makes
// same-name recreate a first-class self-healing path.
package store

import (
	"database/sql"
	"fmt"
	"strings"

	_ "modernc.org/sqlite" // pure-Go driver, no CGO

	"github.com/hs3434/agent-sandbox/pkg/resource"
)

// ErrExists marks duplicate registration (name-keyed identity conflict).
type ErrExists struct{ ID resource.ResourceID }

func (e *ErrExists) Error() string { return fmt.Sprintf("resource %q already exists", e.ID) }

// IsExists reports whether err is a duplicate-registration error.
func IsExists(err error) bool {
	_, ok := err.(*ErrExists)
	return ok
}

// Handle states for the async process ledger (spec §4.2).
const (
	HandleRunning = "running"
	HandleDead    = "dead"
	// HandleOffline marks rows whose machine connection is deliberately
	// down (parked / idle-swept, AD-041 ruling 2026-12-23): truth is
	// UNAVAILABLE, not absent — the process may or may not still be alive.
	// Offline rows are exempt from the long-run notify (ruling 3: you
	// cannot warn about work you cannot see) and from the idle sweep's
	// busy re-check (their liveness is unknowable, not asserted); the
	// parked-wake reconcile restores them to running or flips them dead.
	HandleOffline = "offline"
)

// Handle is one ledger row: an async process started via shell_exec
// (async=true). Death transitions are explicit — never silently cleaned.
type Handle struct {
	ID         string
	EnvID      resource.ResourceID
	PGID       int
	Cmd        string
	State      string
	ExitReason string
	ExeEnv     string // backend that owns the process
	CreatedAt  string // RFC3339; ledger is control-plane data, clock is platform's
	Shown      bool   // non-running rows: surfaced once in the live async_list view (cleared on re-run)
}

// Store wraps the SQLite database for registry + ledger persistence.
type Store struct {
	db *sql.DB
}

// Open creates/opens the store, applying the schema idempotently.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) migrate() error {
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS resources (
			id TEXT PRIMARY KEY,
			type TEXT NOT NULL,
			name TEXT NOT NULL,
			tenant TEXT NOT NULL,
			backend TEXT,
			status TEXT NOT NULL,
			spec TEXT,
			tags TEXT,
			owner TEXT,
			created_at TEXT NOT NULL,
			UNIQUE(tenant, type, name)
		)`,
		`CREATE TABLE IF NOT EXISTS handles (
			id TEXT PRIMARY KEY,
			env_id TEXT NOT NULL,
			pgid INTEGER NOT NULL,
			cmd TEXT,
			state TEXT NOT NULL,
			exit_reason TEXT,
			backend TEXT,
			created_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_handles_env ON handles(env_id)`,
		`CREATE TABLE IF NOT EXISTS state_doc (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			doc TEXT
		)`,
	} {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	// notification-once column (operator ruling 2026-12-24): non-running
	// rows get ONE display in the default async_list view, then suppress
	// until the row returns to running (re-online clears it). Default 0 =
	// unseen, so pre-existing rows surface once too.
	if _, err := s.db.Exec(`ALTER TABLE handles ADD COLUMN shown INTEGER NOT NULL DEFAULT 0`); err != nil && !isDupColumn(err) {
		return fmt.Errorf("migrate handles.shown: %w", err)
	}
	return nil
}

// isDupColumn matches SQLite's "duplicate column name" error (the idempotent
// re-migrate case).
func isDupColumn(err error) bool {
	return err != nil && strings.Contains(err.Error(), "duplicate column name")
}

func (s *Store) Close() error { return s.db.Close() }

// PutResource inserts a resource; duplicate (tenant,type,name) is ErrExists.
func (s *Store) PutResource(m *resource.Meta) error {
	tenant, _, name, err := splitID(m.ID)
	if err != nil {
		return err
	}
	tags, err := encodeTags(m.Tags)
	if err != nil {
		return err
	}
	spec, err := encodeSpec(m)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(
		`INSERT INTO resources (id, type, name, tenant, backend, status, spec, tags, owner, created_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?)`,
		string(m.ID), string(m.Type), name, tenant, m.Backend, string(m.Status),
		spec, tags, m.Owner, m.CreatedAt.UTC().Format(timeRFC3339))
	if isUniqueViolation(err) {
		return &ErrExists{ID: m.ID}
	}
	return err
}

// GetResource loads by canonical ID.
func (s *Store) GetResource(id resource.ResourceID) (*resource.Meta, error) {
	row := s.db.QueryRow(
		`SELECT id, type, backend, status, tags, owner, created_at, spec
		 FROM resources WHERE id = ?`, string(id))
	return scanResource(row)
}

// GetByName loads by name-keyed identity — the self-healing path
// (same name = same resource revived, AD-021).
func (s *Store) GetByName(tenant string, typ resource.Type, name string) (*resource.Meta, error) {
	row := s.db.QueryRow(
		`SELECT id, type, backend, status, tags, owner, created_at, spec
		 FROM resources WHERE tenant = ? AND type = ? AND name = ?`,
		tenant, string(typ), name)
	return scanResource(row)
}

// UpdateStatus transitions the stored status.
func (s *Store) UpdateStatus(id resource.ResourceID, status resource.Status) error {
	res, err := s.db.Exec(
		`UPDATE resources SET status = ? WHERE id = ?`, string(status), string(id))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("resource %q not found", id)
	}
	return nil
}

// ListResources returns all resources of a type.
func (s *Store) ListResources(typ resource.Type) ([]*resource.Meta, error) {
	rows, err := s.db.Query(
		`SELECT id, type, backend, status, tags, owner, created_at, spec
		 FROM resources WHERE type = ? ORDER BY created_at`, string(typ))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*resource.Meta
	for rows.Next() {
		m, err := scanResource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// RemoveResource deletes the registry row. Workdir on disk is untouched —
// purge is a separate explicit decision (workdir invariant, spec §7.0).
func (s *Store) RemoveResource(id resource.ResourceID) error {
	res, err := s.db.Exec(`DELETE FROM resources WHERE id = ?`, string(id))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("resource %q not found", id)
	}
	return nil
}

// PutHandle records a new async process handle.
func (s *Store) PutHandle(h Handle) error {
	// Terminal-state stickiness (2026-12-24 early-death ruling): a death
	// verdict can land BEFORE the spawn path's write-ahead row (the push
	// rides the events channel, concurrent with the RPC return). The early
	// verdict inserts its own dead row; when the spawn's running write then
	// arrives, the STATE stays dead — only the metadata (env/pgid/cmd/
	// backend) enriches the row. The comparison is deliberately causal (the
	// terminal row already exists for THIS handle id), never wall-clock:
	// daemon and platform clocks drift, and a timestamp race would reinvent
	// the bug on every skew.
	_, err := s.db.Exec(
		`INSERT INTO handles (id, env_id, pgid, cmd, state, exit_reason, backend, created_at)
		 VALUES (?,?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET
		   env_id=excluded.env_id, pgid=excluded.pgid, cmd=excluded.cmd, backend=excluded.backend,
		   state = CASE WHEN handles.state = 'dead' THEN handles.state ELSE excluded.state END,
		   exit_reason = CASE WHEN handles.state = 'dead' THEN handles.exit_reason ELSE excluded.exit_reason END,
		   shown = CASE WHEN handles.state <> excluded.state THEN 0 ELSE handles.shown END`,
		h.ID, string(h.EnvID), h.PGID, h.Cmd, h.State, h.ExitReason, h.ExeEnv,
		nowOr(h.CreatedAt))
	return err
}

// PutHandleDead inserts a death row for a handle the platform has never
// ledgered — the early-verdict path (death push beat the spawn write-ahead).
// The row is born terminal; the spawn path's later PutHandle enriches it
// with env/pgid/cmd while the dead state sticks (PutHandle's guard).
// INSERT OR IGNORE: a concurrent double-verdict loses the second time, the
// first row's verdict stands.
func (s *Store) PutHandleDead(id, reason string) error {
	_, err := s.db.Exec(
		`INSERT INTO handles (id, env_id, pgid, cmd, state, exit_reason, backend, created_at)
		 VALUES (?, '', 0, '', 'dead', ?, '', ?)
		 ON CONFLICT(id) DO NOTHING`,
		id, reason, nowOr(""))
	return err
}

// GetHandle loads one handle.
func (s *Store) GetHandle(id string) (*Handle, error) {
	row := s.db.QueryRow(
		`SELECT id, env_id, pgid, cmd, state, exit_reason, backend, created_at
		 FROM handles WHERE id = ?`, id)
	var h Handle
	var envID string
	if err := row.Scan(&h.ID, &envID, &h.PGID, &h.Cmd, &h.State, &h.ExitReason, &h.ExeEnv, &h.CreatedAt); err != nil {
		return nil, err
	}
	h.EnvID = resource.ResourceID(envID)
	return &h, nil
}

// MarkHandleDead transitions a handle to dead. reason carries the D-21
// terminal state ("exited(N)" | "signaled(N)" | "exit_unknown") — never a
// fabricated 0. Explicit only (spec §4.2).
func (s *Store) MarkHandleDead(id, reason string) error {
	// shown = 0: every state CHANGE re-arms the once-notice (operator
	// ruling 2026-12-24: "状态变化时清零" — the next dead/offline/running
	// state earns its own single display)
	res, err := s.db.Exec(
		`UPDATE handles SET state = 'dead', exit_reason = ?, shown = 0 WHERE id = ?`, reason, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("handle %q not found", id)
	}
	return nil
}

// MarkHandleOffline transitions a machine's running rows to offline (the
// parked window: death pushes missed, truth frozen). One SQL statement —
// the machine_disconnect / idle-sweep path flips the whole set atomically
// BEFORE the connection drops. A row already terminal stays terminal.
func (s *Store) MarkMachineOffline(envID resource.ResourceID) (int64, error) {
	res, err := s.db.Exec(
		`UPDATE handles SET state = 'offline', shown = 0
		 WHERE env_id = ? AND state = ?`, string(envID), HandleRunning)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// (MarkMachineOnline was deleted - operator ruling 2026-12-23: the
// offline-to-running flip asserted state with no evidence. Wake paths
// reconcile; the store's row-state writers are MarkMachineOffline and
// MarkHandleRunning/Offline/Dead.)

// MarkHandleOffline flips one row to offline (reconcile couldn't resolve
// its truth: daemon unreachable, probe failed, or no oracle — "truth
// unavailable" is the honest assertion, never a liveness bet).
func (s *Store) MarkHandleOffline(id string) error {
	res, err := s.db.Exec(
		`UPDATE handles SET state = 'offline', shown = 0 WHERE id = ? AND state IN (?, ?)`,
		id, HandleRunning, HandleOffline)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("handle %q not found (or already terminal)", id)
	}
	return nil
}

// MarkHandleRunning restores one row from offline to running (the reconcile
// found the process alive: daemon truth or a successful PGID probe).
func (s *Store) MarkHandleRunning(id string) error {
	// shown = 0: state change re-arms the once-notice
	res, err := s.db.Exec(
		`UPDATE handles SET state = ?, shown = 0 WHERE id = ? AND state = ?`,
		HandleRunning, id, HandleOffline)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("handle %q not found (or not offline)", id)
	}
	return nil
}

// ListRunningHandles returns running rows across all envs — the sandboxd
// restart reconciliation seed (D-06: write-ahead rows are the recovery input).
func (s *Store) ListRunningHandles() ([]Handle, error) {
	rows, err := s.db.Query(
		`SELECT id, env_id, pgid, cmd, state, exit_reason, backend, created_at
		 FROM handles WHERE state = ? ORDER BY created_at`, HandleRunning)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Handle
	for rows.Next() {
		var h Handle
		var env string
		if err := rows.Scan(&h.ID, &env, &h.PGID, &h.Cmd, &h.State, &h.ExitReason, &h.ExeEnv, &h.CreatedAt); err != nil {
			return nil, err
		}
		h.EnvID = resource.ResourceID(env)
		out = append(out, h)
	}
	return out, rows.Err()
}

// ListHandles returns all handles for an env (status reads the ledger here).
func (s *Store) ListHandles(envID resource.ResourceID) ([]Handle, error) {
	rows, err := s.db.Query(
		`SELECT id, env_id, pgid, cmd, state, exit_reason, backend, created_at
		 FROM handles WHERE env_id = ? ORDER BY created_at`, string(envID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Handle
	for rows.Next() {
		var h Handle
		var env string
		if err := rows.Scan(&h.ID, &env, &h.PGID, &h.Cmd, &h.State, &h.ExitReason, &h.ExeEnv, &h.CreatedAt); err != nil {
			return nil, err
		}
		h.EnvID = resource.ResourceID(env)
		out = append(out, h)
	}
	return out, rows.Err()
}

// ---- state doc (single-document memory, AD-012) ----

// ErrStateEmpty marks "never written" (blank-slate guidance on state_get).
var ErrStateEmpty = fmt.Errorf("state doc not written yet")

// GetStateDoc loads the single memory document (ErrStateEmpty if never put).
func (s *Store) GetStateDoc() ([]byte, error) {
	var doc sql.NullString
	err := s.db.QueryRow(`SELECT doc FROM state_doc WHERE id = 1`).Scan(&doc)
	if err == sql.ErrNoRows || (err == nil && !doc.Valid) {
		return nil, ErrStateEmpty
	}
	if err != nil {
		return nil, err
	}
	return []byte(doc.String), nil
}

// PutStateDoc replaces the single memory document wholly.
func (s *Store) PutStateDoc(doc []byte) error {
	_, err := s.db.Exec(`INSERT INTO state_doc (id, doc) VALUES (1, ?)
		ON CONFLICT(id) DO UPDATE SET doc = excluded.doc`, string(doc))
	return err
}
