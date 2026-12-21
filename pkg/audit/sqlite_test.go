package audit

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hs3434/agent-sandbox/pkg/resource"
)

func newSink(t *testing.T) *SQLiteSink {
	t.Helper()
	s, err := OpenSQLite(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestAppendAndQuery(t *testing.T) {
	s := newSink(t)
	e := Event{
		Timestamp: time.Now(), Tenant: "local", Subject: "local:task-1",
		ResourceID: "local:exec_env:dev-1", Action: "shell_exec",
		Outcome: OutcomeOK, Detail: `{"cmd":"ls"}`,
	}
	if err := s.Append(e); err != nil {
		t.Fatalf("append: %v", err)
	}
	got, err := s.Query(Query{Tenant: "local", Limit: 10})
	if err != nil || len(got) != 1 {
		t.Fatalf("query: %v len=%d", err, len(got))
	}
	if got[0].Action != "shell_exec" || got[0].ID == "" {
		t.Fatalf("roundtrip mismatch: %+v", got[0])
	}
}

func TestQueryFilters(t *testing.T) {
	s := newSink(t)
	now := time.Now()
	s.Append(Event{Timestamp: now, Tenant: "local", Action: "a1",
		ResourceID: "local:exec_env:dev-1"})
	s.Append(Event{Timestamp: now, Tenant: "local", Action: "a2",
		ResourceID: "local:exec_env:dev-2"})
	s.Append(Event{Timestamp: now, Tenant: "other", Action: "a3"})

	if got, _ := s.Query(Query{ResourceID: "local:exec_env:dev-2"}); len(got) != 1 || got[0].Action != "a2" {
		t.Fatalf("resource filter: %+v", got)
	}
	if got, _ := s.Query(Query{Tenant: "other"}); len(got) != 1 {
		t.Fatalf("tenant filter: %+v", got)
	}
}

func TestSecretsNeverPlaintext(t *testing.T) {
	s := newSink(t)
	secret := "super-secret-value"
	s.Append(Event{Timestamp: time.Now(), Tenant: "local", Action: "credential_inject",
		Outcome: OutcomeOK, Detail: secret, SecretFingerprint: Fingerprint(secret)})
	got, _ := s.Query(Query{Tenant: "local"})
	// NFR-5: plaintext secrets never persisted — fingerprint instead
	if len(got) != 1 || strings.Contains(got[0].Detail, secret) {
		t.Fatalf("plaintext secret in audit log: %+v", got)
	}
	if got[0].SecretFingerprint == "" {
		t.Fatal("fingerprint missing")
	}
}

// TestPruneRetention: the audit-ledger retention contract (2026-12-18) —
// default-off keeps everything; a positive window deletes only rows older
// than the cutoff; zero/negative window is a hard no-op at this layer
// (negatives are rejected earlier, at config.Validate).
func TestPruneRetention(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.db")
	s, err := OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	old := Event{ID: "old", Timestamp: time.Now().Add(-48 * time.Hour), Tenant: "t", Action: "x", Outcome: "ok"}
	new := Event{ID: "new", Timestamp: time.Now(), Tenant: "t", Action: "x", Outcome: "ok"}
	if err := s.Append(old); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(new); err != nil {
		t.Fatal(err)
	}
	// default-off: days <= 0 prunes nothing
	if n, err := s.Prune(0); err != nil || n != 0 {
		t.Fatalf("Prune(0) = %d, %v — keep-forever must be a no-op", n, err)
	}
	if n, err := s.Prune(-5); err != nil || n != 0 {
		t.Fatalf("Prune(-5) = %d, %v — negative must be a no-op here", n, err)
	}
	// 1-day window: the 48h-old row goes, today's row stays
	n, err := s.Prune(1)
	if err != nil || n != 1 {
		t.Fatalf("Prune(1) = %d, %v — want exactly the old row", n, err)
	}
	got, err := s.Query(Query{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "new" {
		t.Fatalf("post-prune events = %+v — the fresh row must survive", got)
	}
}

// TestQueryTailPinsNewestWindow pins the events-tool fix (found live
// 2026-12-21): a no-cursor query on a grown ledger used to serve the
// OLDEST Limit rows forever — fresh events (a body_died notice, no less)
// were invisible behind the genesis log. Tail=true must return the newest
// window, still ordered oldest→newest within the window, with real Seqs.
func TestQueryTailPinsNewestWindow(t *testing.T) {
	s := newSink(t)
	for i := 0; i < 30; i++ {
		e := Event{
			Timestamp: time.Now(), Tenant: "local",
			ResourceID: resource.ResourceID("local:exec_env:dev"), Action: "shell_exec",
			Outcome: OutcomeOK,
		}
		if err := s.Append(e); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	fresh := Event{
		Timestamp: time.Now(), Tenant: "local",
		ResourceID: "local:exec_env:dev", Action: "body_died", Outcome: Outcome("error"),
	}
	if err := s.Append(fresh); err != nil {
		t.Fatalf("append fresh: %v", err)
	}

	got, err := s.Query(Query{Tenant: "local", Limit: 10, Tail: true})
	if err != nil {
		t.Fatalf("tail query: %v", err)
	}
	if len(got) != 10 {
		t.Fatalf("tail len = %d, want 10", len(got))
	}
	// newest event must be IN the window (it used to be buried at row 31)
	last := got[len(got)-1]
	if last.Action != "body_died" {
		t.Fatalf("tail window ends with %q — fresh event not in the newest window", last.Action)
	}
	// oldest→newest order preserved within the window
	if last.Seq <= got[0].Seq {
		t.Fatalf("tail window not ascending: %d → %d", got[0].Seq, last.Seq)
	}
	// cursor progression: after_seq past the window gets only newer rows
	got2, err := s.Query(Query{Tenant: "local", Limit: 10, AfterSeq: got[0].Seq})
	if err != nil {
		t.Fatalf("after_seq query: %v", err)
	}
	if len(got2) == 0 || got2[0].Seq != got[1].Seq {
		t.Fatalf("after_seq continuation broken: first=%v want seq %d", got2[0].Action, got[1].Seq)
	}
}
