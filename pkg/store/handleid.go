package store

import (
	"regexp"
	"strings"

	"github.com/hs3434/agent-sandbox/pkg/resource"
)

// handle id grammars (spec C-1): the three id families async_read accepts.
// Anything else is agent-supplied noise and never touches the filesystem.
var (
	reExecID  = regexp.MustCompile(`^[0-9a-f]{64}$`)     // docker exec instance id
	reShellID = regexp.MustCompile(`^shell:[0-9a-z-]+$`) // persistent session pseudo-handle (sh-<unixnano>)
	reBldID   = regexp.MustCompile(`^bld-[0-9a-z]{8,}$`) // platform-generated build handle
	reCpID    = regexp.MustCompile(`^cp-[0-9]{8,}$`)     // companion-axis async handle
)

// ValidHandleID reports whether id matches one of the four handle grammars.
// async_read validates BEFORE any filesystem touch (spec C-1: the id flows
// into .outputs/<id>.log path construction — agent-supplied input).
func ValidHandleID(id string) bool {
	return reExecID.MatchString(id) || reShellID.MatchString(id) || reBldID.MatchString(id) || reCpID.MatchString(id)
}

// IsShellHandle reports whether id addresses a persistent session.
func IsShellHandle(id string) bool {
	return strings.HasPrefix(id, "shell:")
}

// ListAllHandles returns every handle row across all envs (async_list reads
// the ledger here — the point-lookup era had no way back to a forgotten id).
func (s *Store) ListAllHandles() ([]Handle, error) {
	rows, err := s.db.Query(
		`SELECT id, env_id, pgid, cmd, state, exit_reason, backend, created_at, shown
		 FROM handles ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Handle
	for rows.Next() {
		var h Handle
		var env string
		var shown int
		if err := rows.Scan(&h.ID, &env, &h.PGID, &h.Cmd, &h.State, &h.ExitReason, &h.ExeEnv, &h.CreatedAt, &shown); err != nil {
			return nil, err
		}
		h.EnvID = resource.ResourceID(env)
		h.Shown = shown != 0
		out = append(out, h)
	}
	return out, rows.Err()
}

// MarkHandlesShown flips the one-time-display flag for the given rows
// (operator ruling 2026-12-24: a non-running row surfaces ONCE in the
// live async_list view, then suppresses until it runs again).
func (s *Store) MarkHandlesShown(ids []string) {
	if len(ids) == 0 {
		return
	}
	for _, id := range ids {
		_, _ = s.db.Exec(`UPDATE handles SET shown = 1 WHERE id = ?`, id)
	}
}

// ClearShown resets the flag for a machine's rows (bridge-up / work-op
// wake / machine_connect: re-online → the row may surface again).
func (s *Store) ClearShown(envID resource.ResourceID) {
	_, _ = s.db.Exec(`UPDATE handles SET shown = 0 WHERE env_id = ?`, string(envID))
}
