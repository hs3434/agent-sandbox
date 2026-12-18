package remote

import (
	"encoding/json"
	"testing"

	"github.com/hs3434/agent-sandbox/pkg/protocol"
)

// Ghost-handle regression (2026-12-18): a shapeless companion reply used to
// fall through interpret as (nil, nil); the ExecAsync caller keyed a
// write-ahead ledger row on the empty handle id — a "running" row nobody
// could read or kill. interpret must answer every non-transport reply with
// EITHER a well-shaped result OR a typed error; never silence.

func msgOf(t *testing.T, id string, body string) *protocol.Message {
	t.Helper()
	return &protocol.Message{
		ID:  id,
		Raw: json.RawMessage(body),
	}
}

func TestInterpretShapelessReplyIsTypedError(t *testing.T) {
	// envelope with neither result nor error (the ghost shape)
	m := msgOf(t, "r-1", `{"id":"r-1"}`)
	_, err := (*CompanionClient)(nil).interpretForTest(m, "r-1")
	if err == nil {
		t.Fatal("shapeless reply must be a typed error, not (nil, nil)")
	}
	pe, ok := err.(*ProtoError)
	if !ok || pe.Code != "bad_reply" {
		t.Fatalf("want bad_reply ProtoError, got %T %v", err, err)
	}
}

func TestInterpretErrorEnvelopePropagates(t *testing.T) {
	m := msgOf(t, "r-2", `{"id":"r-2","error":{"code":"cap_refused","message":"table full"}}`)
	_, err := (*CompanionClient)(nil).interpretForTest(m, "r-2")
	pe, ok := err.(*protocol.ProtoError)
	if !ok || pe.Code != "cap_refused" {
		t.Fatalf("typed envelope error must propagate as-is, got %T %v", err, err)
	}
}

func TestInterpretResultPasses(t *testing.T) {
	m := msgOf(t, "r-3", `{"id":"r-3","result":{"handle_id":"cp-1","pgid":42}}`)
	res, err := (*CompanionClient)(nil).interpretForTest(m, "r-3")
	if err != nil {
		t.Fatalf("well-shaped result must pass: %v", err)
	}
	if res["handle_id"] != "cp-1" {
		t.Fatalf("handle_id lost in decode: %v", res)
	}
}

func TestInterpretIDMismatchIsTypedError(t *testing.T) {
	// a reply answering a DIFFERENT request must not be accepted as ours
	m := msgOf(t, "r-OTHER", `{"id":"r-OTHER","result":{"handle_id":"cp-x","pgid":1}}`)
	_, err := (*CompanionClient)(nil).interpretForTest(m, "r-1")
	if err == nil {
		t.Fatal("id mismatch must be a typed error")
	}
	pe, ok := err.(*ProtoError)
	if !ok || pe.Code != "reply_mismatch" {
		t.Fatalf("want reply_mismatch ProtoError, got %T %v", err, err)
	}
}

func TestInterpretEmptyWantIDKeepsLenientCorrelation(t *testing.T) {
	// legacy paths (wantID empty — event-pump-era calls) stay permissive
	m := msgOf(t, "r-9", `{"id":"r-9","result":{"ok":true}}`)
	res, err := (*CompanionClient)(nil).interpretForTest(m, "")
	if err != nil {
		t.Fatalf("empty wantID must not reject: %v", err)
	}
	if res["ok"] != true {
		t.Fatalf("result lost: %v", res)
	}
}
