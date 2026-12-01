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
		`SELECT id, env_id, pgid, cmd, state, exit_reason, backend, created_at
		 FROM handles ORDER BY created_at`)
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
