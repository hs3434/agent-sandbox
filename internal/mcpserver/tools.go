package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hs3434/agent-sandbox/pkg/audit"
	"github.com/hs3434/agent-sandbox/pkg/file"
	"github.com/hs3434/agent-sandbox/pkg/shell"
	"github.com/hs3434/agent-sandbox/pkg/store"
)

// handlers maps tool name → raw-args handler (CallTool routes here; the MCP
// registration wraps the same functions).
func (s *Server) handlersMap() map[string]func(ctx context.Context, args json.RawMessage) (any, error) {
	return map[string]func(context.Context, json.RawMessage) (any, error){
		"container_create":   s.toolContainerCreate,
		"container_remove":   s.toolContainerRemove,
		"container_build":    s.toolContainerBuild,
		"container_images":   s.toolContainerImages,
		"shell_exec":         s.toolShellExec,
		"shell_new":          s.toolShellNew,
		"shell_remove":       s.toolShellRemove,
		"machine_connect":    s.toolMachineConnect,
		"machine_disconnect": s.toolMachineDisconnect,
		"async_list":         s.toolAsyncList,
		"async_read":         s.toolAsyncRead,
		"async_kill":         s.toolAsyncKill,
		"file_read":          s.toolFileRead,
		"file_write":         s.toolFileWrite,
		"file_patch":         s.toolFilePatch,
		"file_search":        s.toolFileSearch,
		"status":             s.toolStatus,
		"events":             s.toolEvents,
		"resource_inspect":   s.toolInspect,
		"state_get":          s.toolStateGet,
		"state_put":          s.toolStatePut,
	}
}

// CallTool dispatches by name (transport-independent driver entry).
func (s *Server) route(ctx context.Context, name string, args json.RawMessage) (any, error) {
	h := s.handlersMap()[name]
	if h == nil {
		return nil, fmt.Errorf("unknown tool %q", name)
	}
	return h(ctx, args)
}

// backendUnavailable is the honest error when a tool needs wiring the
// composition root hasn't provided yet (face-audit/test mode).
func (s *Server) backendUnavailable() error {
	return fmt.Errorf("backend not wired (composition root must assemble orchestrator)")
}

// ---- container family (docker-exclusive; AD-027) ----

func (s *Server) toolContainerCreate(ctx context.Context, args json.RawMessage) (any, error) {
	if s.deps.Orch == nil {
		return nil, s.backendUnavailable()
	}
	name := argStr(args, "name")
	if name == "" {
		return nil, fmt.Errorf("name is required")
	}
	meta, err := s.deps.Orch.Create(ctx, CreateOpts{
		Name:  name,
		Image: argStr(args, "image"),
		Mode:  argStr(args, "mode"),
		Tags:  argTags(args),
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id": meta.ID, "status": meta.Status, "backend": meta.Backend,
		"workdir": s.deps.Orch.WorkdirFor(name),
		"mode":    meta.Mode,
		"_events": s.piggyback(ctx),
	}, nil
}

func (s *Server) toolContainerRemove(ctx context.Context, args json.RawMessage) (any, error) {
	if s.deps.Orch == nil {
		return nil, s.backendUnavailable()
	}
	// explicit id first, explicit name second, default env last — the
	// resolveID(""):=default call previously ran FIRST and shadowed the
	// name parameter entirely ({"name":"v1"} removed the default env —
	// caught by the regression round's "resource \"win\" not found").
	id := argStr(args, "id")
	if id == "" {
		id = argStr(args, "name")
	}
	if id == "" {
		id = s.resolveID("")
	}
	if id == "" {
		return nil, fmt.Errorf("no env exists — container_create first, or pass name/id")
	}
	if err := s.deps.Orch.Remove(ctx, id, argBool(args, "purge")); err != nil {
		return nil, err
	}
	return map[string]any{"removed": id, "workdir_kept": !argBool(args, "purge"),
		"_events": s.piggyback(ctx)}, nil
}

func (s *Server) toolContainerBuild(ctx context.Context, args json.RawMessage) (any, error) {
	if s.deps.Orch == nil {
		return nil, s.backendUnavailable()
	}
	tag := argStr(args, "tag")
	if tag == "" {
		return nil, fmt.Errorf("tag is required (explicit tags prevent collision)")
	}
	// explicit id → explicit name → explicit machine → default env last
	// (same shadowing fix as toolContainerRemove; machine joins the family
	// because every other per-env tool accepts it — build silently
	// ignoring it sent the build to the default env, caught live when a
	// machine-scoped build answered "build source carrier: no such
	// container" while rb existed)
	env := argStr(args, "id")
	if env == "" {
		env = argStr(args, "name")
	}
	if env == "" {
		env = argStr(args, "machine")
	}
	if env == "" {
		env = s.resolveID("")
	}
	if env == "" {
		return nil, fmt.Errorf("no id given and no default env set")
	}
	res, err := s.deps.Orch.BuildAsync(ctx, env, tag, argStr(args, "dockerfile"))
	if err != nil {
		return nil, err
	}
	res["_events"] = s.piggyback(ctx)
	return res, nil
}

func (s *Server) toolContainerImages(ctx context.Context, args json.RawMessage) (any, error) {
	if s.deps.Orch == nil {
		return nil, s.backendUnavailable()
	}
	imgs, err := s.deps.Orch.ListImages(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"images": imgs}, nil
}

// ---- shell family ----

func (s *Server) toolShellExec(ctx context.Context, args json.RawMessage) (any, error) {
	if s.deps.Orch == nil {
		return nil, s.backendUnavailable()
	}
	cmd := argStr(args, "cmd")
	if cmd == "" {
		return nil, fmt.Errorf("cmd is required")
	}
	execOpts := ExecOpts{
		Async:   argBool(args, "async"),
		Machine: argStr(args, "machine"),
		ShellID: argStr(args, "shell_id"),
		Timeout: argInt(args, "timeout_seconds"),
	}
	res, err := s.deps.Orch.ShellExec(ctx, execOpts, cmd)
	if err != nil {
		return nil, err
	}
	res["_events"] = s.piggyback(ctx)
	return res, nil
}

func (s *Server) toolShellNew(ctx context.Context, args json.RawMessage) (any, error) {
	if s.deps.Orch == nil {
		return nil, s.backendUnavailable()
	}
	sh, err := s.deps.Orch.ShellNew(ctx, argStr(args, "machine"), argStr(args, "purpose"))
	if err != nil {
		return nil, err
	}
	return map[string]any{"shell": sh, "_events": s.piggyback(ctx)}, nil
}

func (s *Server) toolShellRemove(ctx context.Context, args json.RawMessage) (any, error) {
	if s.deps.Orch == nil {
		return nil, s.backendUnavailable()
	}
	id := argStr(args, "shell_id")
	if id == "" {
		return nil, fmt.Errorf("shell_id is required")
	}
	return map[string]any{"removed": s.deps.Orch.ShellRemove(id), "_events": s.piggyback(ctx)}, nil
}

// ---- machine connection family (AD-041: explicit connect/disconnect +
// idle auto-disconnect; work ops reconnect transparently, option A) ----

func (s *Server) toolMachineConnect(ctx context.Context, args json.RawMessage) (any, error) {
	if s.deps.Orch == nil {
		return nil, s.backendUnavailable()
	}
	name := argStr(args, "machine")
	if name == "" {
		return nil, fmt.Errorf("machine is required (status shows the ssh key)")
	}
	res, err := s.deps.Orch.MachineConnect(ctx, name)
	if err != nil {
		return nil, err
	}
	res["_events"] = s.piggyback(ctx)
	return res, nil
}

func (s *Server) toolMachineDisconnect(ctx context.Context, args json.RawMessage) (any, error) {
	if s.deps.Orch == nil {
		return nil, s.backendUnavailable()
	}
	name := argStr(args, "machine")
	if name == "" {
		return nil, fmt.Errorf("machine is required (status shows the ssh key)")
	}
	res, err := s.deps.Orch.MachineDisconnect(name)
	if err != nil {
		return nil, err
	}
	res["_events"] = s.piggyback(ctx)
	return res, nil
}

func (s *Server) toolAsyncList(ctx context.Context, args json.RawMessage) (any, error) {
	if s.deps.Orch == nil {
		return nil, s.backendUnavailable()
	}
	// default = live only (operator ruling 2026-12-24): the list answers
	// "what is live"; finished/offline transitions arrive as notifications
	// (_events piggyback / events tool). state=all restores the terminal
	// window (newest 50 + truncated count).
	rows := s.deps.Orch.AsyncList()
	if argStr(args, "state") != "all" {
		rows = s.deps.Orch.AsyncListLive()
	}
	return map[string]any{"handles": rows, "count": len(rows), "_events": s.piggyback(ctx)}, nil
}

func (s *Server) toolAsyncRead(ctx context.Context, args json.RawMessage) (any, error) {
	if s.deps.Orch == nil {
		return nil, s.backendUnavailable()
	}
	handleID := argStr(args, "handle_id")
	if handleID == "" {
		return nil, fmt.Errorf("handle_id is required (async_list for the inventory)")
	}
	res, err := s.deps.Orch.AsyncRead(handleID)
	if err != nil {
		return nil, err
	}
	res["_events"] = s.piggyback(ctx)
	return res, nil
}

func (s *Server) toolAsyncKill(ctx context.Context, args json.RawMessage) (any, error) {
	if s.deps.Orch == nil {
		return nil, s.backendUnavailable()
	}
	handleID := argStr(args, "handle_id")
	if handleID == "" {
		return nil, fmt.Errorf("handle_id is required (async_list for the inventory)")
	}
	res, err := s.deps.Orch.AsyncKill(ctx, handleID)
	if err != nil {
		return nil, err
	}
	res["_events"] = s.piggyback(ctx)
	return res, nil
}

// ---- file family (foraging) ----

// readPage slices a normalized-LF text into a 1-indexed line page
// (offset < 1 → 1; limit <= 0 → default 500, capped at 2000). total is
// the file's line count; truncated says more lines follow. A trailing
// newline is preserved only when the page runs to the last line.
func readPage(text string, offset, limit int) (content string, effOffset, effLimit, total int, truncated bool, hint string) {
	const defaultLimit, maxLimit = 500, 2000
	if offset < 1 {
		offset = 1
	}
	if limit <= 0 {
		limit = defaultLimit
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	hadTrailing := strings.HasSuffix(text, "\n")
	lines := []string{}
	if text != "" {
		lines = strings.Split(text, "\n")
		if hadTrailing {
			lines = lines[:len(lines)-1]
		}
	}
	total = len(lines)
	if offset > total {
		return "", offset, limit, total, false, fmt.Sprintf("(End of file — total %d lines)", total)
	}
	end := offset - 1 + limit
	if end > total {
		end = total
	}
	page := lines[offset-1 : end]
	content = strings.Join(page, "\n")
	if hadTrailing && end == total {
		content += "\n"
	}
	truncated = end < total
	if truncated {
		hint = fmt.Sprintf("Use offset=%d to continue reading (showing %d-%d of %d lines)", end+1, offset, end, total)
	}
	return content, offset, limit, total, truncated, hint
}

func (s *Server) toolFileRead(ctx context.Context, args json.RawMessage) (any, error) {
	if s.deps.Orch == nil {
		return nil, s.backendUnavailable()
	}
	path := argStr(args, "path")
	if path == "" {
		return nil, fmt.Errorf("path is required")
	}
	machine := argStr(args, "machine")
	raw, err := s.deps.Orch.FileReadBytes(ctx, machine, path)
	if err != nil {
		return nil, err
	}
	durable := s.deps.Orch.PathDurable(machine, path)
	if mime, ok := file.SniffImage(raw); ok {
		max := s.deps.MediaMaxBytes
		if max <= 0 {
			max = file.DefaultMediaMaxBytes
		}
		if max > file.MaxFileBytes {
			max = file.MaxFileBytes
		}
		if len(raw) > max {
			return nil, fmt.Errorf("image %q is %d bytes, exceeds limits.media_max_bytes %d (default %d) — scale down or convert to a smaller PNG/JPEG, then file_read it", path, len(raw), max, file.DefaultMediaMaxBytes)
		}
		meta := map[string]any{
			"path":    path,
			"media":   map[string]any{"kind": "image", "mime_type": mime, "bytes": len(raw)},
			"durable": durable,
		}
		return imageResult{meta: meta, mime: mime, data: raw}, nil
	}
	if mime, ok := file.SniffUnsupportedImage(raw); ok {
		return nil, fmt.Errorf("%s: %w", path, file.ErrUnsupportedImage(mime))
	}
	if file.IsBinary(raw) {
		return nil, file.ErrBinary
	}
	text := string(file.DecodeText(raw))
	content, offset, limit, total, truncated, hint := readPage(text, argInt(args, "offset"), argInt(args, "limit"))
	out := map[string]any{
		"path": path, "content": content,
		"offset": offset, "limit": limit,
		"total_lines": total, "truncated": truncated,
		"durable": durable,
	}
	if hint != "" {
		out["hint"] = hint
	}
	return out, nil
}

func (s *Server) toolFileWrite(ctx context.Context, args json.RawMessage) (any, error) {
	if s.deps.Orch == nil {
		return nil, s.backendUnavailable()
	}
	path := argStr(args, "path")
	if path == "" {
		return nil, fmt.Errorf("path is required")
	}
	content := argStr(args, "content")
	res := map[string]any{"path": path, "written": true, "durable": s.deps.Orch.PathDurable(argStr(args, "machine"), path)}
	if w := file.SensitivePath(path); w != "" {
		res["warning"] = w // advisory, never blocking (safety.py semantics)
	}
	if err := s.deps.Orch.FileWrite(ctx, argStr(args, "machine"), path, content); err != nil {
		return nil, err
	}
	res["_events"] = s.piggyback(ctx)
	return res, nil
}

func (s *Server) toolFilePatch(ctx context.Context, args json.RawMessage) (any, error) {
	if s.deps.Orch == nil {
		return nil, s.backendUnavailable()
	}
	oldStr := argStr(args, "old_string")
	if oldStr == "" {
		return nil, fmt.Errorf("old_string is required")
	}
	n, err := s.deps.Orch.FilePatch(ctx, argStr(args, "machine"), argStr(args, "path"),
		oldStr, argStr(args, "new_string"), argBool(args, "replace_all"))
	if err != nil {
		return nil, err
	}
	return map[string]any{"replacements": n, "_events": s.piggyback(ctx)}, nil
}

func (s *Server) toolFileSearch(ctx context.Context, args json.RawMessage) (any, error) {
	if s.deps.Orch == nil {
		return nil, s.backendUnavailable()
	}
	pattern := argStr(args, "pattern")
	if pattern == "" {
		return nil, fmt.Errorf("pattern is required")
	}
	res, err := s.deps.Orch.FileSearch(ctx, shell.SearchParams{
		Pattern:     pattern,
		Path:        argStr(args, "path"),
		SearchType:  argStr(args, "search_type"),
		FileGlob:    argStr(args, "file_glob"),
		Limit:       argInt(args, "limit"),
		Offset:      argInt(args, "offset"),
		OutputMode:  argStr(args, "output_mode"),
		Context:     argInt(args, "context"),
		TimeoutSecs: argInt(args, "timeout_seconds"),
	}, argStr(args, "machine"))
	if err != nil {
		return nil, err
	}
	if res.Matches == nil {
		res.Matches = []string{} // null vs [] — agents read the shape, not the absence
	}
	out := map[string]any{"matches": res.Matches, "type": res.Type, "engine": res.Engine}
	if res.Diagnostics != "" {
		out["diagnostics"] = res.Diagnostics
	}
	if res.Truncated {
		out["truncated"] = true
	}
	return out, nil
}

// ---- sense family ----

func (s *Server) toolStatus(ctx context.Context, args json.RawMessage) (any, error) {
	if s.deps.Orch == nil {
		return nil, s.backendUnavailable()
	}
	st, err := s.deps.Orch.Status(ctx)
	if err != nil {
		return nil, err
	}
	deriveModeStrings(st)
	st["_events"] = s.piggyback(ctx)
	return st, nil
}

// deriveModeStrings renders the machine mode enum into agent-neutral human
// wording (D-29: never teach install — the trust gate belongs to the operator).
func deriveModeStrings(st map[string]any) {
	for axis := range st {
		rows, ok := st[axis].(map[string]any)
		if !ok {
			continue
		}
		for _, rowAny := range rows {
			row, ok := rowAny.(map[string]any)
			if !ok {
				continue
			}
			switch row["mode"] {
			case "companion":
				row["mode_detail"] = "sandboxd-server protocol peer active"
			case "degraded":
				row["mode_detail"] = "companion unreachable, falling back"
			case "thin":
				row["mode_detail"] = "managed by operator"
			case "parked":
				row["mode_detail"] = "idle-disconnected or machine_disconnect — work ops reconnect transparently; machine_connect to resume now"
			case "disconnected":
				row["mode_detail"] = "transport down — work ops reconnect transparently; machine_connect to resume now"
			}
		}
	}
}

func (s *Server) toolEvents(ctx context.Context, args json.RawMessage) (any, error) {
	if s.deps.Audit == nil {
		return nil, s.backendUnavailable()
	}
	// cursor mode: after_seq delivers the events since the caller's last
	// read (piggyback semantics). No cursor → TAIL: the newest window, not
	// the genesis log (found live 2026-12-21: ORDER BY rowid LIMIT N served
	// the oldest rows forever once the production ledger grew — fresh
	// body_died notices were invisible behind days of shell_exec noise).
	after := int64(argInt(args, "after_seq"))
	q := audit.Query{Tenant: s.deps.Tenant, Limit: 200, AfterSeq: after}
	if after <= 0 {
		q.AfterSeq = 0
		q.Tail = true
	}
	evs, err := s.deps.Audit.Query(q)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(evs))
	for _, e := range evs {
		out = append(out, map[string]any{
			"seq": e.Seq, "ts": e.Timestamp.Unix(), "action": e.Action,
			"resource_id": string(e.ResourceID), "outcome": e.Outcome,
			"detail": e.Detail,
		})
	}
	next := int64(0)
	if after > 0 {
		// caught up (no new events): echo the caller's cursor. Falling back
		// to 0 would mean TAIL on the next call — a rewind/duplicate
		// (2026-12-25 fuzz_explore finding: monotonic cursor contract).
		next = after
	}
	if n := len(evs); n > 0 {
		next = evs[n-1].Seq // real storage cursor (feed it back as after_seq)
	}
	return map[string]any{"events": out, "cursor": next}, nil
}

func (s *Server) toolInspect(ctx context.Context, args json.RawMessage) (any, error) {
	if s.deps.Orch == nil {
		return nil, s.backendUnavailable()
	}
	// explicit id first, explicit name second, default env last (same
	// shadowing fix as toolContainerRemove). tail > 0 adds the PID-1
	// console tail — the WHY half of the death story (body_died says that,
	// the log tail says why). Capped: logs are for triage, not bulk export.
	id := argStr(args, "id")
	if id == "" {
		id = argStr(args, "name")
	}
	if id == "" {
		id = s.resolveID("")
	}
	if id == "" {
		return nil, fmt.Errorf("no env exists — container_create first, or pass name/id")
	}
	tail := argInt(args, "tail")
	if tail < 0 {
		tail = 0
	}
	if tail > 500 {
		tail = 500
	}
	return s.deps.Orch.Inspect(ctx, id, tail)
}

// ---- memory family (single doc, no keys — AD-012) ----

var blankTemplate = map[string]any{
	"_guide": "Your memory: task context, processes that should be running, next steps. Verify live facts with status(). NEVER store secrets here (plaintext storage).",
}

func (s *Server) toolStateGet(ctx context.Context, args json.RawMessage) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deps.Store == nil {
		// test mode: in-memory doc
		if s.stateDoc == nil {
			return map[string]any{"doc": blankTemplate}, nil
		}
		var doc map[string]any
		json.Unmarshal(s.stateDoc, &doc)
		return map[string]any{"doc": doc}, nil
	}
	m, err := s.deps.Store.GetStateDoc()
	if err == store.ErrStateEmpty {
		return map[string]any{"doc": blankTemplate}, nil
	}
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if json.Unmarshal(m, &doc) != nil {
		return nil, fmt.Errorf("stored state doc is not valid JSON")
	}
	return map[string]any{"doc": doc}, nil
}

func (s *Server) toolStatePut(ctx context.Context, args json.RawMessage) (any, error) {
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return nil, fmt.Errorf("doc object is required")
	}
	doc, ok := m["doc"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("doc (object) is required — the single memory doc replaces wholly")
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	if len(raw) > StateDocMax {
		return nil, fmt.Errorf("doc exceeds %d bytes — memory is for pointers and plans, not bulk data", StateDocMax)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deps.Store != nil {
		if err := s.deps.Store.PutStateDoc(raw); err != nil {
			return nil, err
		}
	}
	s.stateDoc = raw
	return map[string]any{"saved": true, "bytes": len(raw)}, nil
}

// helpers

func argTags(args json.RawMessage) map[string]string {
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return nil
	}
	tags, _ := m["tags"].(map[string]any)
	out := map[string]string{}
	for k, v := range tags {
		if sv, ok := v.(string); ok {
			out[k] = sv
		}
	}
	return out
}

func (s *Server) resolveID(id string) string {
	if id != "" {
		return id
	}
	if s.deps.DefaultEnv != "" {
		return s.deps.DefaultEnv
	}
	// derive from status (the one confirmation source — spec §4.3)
	if s.deps.Orch != nil {
		if st, err := s.deps.Orch.Status(context.Background()); err == nil {
			if d, ok := st["default"].(string); ok && d != "" {
				return d
			}
		}
	}
	return ""
}
