// Package mcpserver assembles the P0 tool face (21 tools / 7 families,
// spec §4): MCP tools delegate to the orchestrator/store/audit composition;
// every response carries piggyback body events (v3.17感知栈).
//
// This is the only layer the Agent sees; the composition root (cmd/sandboxd)
// is the only layer that wires concrete backends (I3).
package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/hs3434/agent-sandbox/pkg/audit"
	"github.com/hs3434/agent-sandbox/pkg/resource"
	"github.com/hs3434/agent-sandbox/pkg/store"
)

// StateDocMax is the single-document memory size guard (bytes).
const StateDocMax = 64 * 1024

// Deps wires the server to the control plane (composition root supplies
// concrete implementations).
type Deps struct {
	Store         *store.Store
	Audit         *audit.Bus
	Tenant        string
	DefaultEnv    string           // follow-style default (status.default is the truth source)
	Orch          OrchestratorFace // lifecycle/exec/file composition (nil = face-audit mode)
	MediaMaxBytes int              // inline image cap (0 = pkg/file.DefaultMediaMaxBytes)
}

// Server holds the assembled tool face and its shared dependencies.
type Server struct {
	mu       sync.Mutex
	mcp      *mcp.Server
	deps     Deps
	stateDoc json.RawMessage
	names    []string
	evSeq    int64 // piggyback cursor: last delivered audit rowid (P0 single-client)
}

// Version is the daemon's release version — injected at build time via
// -ldflags "-X github.com/hs3434/agent-sandbox/internal/mcpserver.Version={{.Tag}}"
// (goreleaser); source builds report "dev". Surfaced in MCP serverInfo so
// agents (and users diagnosing via the tools/list payload) see the truth.
var Version = "dev"

// New builds the server (face audit / tests may pass a Deps with nil Orch —
// tools report "backend not wired" honestly).
func New(opts Deps) *Server {
	s := &Server{deps: opts}
	s.build()
	return s
}

func (s *Server) build() {
	s.mcp = mcp.NewServer(&mcp.Implementation{Name: "sandboxd", Version: Version}, nil)
	add := func(name, desc string) {
		// structured contract (required/enum/types); free-form object is the
		// fallback for tools without a declared schema
		schema, ok := toolSchemas[name]
		if !ok {
			schema = &jsonschema.Schema{Type: "object"} // additionalProperties default true
		}
		s.mcp.AddTool(&mcp.Tool{Name: name, Description: desc, InputSchema: schema},
			func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				out, err := s.route(ctx, name, req.Params.Arguments)
				if err != nil {
					return nil, err
				}
				if mp, ok := out.(mediaContentProvider); ok {
					return &mcp.CallToolResult{Content: mp.mcpContent()}, nil
				}
				b, err := json.Marshal(out)
				if err != nil {
					return nil, err
				}
				return &mcp.CallToolResult{
					Content: []mcp.Content{&mcp.TextContent{Text: string(b)}},
				}, nil
			})
		s.names = append(s.names, name)
	}

	// —— container family (docker backend exclusive, AD-027) ——
	add("container_create", "Create a container body. mode='exec' (default): durable carrier — the body stays alive, your execs/shells attach to it, workdir survives rebuild. mode='image': the image's own CMD/ENTRYPOINT runs AS the body — declarative services from a Dockerfile (build one with container_build first); its console is readable via resource_inspect tail; PID 1 must handle SIGTERM itself (tini/trap) or stop waits the grace window. In both modes execs start in /workspace (image's WORKDIR applies to PID 1 only). Same name after remove = self-healing (workdir survives, audit marks resource_recreated). Args: name (required), image (optional — default busybox), mode (optional), tags (optional map).")
	add("container_remove", "Remove a container. Default keeps the workdir (the name is an asset address); purge=true deletes it. Args: id (optional — default env), purge (optional bool).")
	add("container_build", "Build an image from a Dockerfile in the env workdir (declarative body workflow). Args: tag (required — explicit tags prevent collision), dockerfile (optional, default 'Dockerfile', workdir-relative).")
	add("container_images", "List locally available images (selection basis for container_create/container_build). No args.")

	// —— shell family ——
	add("shell_exec", "Execute a command. Blocking by default (returns exit_code/output; timeout 60s kills the process tree — deterministic). One-shot exec unless you pass shell_id: state does NOT persist between shell-less calls (cd, source, exports are forgotten). For a persistent session (reused cwd/venv), call shell_new first, then pass its shell_id on every call. async=true: returns {handle_id,pgid} immediately, output goes where your command redirects it; needs a self-contained command (no shell_id). machine: target a declared machine. Stdin-needing programs (sudo): pipe first — echo 'PW' | sudo -S cmd; multi-command: echo 'PW' | sudo -S -v && sudo cmd. Args: cmd (required), shell_id, machine, timeout_seconds, async.")
	add("shell_new", "Open an additional shell session on a machine/env (reuse cd/venv state). Sessions auto-close after the idle window (limits.session_idle_seconds, default 1800s) — the idle clock restarts on every command and never runs while a command is busy. A closed session disappears from status; open a new one when needed. Args: machine (optional), purpose (optional label).")
	add("shell_remove", "Terminate and remove a shell session (any state). Args: shell_id (required).")

	// —— machine connection (AD-041) ——
	add("machine_connect", "Connect/reconnect a declared ssh machine NOW: rebuilds the transport (thin: ControlMaster; companion: unpark + dial). Machines disconnect automatically after the idle window (limits.machine_idle_seconds, default 1800s) with nothing in flight — but work ops (shell_exec/file_*) reconnect them transparently, so this is only needed to pre-warm or to resume after a parked disconnect. Args: machine (required — status shows the ssh key).")
	add("machine_disconnect", "Disconnect a declared ssh machine NOW (works even while busy): thin master exits, companion channel parks; declared machines stay registered. Work ops reconnect transparently afterwards; machine_connect re-pins explicitly. Args: machine (required).")

	// —— file family (foraging type: never switches the default) ——
	add("file_read", "Read a file. Text files return paginated content: offset (1-indexed start, default 1), limit (max lines, default 500, max 2000) — returns content, offset, limit, total_lines, truncated, and a hint when more lines follow. PNG/JPEG/GIF/WebP images are auto-detected by content and returned as an MCP image content block plus a JSON metadata text block (multimodal models see the image; text-only runtimes receive the metadata plus their unsupported-media notice); inline images are bounded by limits.media_max_bytes (default 8MB). Other image formats return conversion advice; audio, video and other binaries are refused (D-08). Args: path (required), machine (optional), offset, limit.")
	add("file_write", "Write a file (atomic temp+rename; content normalized to UTF-8 LF no BOM; advisory warning on sensitive paths like /etc/shadow or .env). Args: path (required), content (required), machine (optional).")
	add("file_patch", "Find-and-replace in a file (exact match; replace_all optional). Args: path, old_string, new_string, replace_all, machine.")
	add("file_search", "Search file contents (substring/regex) or list files by glob under a directory. Args: pattern (required), path (dir), search_type content|files, machine.")

	// —— sense family (read-only observation) ——
	add("async_list", "List every async artifact: exec handles (state pulled to daemon truth), companion handles (remote machine async, capture: true), build handles (stale marker when control-plane restarted), and shell:<id> session pseudo-rows. No args — a forgotten handle_id is recoverable here.")
	add("async_read", "Read one async artifact: exec/build ids return the capture-log tail + state; companion ids (cp-*) return the server-side capture tail (real output — no redirect needed; zero-byte captures note it; expired/degraded captures answer output_unavailable honestly); shell:<id> returns the session's residual output (residual_read: non-destructive — re-reads stable until shell_remove) + busy/terminated aggregation. Args: handle_id (required — async_list to find it).")
	add("async_kill", "Dispose one live async artifact (strict dispatch): 64-hex docker exec → in-container TERM→KILL; cp-* companion → server-side job-tree kill (death event says signaled); shell:* refused — use shell_remove (session teardown); bld-* refused — a build is not a process, wait or container_remove; already-dead → idempotent already_dead; unknown → typed not_found. Args: handle_id (required).")
	add("status", "Full-body read (always true, platform-computed): all envs with lifecycle/backend, shell sessions (shells key, with idle_seconds), process handles, capabilities, machines with connection state and mode (parked/disconnected = idle-disconnected, work ops reconnect transparently), default env. Observation NEVER wakes a disconnected machine. Call this first after any wake. No args.")
	add("events", "Replay body events since after_seq (process death, state transitions, disconnections, self-healing). Args: after_seq (int; 0 = from start).")
	add("resource_inspect", "Deep-inspect ONE resource (status is the shallow panorama): identity, backend, image, mode, network — plus tail=N for the body's console output (PID-1 logs: the WHY half of body_died). Registry resources only: declared ssh machines are not inspectable here (status shows their rows). Args: id or name (default env if omitted), tail (optional, max 500).")

	// —— memory family ——
	add("state_get", "Read your memory document (single doc, no keys). First read returns a blank template: record task context, expected processes, next steps; verify live facts with status; never store secrets. No args.")
	add("state_put", "Write your memory document (replaces the whole doc — keep it complete). Args: doc (object, any shape you decide).")

	sort.Strings(s.names)
}

// ToolNames lists the registered tool names (face audit).
func (s *Server) ToolNames() []string { return s.names }

// Run serves the MCP stdio transport (production entry).
func (s *Server) Run(ctx context.Context) error {
	return s.mcp.Run(ctx, &mcp.StdioTransport{})
}

// RunHTTP serves the MCP streamable-HTTP transport on addr (deployment
// entry — mirrors the legacy sandbox-mcp HTTP shape: a resident daemon an
// MCP client reaches over http://host:port/mcp, not a client-owned stdio
// child). authPath names a 0600 Bearer-token file (one token per line);
// empty disables auth (loopback-only deployments). The stdio face stays
// available via Run for embedders.
func (s *Server) RunHTTP(ctx context.Context, addr, authPath string) error {
	handler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server { return s.mcp }, nil)
	mux := http.NewServeMux()
	auth := &TokenAuth{Path: authPath}
	wrapped, err := auth.Middleware(handler)
	if err != nil {
		return fmt.Errorf("auth: %w", err)
	}
	mux.Handle("/mcp", wrapped)
	// health is unauthenticated on purpose: liveness probes and port
	// checks carry no authority — the tool face is what tokens guard
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	srv := &http.Server{Addr: addr, Handler: mux}
	go func() {
		<-ctx.Done()
		shCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shCtx)
	}()
	mode := "auth=Bearer " + authPath
	if authPath == "" {
		mode = "auth=off (loopback deployment)"
	}
	log.Printf("sandboxd mcp http: listening on %s (%s; endpoints: /mcp, /health)", addr, mode)
	return srv.ListenAndServe()
}

// CallTool invokes a tool by name with raw JSON args (test/driver entry —
// bypasses the transport, routes through the same handlers the MCP face uses).
func (s *Server) CallTool(ctx context.Context, name string, args map[string]any) (json.RawMessage, error) {
	b, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	out, err := s.route(ctx, name, b)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func resText(raw json.RawMessage) string { return string(raw) }

// piggyback attaches body events to any tool response (v3.17 — the response
// is the second 100%-reachable surface). Cursor semantics: each event is
// delivered exactly once per client session (P0 single-client = one cursor
// on the Server); multi-client fan-out lands with events.after_seq exposure.
func (s *Server) piggyback(ctx context.Context) []map[string]any {
	if s.deps.Audit == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	evs, err := s.deps.Audit.Query(audit.Query{Tenant: s.deps.Tenant, AfterSeq: s.evSeq, Limit: 20})
	if err != nil {
		return nil
	}
	out := make([]map[string]any, 0, len(evs))
	for _, e := range evs {
		out = append(out, map[string]any{"action": e.Action, "resource_id": string(e.ResourceID), "outcome": e.Outcome})
	}
	if n := len(evs); n > 0 {
		s.evSeq = evs[n-1].Seq
	}
	return out
}

// env helpers ----------------------------------------------------------

func argStr(args json.RawMessage, key string) string {
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func argBool(args json.RawMessage, key string) bool {
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return false
	}
	v, _ := m[key].(bool)
	return v
}

func argInt(args json.RawMessage, key string) int {
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return 0
	}
	if f, ok := m[key].(float64); ok {
		return int(f)
	}
	return 0
}

// face audit helper — banned substring check lives in the test; this keeps
// the inventory honest in one place.
var _ = resource.StatusRunning
