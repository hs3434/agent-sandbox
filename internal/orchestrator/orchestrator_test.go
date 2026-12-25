package orchestrator

import (
	"context"
	"fmt"
	"github.com/hs3434/agent-sandbox/pkg/shell"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hs3434/agent-sandbox/pkg/audit"
	"github.com/hs3434/agent-sandbox/pkg/container"
	"github.com/hs3434/agent-sandbox/pkg/resource"
	"github.com/hs3434/agent-sandbox/pkg/store"
)

// fakeBackend is a scriptable backend for orchestrator unit tests (no docker).
type fakeBackend struct {
	mu         sync.Mutex
	created    []string
	removed    []string
	failCreate bool
	containers map[string]bool // name -> exists
	workHome   string          // set by the harness (workdir invariant)
}

func newFake() *fakeBackend {
	return &fakeBackend{containers: map[string]bool{}}
}

// OpenSession (string form): lets the shell_new route reach the fake, so the
// session-cap notice path is unit-testable without a loopback sshd. The
// pipes are non-blocking on purpose: stdin writes must never stall a Send
// (a real ssh stdin accepts bytes into the pipe buffer), and stdout must
// never EOF (an EOF would fire the death hook and terminate the session).
func (f *fakeBackend) OpenSession(_ context.Context, _ string, _ string) (io.WriteCloser, io.Reader, func(), error) {
	teardown := func() {}
	return nopWriteCloser{}, blockingReader{c: make(chan struct{})}, teardown, nil
}

// nopWriteCloser accepts every write (io.Pipe with no reader would block
// the session's Send forever — the fake must behave like a buffered stdin).
type nopWriteCloser struct{}

func (nopWriteCloser) Write(b []byte) (int, error) { return len(b), nil }
func (nopWriteCloser) Close() error                { return nil }

// blockingReader parks reads forever without EOF (drain goroutine stays
// alive — no spurious death hook).
type blockingReader struct{ c chan struct{} }

func (r blockingReader) Read(p []byte) (int, error) {
	<-r.c
	return 0, io.EOF
}

func (f *fakeBackend) Create(_ context.Context, name string, _ resource.ExecEnvSpec) (*resource.Meta, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failCreate {
		return nil, fmt.Errorf("simulated create failure")
	}
	f.created = append(f.created, name)
	f.containers[name] = true
	// docker backend contract includes workdir creation (workdir invariant)
	os.MkdirAll(filepath.Join(f.workHome, name), 0o755)
	return &resource.Meta{
		ID:        resource.NewResourceID("local", resource.TypeExecEnv, name),
		Type:      resource.TypeExecEnv,
		Backend:   "docker",
		Status:    resource.StatusRunning,
		CreatedAt: time.Now(),
	}, nil
}

func (f *fakeBackend) Remove(_ context.Context, id resource.ResourceID, purge bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	name := lastSeg(string(id))
	delete(f.containers, name)
	f.removed = append(f.removed, name)
	return nil
}

func (f *fakeBackend) Exists(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.containers[name]
}

func (f *fakeBackend) ListNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for n := range f.containers {
		out = append(out, n)
	}
	return out
}

func (f *fakeBackend) SetWorkHome(dir string) { f.workHome = dir }

// harness wires store+audit+orchestrator with a fake backend.
type harness struct {
	t        *testing.T
	orch     *Orchestrator
	st       *store.Store
	fb       *fakeBackend
	bus      *audit.Bus
	workHome string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	sink, err := audit.OpenSQLite(filepath.Join(dir, "audit.db"))
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	t.Cleanup(func() { sink.Close() })
	bus := audit.NewBus(sink)
	fb := newFake()
	workHome := filepath.Join(dir, "work_home")
	os.MkdirAll(workHome, 0o755)
	fb.workHome = workHome
	orch, err := New(Deps{
		Store:    st,
		Audit:    bus,
		Backend:  fakeAdapter{fb},
		WorkHome: workHome,
		Tenant:   "local",
		Backends: map[string]any{"loop": struct{}{}}, // ssh machine fixture (machine-is-env routes)
	})
	if err != nil {
		t.Fatalf("orchestrator: %v", err)
	}
	return &harness{t: t, orch: orch, st: st, fb: fb, bus: bus, workHome: workHome}
}

// fakeAdapter adapts fakeBackend to the backend.Backend interface subset the
// orchestrator consumes (Create/Remove only for lifecycle tests).
type fakeAdapter struct{ f *fakeBackend }

func (a fakeAdapter) Create(ctx context.Context, name string, spec resource.ExecEnvSpec) (*resource.Meta, error) {
	return a.f.Create(ctx, name, spec)
}

func (a fakeAdapter) Remove(ctx context.Context, id resource.ResourceID, purge bool) error {
	return a.f.Remove(ctx, id, purge)
}

// ListNames exposes daemon truth for reconcile (docker backend implements this).
func (a fakeAdapter) ListNames(ctx context.Context) ([]string, error) {
	return a.f.ListNames(), nil
}

// NetworkInfo exposes the body's network address (docker backend implements
// this) — status must show where other bodies can reach it.
func (a fakeAdapter) NetworkInfo(ctx context.Context, id resource.ResourceID) (container.NetAddress, error) {
	return container.NetAddress{Network: "sandbox", IP: "172.20.0.7", DNS: lastSeg(string(id))}, nil
}

func TestCreateRegistersAndRuns(t *testing.T) {
	h := newHarness(t)
	meta, err := h.orch.Create(context.Background(), CreateOpts{Name: "dev-1"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if meta.Status != resource.StatusRunning {
		t.Fatalf("status = %s", meta.Status)
	}
	got, err := h.st.GetByName("local", resource.TypeExecEnv, "dev-1")
	if err != nil || got == nil {
		t.Fatalf("registry missing: %v", err)
	}
}

func TestDuplicateCreateRejected(t *testing.T) {
	h := newHarness(t)
	if _, err := h.orch.Create(context.Background(), CreateOpts{Name: "dev-1"}); err != nil {
		t.Fatalf("create1: %v", err)
	}
	_, err := h.orch.Create(context.Background(), CreateOpts{Name: "dev-1"})
	if err == nil || !store.IsExists(err) {
		t.Fatalf("want ErrExists, got %v", err)
	}
}

// TestWorkdirForUsesHostView pins the §13.1 display rule: WorkdirFor (tool
// responses telling the agent where files live) shows the host view, while
// every os.* the orchestrator itself performs stays in the daemon-local view.
func TestWorkdirForUsesHostView(t *testing.T) {
	h := newHarness(t)
	if got := h.orch.WorkdirFor("dev-x"); got != filepath.Join(h.workHome, "dev-x") {
		t.Fatalf("bare metal WorkdirFor = %q, want %q", got, filepath.Join(h.workHome, "dev-x"))
	}

	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	sink, err := audit.OpenSQLite(filepath.Join(dir, "audit.db"))
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	t.Cleanup(func() { sink.Close() })
	local := filepath.Join(dir, "mount", "work") // daemon-local view
	host := filepath.Join(dir, "host", "work")   // host view (differs!)
	orch, err := New(Deps{
		Store:        st,
		Audit:        audit.NewBus(sink),
		Backend:      fakeAdapter{newFake()},
		WorkHome:     local,
		WorkHomeHost: host,
		Tenant:       "local",
	})
	if err != nil {
		t.Fatalf("orchestrator: %v", err)
	}
	if got := orch.WorkdirFor("dev-x"); got != filepath.Join(host, "dev-x") {
		t.Fatalf("containerized WorkdirFor = %q, want host view %q", got, filepath.Join(host, "dev-x"))
	}
	// revive probe + capture sweep must stay in the daemon-local namespace:
	// a file visible host-side only must not flip the revive check
	os.MkdirAll(filepath.Join(host, "dev-live"), 0o755)
	os.WriteFile(filepath.Join(host, "dev-live", "asset.txt"), []byte("x"), 0o644)
	meta, err := orch.Create(context.Background(), CreateOpts{Name: "dev-live"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	_ = meta
}

func TestSelfHealSameNameRecreate(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	// body 1
	h.orch.Create(ctx, CreateOpts{Name: "dev-2"})
	// workdir holds an asset
	asset := filepath.Join(h.orch.workHome, "dev-2", "result.txt")
	os.WriteFile(asset, []byte("precious"), 0o644)

	// simulate environment break: registry says error
	h.st.UpdateStatus(resource.NewResourceID("local", resource.TypeExecEnv, "dev-2"), resource.StatusError)

	// self-heal: remove + same-name create
	if err := h.orch.Remove(ctx, "local:exec_env:dev-2", false); err != nil {
		t.Fatalf("remove: %v", err)
	}
	meta, err := h.orch.Create(ctx, CreateOpts{Name: "dev-2"})
	if err != nil {
		t.Fatalf("recreate: %v", err)
	}
	if meta.Status != resource.StatusRunning {
		t.Fatalf("revived status = %s", meta.Status)
	}
	// workdir invariant: asset survived
	data, err := os.ReadFile(asset)
	if err != nil || string(data) != "precious" {
		t.Fatalf("workdir asset lost: %v", err)
	}
	// audit carries resource_recreated (self-healing marker)
	evs, _ := h.bus.Query(audit.Query{Tenant: "local", Limit: 50})
	found := false
	for _, e := range evs {
		if e.Action == "resource_recreated" && e.ResourceID == meta.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("audit missing resource_recreated marker")
	}
}

func TestCreateFailureMarksError(t *testing.T) {
	h := newHarness(t)
	h.fb.failCreate = true
	_, err := h.orch.Create(context.Background(), CreateOpts{Name: "dev-3"})
	if err == nil {
		t.Fatal("want error from failing backend")
	}
	// retry-once-then-error: registry has no zombie running record
	got, _ := h.st.GetByName("local", resource.TypeExecEnv, "dev-3")
	if got != nil && got.Status == resource.StatusRunning {
		t.Fatal("failed create must not leave running status")
	}
}

func TestReconcileConfirmsOursAndMarksDead(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	// registered AND daemon has it → confirm (intent completed / status fixed)
	h.orch.Create(ctx, CreateOpts{Name: "alive-1"})
	// simulate a stale record (sandboxd crashed mid-stop): registry says
	// stopped, daemon says running → reconcile corrects to running
	h.st.UpdateStatus(resource.NewResourceID("local", resource.TypeExecEnv, "alive-1"), resource.StatusStopped)
	// registered but daemon lost it → error
	h.orch.Create(ctx, CreateOpts{Name: "lost-1"})
	h.fb.mu.Lock()
	delete(h.fb.containers, "lost-1")
	h.fb.mu.Unlock()
	// daemon has it but the registry doesn't → NOT ours. The registry is the
	// single record of what we manage; a container we never recorded belongs
	// to someone else (shared daemon). Reported, never claimed, never deleted.
	h.fb.mu.Lock()
	h.fb.containers["foreign-1"] = true
	h.fb.mu.Unlock()

	report, err := h.orch.Reconcile(ctx)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if report.Adopted != 1 {
		t.Fatalf("adopted = %d, want 1 (alive-1)", report.Adopted)
	}
	if report.MarkedError != 1 {
		t.Fatalf("markedError = %d, want 1 (lost-1)", report.MarkedError)
	}
	got, _ := h.st.GetByName("local", resource.TypeExecEnv, "lost-1")
	if got.Status != resource.StatusError {
		t.Fatalf("lost-1 status = %s, want error", got.Status)
	}
	if len(report.Unmanaged) != 1 || report.Unmanaged[0] != "foreign-1" {
		t.Fatalf("unmanaged = %v, want [foreign-1]", report.Unmanaged)
	}
	if foreign, _ := h.st.GetByName("local", resource.TypeExecEnv, "foreign-1"); foreign != nil {
		t.Fatal("foreign container must stay unregistered — the registry is the authority")
	}
	h.fb.mu.Lock()
	stillThere := h.fb.containers["foreign-1"]
	h.fb.mu.Unlock()
	if !stillThere {
		t.Fatal("foreign container must not be deleted")
	}
	// idempotent: second reconcile is a no-op
	report2, err := h.orch.Reconcile(ctx)
	if err != nil {
		t.Fatalf("reconcile2: %v", err)
	}
	if report2.Adopted != 0 || report2.MarkedError != 0 {
		t.Fatalf("second reconcile not idempotent: %+v", report2)
	}
}

// TestCreateWritesIntentBeforeBody: the registry row lands before the
// container exists — a crash in between leaves a row we own (never an
// unclaimed daemon container).
func TestCreateWritesIntentBeforeBody(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.orch.Create(ctx, CreateOpts{Name: "intent-1", Image: "alpine:3"}); err != nil {
		t.Fatalf("create: %v", err)
	}
	m, err := h.st.GetByName("local", resource.TypeExecEnv, "intent-1")
	if err != nil || m == nil {
		t.Fatalf("registry row missing: %v", err)
	}
	if m.Status != resource.StatusRunning {
		t.Fatalf("status = %s, want running", m.Status)
	}
	if m.Image != "alpine:3" {
		t.Fatalf("image = %q, want alpine:3 (the DB records what the body is)", m.Image)
	}
}

// TestCreateFailureLeavesErrorRow: a failed create leaves an error row (the
// two-step self-heal precondition), never a running record.
func TestCreateFailureLeavesErrorRow(t *testing.T) {
	h := newHarness(t)
	h.fb.failCreate = true
	if _, err := h.orch.Create(context.Background(), CreateOpts{Name: "dev-3"}); err == nil {
		t.Fatal("want error from failing backend")
	}
	m, _ := h.st.GetByName("local", resource.TypeExecEnv, "dev-3")
	if m == nil {
		t.Fatal("failed create must leave an error row (self-heal precondition)")
	}
	if m.Status != resource.StatusError {
		t.Fatalf("status = %s, want error", m.Status)
	}
}

func TestConcurrentLifecycleConflicts(t *testing.T) {
	h := newHarness(t)
	// one op holds the lock; the second must conflict, not queue
	if _, err := h.orch.Create(context.Background(), CreateOpts{Name: "dev-4"}); err != nil {
		t.Fatalf("setup create: %v", err)
	}
	release, err := h.orch.AcquireLifecycle("local:exec_env:dev-4", "test-hold")
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	defer release()
	_, err = h.orch.Create(context.Background(), CreateOpts{Name: "dev-4"})
	// duplicate name would be ErrExists; to isolate the conflict path use Remove
	err = h.orch.Remove(context.Background(), "local:exec_env:dev-4", false)
	if err == nil || !resource.IsConflict(err) {
		t.Fatalf("want ErrConflict, got %v", err)
	}
}

// TestRemoveByName resolves the bare name to the canonical resource id
// (the name is the address of an asset — agents think in names).
func TestRemoveByName(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.orch.Create(ctx, CreateOpts{Name: "byname"}); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := h.orch.Remove(ctx, "byname", false); err != nil {
		t.Fatalf("remove by name: %v", err)
	}
	if m, _ := h.st.GetByName("local", resource.TypeExecEnv, "byname"); m != nil {
		t.Fatal("registry record must be gone after remove")
	}
	if err := h.orch.Remove(ctx, "byname", false); err == nil {
		t.Fatal("remove of unknown name must fail loudly")
	}
}

// TestStatusShapeAndContent: collections are name-keyed maps, `default` is a
// pointer into docker, every env row carries its network address, and the
// overview stays shallow (no backend/created/id — those are inspect's job).
func TestStatusShapeAndContent(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.orch.Create(ctx, CreateOpts{Name: "env-a", Image: "alpine:3"}); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := h.orch.Create(ctx, CreateOpts{Name: "env-b", Image: "busybox:1"}); err != nil {
		t.Fatalf("create: %v", err)
	}
	st, err := h.orch.Status(ctx)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	envs, ok := st["docker"].(map[string]any)
	if !ok {
		t.Fatalf("docker must be a name-keyed map, got %T", st["docker"])
	}
	if len(envs) != 2 {
		t.Fatalf("envs = %d entries, want 2", len(envs))
	}
	row, ok := envs["env-a"].(map[string]any)
	if !ok {
		t.Fatalf("envs[env-a] must be an object, got %T", envs["env-a"])
	}
	if row["image"] != "alpine:3" {
		t.Fatalf("image = %v, want alpine:3", row["image"])
	}
	if row["workdir"] == "" {
		t.Fatal("env row must carry its workdir")
	}
	// shallow discipline: identity and provenance live in inspect, not in the
	// overview (backend is implied by the axis key, id repeats the name)
	for _, k := range []string{"backend", "created", "created_at", "id"} {
		if _, ok := row[k]; ok {
			t.Fatalf("status row must stay shallow — %q belongs to resource_inspect", k)
		}
	}
	net, ok := row["network"].(map[string]any)
	if !ok {
		t.Fatalf("env row must carry its network address, got %T", row["network"])
	}
	if net["ip"] != "172.20.0.7" || net["dns"] != "env-a" || net["name"] != "sandbox" {
		t.Fatalf("network = %v, want ip/dns/name", net)
	}
	// default is a pointer (scalar naming one env), not a peer collection
	def, ok := st["default"].(string)
	if !ok {
		t.Fatalf("default must be a string pointer, got %T", st["default"])
	}
	if def != "env-a" && def != "env-b" {
		t.Fatalf("default = %q, must name one of the envs", def)
	}
	if _, ok := envs[def]; !ok {
		t.Fatalf("default %q must exist in envs", def)
	}
	// ssh is a collection too (empty here — no declared machines); the key
	// names the deployed axis, not an abstract category
	if _, ok := st["ssh"].(map[string]any); !ok {
		t.Fatalf("ssh must be a name-keyed map, got %T", st["ssh"])
	}
	if _, ok := st["envs"]; ok {
		t.Fatal("payload must name the deployed axis (docker), not the abstract category")
	}
}

// TestInspectIsTheDeepView: inspect carries identity and provenance that
// status deliberately omits (backend/created_at/id + the shallow facts).
func TestInspectIsTheDeepView(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.orch.Create(ctx, CreateOpts{Name: "deep-1", Image: "alpine:3"}); err != nil {
		t.Fatalf("create: %v", err)
	}
	ins, err := h.orch.Inspect(ctx, "deep-1", 0)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	for _, k := range []string{"id", "name", "type", "backend", "created_at", "image", "workdir"} {
		if _, ok := ins[k]; !ok {
			t.Fatalf("inspect must carry %q", k)
		}
	}
	if ins["id"] != "local:exec_env:deep-1" {
		t.Fatalf("id = %v", ins["id"])
	}
	if ins["backend"] != "docker" {
		t.Fatalf("backend = %v, want docker", ins["backend"])
	}
	if _, ok := ins["network"]; !ok {
		t.Fatal("inspect must carry the network address too")
	}
}

// TestDurableFlagContract (D-28): the fence→safe-box reframing enforced by
// evidence — docker axis durable ⇔ path under /workspace (the invariant zone);
// ssh axis durable everywhere (machine-is-env). Table-driven so the contract
// has teeth.
func TestDurableFlagContract(t *testing.T) {
	h := newHarness(t)
	cases := []struct {
		machine string
		path    string
		want    bool
		note    string
	}{
		{"", "/workspace/a.txt", true, "docker workspace = invariant zone"},
		{"", "/workspace/deep/nested/cfg.yaml", true, "workspace subtree"},
		{"", "/workspace", true, "workspace root itself"},
		{"", "/workspace/../escape", false, "path escape leaves the zone"},
		{"", "/etc/nginx/nginx.conf", false, "system path = free zone, not durable"},
		{"", "/var/log/app.log", false, "log path"},
		{"", "relative/path.txt", false, "relative paths are not the invariant"},
		{"loop", "/etc/hosts", true, "ssh whole machine durable (machine-is-env)"},
		{"loop", "/home/u/notes.txt", true, "ssh home durable"},
	}
	for _, c := range cases {
		if got := h.orch.PathDurable(c.machine, c.path); got != c.want {
			t.Errorf("PathDurable(%q, %q) = %v, want %v (%s)", c.machine, c.path, got, c.want, c.note)
		}
	}
}

// ---- session-cap notice (AD-028 revised: notice-soft, never hard-refuse) ----

// newSessionHarness wires an orchestrator whose "m1" machine routes to a fake
// OpenSession backend, so shell_new works without docker or sshd.
func newSessionHarness(t *testing.T) (*Orchestrator, *audit.Bus) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	sink, err := audit.OpenSQLite(filepath.Join(dir, "audit.db"))
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	t.Cleanup(func() { sink.Close() })
	bus := audit.NewBus(sink)
	backends := map[string]any{"m1": newFake(), "m2": newFake()}
	orch, err := New(Deps{
		Store:    st,
		Audit:    bus,
		Backend:  fakeAdapter{newFake()},
		WorkHome: filepath.Join(dir, "work_home"),
		Tenant:   "local",
		Backends: backends,
	})
	if err != nil {
		t.Fatalf("orchestrator: %v", err)
	}
	return orch, bus
}

func TestSessionCapNoticeFiresAtThreshold(t *testing.T) {
	orch, _ := newSessionHarness(t)
	// 3 opens: below the cap, no notice.
	for i := 0; i < 3; i++ {
		info, err := orch.ShellNew(context.Background(), "m1", "")
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		if info.Notice != "" {
			t.Fatalf("notice fired below cap (open %d): %q", i, info.Notice)
		}
	}
	// 4th open: must SUCCEED and carry the cap notice (inform, don't refuse).
	info, err := orch.ShellNew(context.Background(), "m1", "")
	if err != nil {
		t.Fatalf("4th open must not be refused: %v", err)
	}
	if info.Notice == "" {
		t.Fatal("4th concurrent session missing cap notice")
	}
	// 5th: still succeeds, still notices.
	info, err = orch.ShellNew(context.Background(), "m1", "")
	if err != nil {
		t.Fatalf("5th open must not be refused: %v", err)
	}
	if info.Notice == "" {
		t.Fatal("5th concurrent session missing cap notice")
	}
}

// ---- idle lifecycle (AD-041) ----

// fakeMachineConn scripts the connection face for the idle sweep tests.
type fakeMachineConn struct {
	mu      sync.Mutex
	disc    []string
	connErr map[string]error
}

func (f *fakeMachineConn) Connect(_ context.Context, machine string) (string, error) {
	if err := f.connErr[machine]; err != nil {
		return "disconnected", err
	}
	return "connected", nil
}

func (f *fakeMachineConn) Disconnect(machine string) error {
	f.mu.Lock()
	f.disc = append(f.disc, machine)
	f.mu.Unlock()
	return nil
}

func (f *fakeMachineConn) Declared() []string { return []string{"m1", "m2"} }

func (f *fakeMachineConn) disconnected() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.disc...)
}

func TestSessionIdleSweepClosesIdleSkipsBusy(t *testing.T) {
	orch, bus := newSessionHarness(t)
	orch.sessionIdle = 100 * time.Millisecond

	s1, err := orch.ShellNew(context.Background(), "m1", "sleeper")
	if err != nil {
		t.Fatalf("shell_new: %v", err)
	}
	s2, err := orch.ShellNew(context.Background(), "m1", "busy")
	if err != nil {
		t.Fatalf("shell_new: %v", err)
	}
	// busy session: fake pipes never produce a marker, so Send times out and
	// the session stays busy past s1's sweep horizon. Send's third arg is
	// SECONDS — 1s keeps the test fast while covering the 150ms sweep gate.
	sentDone := make(chan struct{})
	go func() {
		_, _ = orch.ShellExecInSession(context.Background(), s2.ID, "long-running", 1)
		close(sentDone)
	}()
	time.Sleep(150 * time.Millisecond) // s1 idle beyond TTL; s2 busy

	if n := orch.sessionIdlePass(orch.sessionIdle, time.Now()); n != 1 {
		t.Fatalf("sessionIdlePass swept %d sessions, want 1 (busy one skipped)", n)
	}
	// ruling 4: the swept session vanished from status; the busy one remains
	if shells := orch.shellsKey(); len(shells) != 1 {
		t.Fatalf("status shells = %d rows, want 1 (idle one gone, busy one kept)", len(shells))
	}
	if _, err := orch.ShellExecInSession(context.Background(), s1.ID, "echo hi", 5); err == nil {
		t.Fatal("exec into swept session must fail (not found)")
	}
	// ruling 5: the sweep audited the close (piggyback delivers it)
	rows, err := bus.Query(audit.Query{Tenant: "local", Limit: 10})
	if err != nil {
		t.Fatalf("audit query: %v", err)
	}
	found := false
	for _, r := range rows {
		if r.Action == "shell_idle_closed" {
			found = true
		}
	}
	if !found {
		t.Fatal("shell_idle_closed audit event missing")
	}
	// busy session survives its own sweep pass once idle... and even busy:
	if n := orch.sessionIdlePass(orch.sessionIdle, time.Now()); n != 0 {
		t.Fatalf("second pass swept %d, want 0 (busy session immune)", n)
	}
	orch.mu.Lock()
	busy := orch.sessions[s2.ID]
	orch.mu.Unlock()
	// wait out the busy Send (1s timeout) AND its post-Send lastUsed write,
	// then backdate the idle clock: a busy→idle transition re-arms the
	// sweep (the idle timer only runs while non-busy)
	<-sentDone
	busy.lastUsed = time.Now().Add(-time.Hour)
	if n := orch.sessionIdlePass(orch.sessionIdle, time.Now()); n != 1 {
		t.Fatal("busy-but-stale session must sweep once idle again")
	}
}

func TestMachineIdleSweepGuardsAndParks(t *testing.T) {
	orch, bus := newSessionHarness(t)
	mc := &fakeMachineConn{connErr: map[string]error{}}
	orch.machineConn = mc
	// CI-flake harden (2026-12-25): the wall clock must not race the test.
	// A 100ms TTL made m1 (touched once at test start) age out mid-test on
	// slow runners — m1 got swept too, tripping whichever guard assertion
	// ran next (seen: "sweep count = 2, want 1" and the guard-3 message).
	// Hour-scale windows: fresh means "touched seconds ago << 1h", stale
	// means "-2h >> 1h" — the test's intent without the stopwatch.
	orch.machineIdle = time.Hour
	orch.machineUsed = map[string]time.Time{}
	orch.machineInflight = map[string]int{}
	orch.gates = map[string]*sync.RWMutex{}

	stale := time.Now().Add(-2 * time.Hour)
	orch.machineTouch("m1")
	orch.machineUsed["m2"] = stale // idle beyond the window

	// guard 0 (self-review fix): a machine with NO clock entry never sweeps
	// at first cut — but the compose/hot-reload seeds declarations, so the
	// seeded default is "aging from declaration"
	orch.machineSeed("m2")
	orch.machineUsed["m2"] = stale

	// guard 1: in-flight blocking work holds the machine
	orch.machineBusyEnter("m2")
	if n := orch.machineIdlePass(orch.machineIdle, time.Now()); n != 0 {
		t.Fatal("busy machine must never be swept")
	}
	orch.machineBusyExit("m2") // idle clock restarts → fresh again

	// guard 2: a live session keeps the machine
	s, err := orch.ShellNew(context.Background(), "m2", "")
	if err != nil {
		t.Fatalf("shell_new: %v", err)
	}
	orch.machineUsed["m2"] = stale
	if n := orch.machineIdlePass(orch.machineIdle, time.Now()); n != 0 {
		t.Fatal("machine with a live session must never be swept")
	}
	orch.ShellRemove(s.ID)

	// guard 3: a running async handle keeps the machine (ledger truth)
	h := store.Handle{ID: "cp-abc1", EnvID: "local:exec_env:m2", PGID: 42, Cmd: "x", State: store.HandleRunning, CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	if err := orch.store.PutHandle(h); err != nil {
		t.Fatalf("put handle: %v", err)
	}
	orch.machineUsed["m2"] = stale
	if n := orch.machineIdlePass(orch.machineIdle, time.Now()); n != 0 {
		t.Fatal("machine with running handle must never be swept")
	}
	if orch.machineLastUsed("m2").IsZero() {
		t.Fatal("running-handle guard must restart the idle clock")
	}
	_ = orch.store.MarkHandleDead("cp-abc1", "exited(0)")
	// the death bracket (machineBusyExit in markHandleDead) refreshes the
	// clock — the operator's idle window restarts at death, so backdate to
	// simulate the window having elapsed since
	orch.machineUsed["m2"] = stale

	// all clear: m2 sweeps, m1 (fresh) stays
	if n := orch.machineIdlePass(orch.machineIdle, time.Now()); n != 1 {
		t.Fatalf("sweep count = %d, want 1", n)
	}
	if got := mc.disconnected(); len(got) != 1 || got[0] != "m2" {
		t.Fatalf("disconnected = %v, want [m2]", got)
	}
	// ruling 5: audited for piggyback
	rows, err := bus.Query(audit.Query{Tenant: "local", Limit: 10})
	if err != nil {
		t.Fatalf("audit query: %v", err)
	}
	found := false
	for _, r := range rows {
		if r.Action == "machine_idle_disconnected" && strings.Contains(string(r.ResourceID), "m2") {
			found = true
		}
	}
	if !found {
		t.Fatal("machine_idle_disconnected audit event missing")
	}
}

// TestLongRunNotifyOfflineRowsSilent: disconnect flips the machine's rows
// OFFLINE (ruling 3 ledger honesty) — offline rows never appear in the
// running set, so the notify pass structurally cannot alert about frozen
// truth. After the wake reconcile flips a row dead, it stays silent.
func TestLongRunNotifyOfflineRowsSilent(t *testing.T) {
	orch, bus := newSessionHarness(t)
	mc := &fakeMachineConn{connErr: map[string]error{}}
	orch.machineConn = mc
	orch.machineIdle = time.Hour
	orch.gates = map[string]*sync.RWMutex{}

	now := time.Now()
	old := now.Add(-45 * time.Minute)
	mk := func(id, env string, created time.Time) store.Handle {
		return store.Handle{ID: id, EnvID: resource.ResourceID("local:exec_env:" + env), PGID: 7, Cmd: "sleep 999",
			State: store.HandleRunning, CreatedAt: created.UTC().Format(time.RFC3339)}
	}
	// m1's row will go offline with its machine; m2's row stays running
	if err := orch.store.PutHandle(mk("cp-frozen", "m1", old)); err != nil {
		t.Fatal(err)
	}
	if err := orch.store.PutHandle(mk("cp-live", "m2", old)); err != nil {
		t.Fatal(err)
	}

	// the disconnect flip (what MachineDisconnect/idle-sweep do)
	if n, err := orch.store.MarkMachineOffline(orch.idFor("m1")); err != nil || n != 1 {
		t.Fatalf("offline flip: n=%d err=%v", n, err)
	}

	orch.longRunNotifyPass(now)
	rows, err := bus.Query(audit.Query{Tenant: "local", Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, r := range rows {
		if r.Action == "handle_long_running" {
			got[string(r.ResourceID)] = true
		}
	}
	if len(got) != 1 || !got["local:exec_env:m2"] {
		t.Fatalf("alerts = %v, want only the running row (offline row structurally silent)", got)
	}

	// wake: the reconcile flips the dead row (no online flip exists —
	// ruling 2) — it must never alert even after coming back (it left the
	// running set)
	_ = orch.store.MarkHandleRunning("cp-frozen")
	_ = orch.store.MarkHandleDead("cp-frozen", "exited(0)")
	orch.longRunNotifyPass(now.Add(time.Second))
	rows, _ = bus.Query(audit.Query{Tenant: "local", Limit: 20})
	for _, r := range rows {
		if r.Action == "handle_long_running" && string(r.ResourceID) == "local:exec_env:m1" {
			t.Fatal("reconciled-dead row must never alert")
		}
	}
}

// TestMachineDisconnectFlipsRowsOffline: the explicit disconnect flips the
// machine's running rows to offline BEFORE the channel drops (audit trail
// present). Re-online is GONE (ruling 2, 2026-12-23): offline rows are
// reconciled to exact truth on the next wake — there is no running flip
// without evidence.
func TestMachineDisconnectFlipsRowsOffline(t *testing.T) {
	orch, _ := newSessionHarness(t)
	mc := &fakeMachineConn{connErr: map[string]error{}}
	orch.machineConn = mc
	orch.gates = map[string]*sync.RWMutex{}

	if err := orch.store.PutHandle(store.Handle{ID: "cp-x", EnvID: orch.idFor("m1"), PGID: 7,
		Cmd: "sleep 999", State: store.HandleRunning, ExeEnv: "companion",
		CreatedAt: time.Now().UTC().Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	if _, err := orch.MachineDisconnect("m1"); err != nil {
		t.Fatalf("disconnect: %v", err)
	}
	h, err := orch.store.GetHandle("cp-x")
	if err != nil {
		t.Fatal(err)
	}
	if h.State != store.HandleOffline {
		t.Fatalf("row state after disconnect = %q, want offline", h.State)
	}
	// the flip precedes the channel drop: fakeMachineConn records the
	// disconnect, and the audit trail carries rows_offline. There is no
	// online flip to assert (ruling 2): offline is the resting state until
	// a wake's reconcile sets exact truth.
	h2, _ := orch.store.GetHandle("cp-x")
	if h2.State != store.HandleOffline {
		t.Fatalf("offline must be the resting state after disconnect: %q", h2.State)
	}
}

// TestMachineIdleSweepRunningHandleExemptsUnderGate (ruling 1 + Q1 single
// decision point): a machine with a RUNNING ledger row is a busy machine —
// never parked — and the whole decision (scan + disconnect) happens inside
// the gate's W-lock, so a work op arriving mid-decision queues instead of
// racing the scan-then-disconnect gap (the gap no longer exists).
func TestMachineIdleSweepRunningHandleExemptsUnderGate(t *testing.T) {
	orch, _ := newSessionHarness(t)
	mc := &fakeMachineConn{connErr: map[string]error{}}
	orch.machineConn = mc
	orch.machineIdle = time.Hour
	orch.gates = map[string]*sync.RWMutex{}

	stale := time.Now().Add(-2 * time.Hour)
	orch.machineSeed("m1")
	orch.machineUsed["m1"] = stale
	if err := orch.store.PutHandle(store.Handle{ID: "cp-busy1", EnvID: orch.idFor("m1"), PGID: 7, Cmd: "sleep 999",
		State: store.HandleRunning, ExeEnv: "companion", CreatedAt: time.Now().UTC().Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}

	if n := orch.machineIdlePass(orch.machineIdle, time.Now()); n != 0 {
		t.Fatal("a machine with a running ledger row is busy — never parked (ruling 1)")
	}
	if len(mc.disconnected()) != 0 {
		t.Fatal("no disconnect may fire for a busy machine")
	}
	// the exempt path restarts the idle clock — verify
	if last := orch.machineLastUsed("m1"); time.Since(last) > time.Minute {
		t.Fatal("busy-exempt machine's idle clock must restart")
	}

	// Q1: the sweep holds the gate W-lock for the WHOLE decision — a work
	// op's R-lock queues behind it (block-new-work lock, no re-check gap)
	gate := orch.machineGate("m1")
	gate.Lock()
	locked := make(chan struct{})
	go func() {
		gate.RLock()
		close(locked)
	}()
	select {
	case <-locked:
		t.Fatal("R-lock must queue behind the sweep's W-lock (block-new-work)")
	case <-time.After(50 * time.Millisecond):
		// expected: still waiting
	}
	gate.Unlock()
	<-locked // the queued work op proceeds after the disconnect
}

// longRunNotifyStub ensures the sweep ticker is armed so the notify pass
// runs; machineConn must be non-nil per startMachineIdleSweep's guard.
func TestLongRunNotifyAlertsOnceThenSpaces(t *testing.T) {
	orch, bus := newSessionHarness(t)
	mc := &fakeMachineConn{connErr: map[string]error{}}
	orch.machineConn = mc
	orch.machineIdle = time.Hour // sweep armed; idle window long enough to never fire
	orch.gates = map[string]*sync.RWMutex{}

	now := time.Now()
	old := now.Add(-45 * time.Minute)
	fresh := now.Add(-2 * time.Minute)
	mk := func(id, env string, created time.Time) store.Handle {
		return store.Handle{ID: id, EnvID: resource.ResourceID("local:exec_env:" + env), PGID: 7, Cmd: "sleep 999",
			State: store.HandleRunning, CreatedAt: created.UTC().Format(time.RFC3339)}
	}
	h1 := mk("cp-old1", "m1", old)  // 45min running → alert
	h2 := mk("cp-old2", "m2", old)  // 45min running → alert (per-handle)
	h3 := mk("cp-new", "m1", fresh) // 2min → silent
	if err := orch.store.PutHandle(h1); err != nil {
		t.Fatal(err)
	}
	if err := orch.store.PutHandle(h2); err != nil {
		t.Fatal(err)
	}
	if err := orch.store.PutHandle(h3); err != nil {
		t.Fatal(err)
	}

	orch.longRunNotifyPass(now)
	rows, err := bus.Query(audit.Query{Tenant: "local", Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, r := range rows {
		if r.Action == "handle_long_running" {
			got[string(r.ResourceID)] = true
		}
	}
	if len(got) != 2 || !got["local:exec_env:m1"] || !got["local:exec_env:m2"] {
		t.Fatalf("alerts = %v, want m1+m2 (fresh handle silent)", got)
	}

	// repeat 1s later: same handles must NOT re-alert (≥30min spacing)
	orch.longRunNotifyPass(now.Add(time.Second))
	rows, _ = bus.Query(audit.Query{Tenant: "local", Limit: 20})
	n := 0
	for _, r := range rows {
		if r.Action == "handle_long_running" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("re-alert within spacing window: %d alerts, want 2", n)
	}

	// 31min later: h1/h2 re-alert, terminal handle cleans spacing memory
	later := now.Add(31 * time.Minute)
	_ = orch.store.MarkHandleDead("cp-new", "exited(0)")
	orch.longRunNotifyPass(later)
	rows, _ = bus.Query(audit.Query{Tenant: "local", Limit: 30})
	n = 0
	for _, r := range rows {
		if r.Action == "handle_long_running" {
			n++
		}
	}
	if n != 4 {
		t.Fatalf("after spacing window: %d total alerts, want 4 (2+2)", n)
	}
	orch.notifiedMu.Lock()
	_, still := orch.notifiedHandles["cp-new"]
	orch.notifiedMu.Unlock()
	if still {
		t.Fatal("terminal handle must leave the spacing map")
	}
}

func TestMachineConnectDisconnectToolFace(t *testing.T) {
	orch, _ := newSessionHarness(t)
	mc := &fakeMachineConn{connErr: map[string]error{"m2": fmt.Errorf("ssh refused")}}
	orch.machineConn = mc

	// unknown machine: loud error, no face call
	if _, err := orch.MachineConnect(context.Background(), "nope"); err == nil {
		t.Fatal("connect to undeclared machine must fail")
	}
	if _, err := orch.MachineDisconnect("nope"); err == nil {
		t.Fatal("disconnect of undeclared machine must fail")
	}
	// happy path + idle clock refresh
	if _, err := orch.MachineConnect(context.Background(), "m1"); err != nil {
		t.Fatalf("machine_connect: %v", err)
	}
	if orch.machineLastUsed("m1").IsZero() {
		t.Fatal("machine_connect must refresh the idle clock")
	}
	res, err := orch.MachineDisconnect("m1")
	if err != nil {
		t.Fatalf("machine_disconnect: %v", err)
	}
	if res["state"] != "disconnected" {
		t.Fatalf("disconnect state = %v", res["state"])
	}
	if got := mc.disconnected(); len(got) != 1 || got[0] != "m1" {
		t.Fatalf("disconnected = %v, want [m1]", got)
	}
	// connect error surfaces with state (fail-loud honesty)
	res, err = orch.MachineConnect(context.Background(), "m2")
	if err == nil {
		t.Fatal("connect error must surface")
	}
	if res["error"] == nil || res["state"] != "disconnected" {
		t.Fatalf("error result shape: %v", res)
	}
	// no face wired: honest refusal
	orch2, _ := newSessionHarness(t)
	if _, err := orch2.MachineConnect(context.Background(), "m1"); err == nil || !strings.Contains(err.Error(), "no ssh machines") {
		t.Fatalf("unwired face error = %v", err)
	}
}

func TestSessionCapNoticeClearsAfterRemove(t *testing.T) {
	orch, _ := newSessionHarness(t)
	ids := make([]string, 0, 4)
	for i := 0; i < 4; i++ {
		info, err := orch.ShellNew(context.Background(), "m1", "")
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		ids = append(ids, info.ID)
	}
	// Remove two: live count drops under the cap, next open is silent.
	// (Remove deletes from the registry: 4 - 2 + 1 new = 3 live.)
	for i := 0; i < 2; i++ {
		if !orch.ShellRemove(ids[i]) {
			t.Fatal("shell_remove failed")
		}
	}
	info, err := orch.ShellNew(context.Background(), "m1", "")
	if err != nil {
		t.Fatalf("open after remove: %v", err)
	}
	if info.Notice != "" {
		t.Fatalf("notice should clear after remove, got %q", info.Notice)
	}
}

func TestSessionCapNoticeClearsOnDeath(t *testing.T) {
	orch, _ := newSessionHarness(t)
	for i := 0; i < 4; i++ {
		if _, err := orch.ShellNew(context.Background(), "m1", ""); err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
	}
	// Kill one session by closing its read pipe (unexpected-death path):
	// drain exits, OnDeath runs teardown, Health → terminated, count drops.
	o := orch
	o.mu.Lock()
	victims := make([]*shell.Session, 0, 2)
	for _, rec := range o.sessions {
		victims = append(victims, rec.s)
		if len(victims) == 2 {
			break
		}
	}
	o.mu.Unlock()
	if len(victims) != 2 {
		t.Fatal("expected 2 registered sessions")
	}
	// Terminate two sessions (Close → teardown → drain EOF → terminated):
	// terminated sessions stay registered but must be EXCLUDED from the
	// live count. 2 live + 1 new = 3 < cap → next open is silent.
	for _, v := range victims {
		v.Close()
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if victims[0].Health() == "terminated" && victims[1].Health() == "terminated" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	for i, v := range victims {
		if v.Health() != "terminated" {
			t.Fatalf("victim %d never terminated", i)
		}
	}
	info, err := orch.ShellNew(context.Background(), "m1", "")
	if err != nil {
		t.Fatalf("open after death: %v", err)
	}
	if info.Notice != "" {
		t.Fatalf("terminated session must not count toward cap, got %q", info.Notice)
	}
}

// TestCreateModeNormalization pins the body-mode contract: "" → exec
// (carrier default); "image" passes through; unknown modes are a contract
// ERROR, not a silent fallback (mode drives PID-1 identity — the wrong
// body shape would mislead every later op on the resource).
func TestCreateModeNormalization(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// default: exec carrier
	m, err := h.orch.Create(ctx, CreateOpts{Name: "m-def"})
	if err != nil {
		t.Fatalf("create default: %v", err)
	}
	if m.Mode != resource.ModeExec {
		t.Fatalf("default mode = %q, want exec", m.Mode)
	}

	// explicit image mode passes through
	if _, err := h.orch.Create(ctx, CreateOpts{Name: "m-img", Mode: resource.ModeImage}); err != nil {
		t.Fatalf("create image-mode: %v", err)
	}

	// unknown mode: refused loudly
	if _, err := h.orch.Create(ctx, CreateOpts{Name: "m-bad", Mode: "daemon"}); err == nil {
		t.Fatal("unknown mode must be refused, not silently mapped")
	}
}
