package remote

import (
	"errors"
	"net"
	"testing"
	"time"
)

// Stale-drop regression (2026-12-25 prod incident): Park (disconnect) +
// redial (connect) replaces the conn; the OLD conn's EOF then arrives on
// the events pump, and the unguarded drop() used to nil the FRESH conn and
// fire channelDown — re-freezing an already-reconnected machine's rows
// (they stayed offline until the next work op reconciled them).
//
// POSITIVE arm: dropping the CURRENT conn still tears down + flips state.
// NEGATIVE arm: dropping a STALE conn is a logged no-op — fresh conn
// intact, no channel-down flip.

func TestDropCurrentConnTearsDown(t *testing.T) {
	c := smallClient("m-drop-current")
	live := &netConnStub{}
	c.mu.Lock()
	c.conn = live
	c.br = nil
	c.state = "active"
	c.mu.Unlock()

	downFired := make(chan struct{}, 1)
	c.OnChannelDown(func() { downFired <- struct{}{} })
	c.dropConn(live, errors.New("eof on current"))

	c.mu.Lock()
	gone := c.conn == nil && c.state == "disconnected"
	c.mu.Unlock()
	if !gone {
		t.Fatal("current-conn drop must tear down state")
	}
	// fireDown is async (ordered dispatcher): poll briefly instead of
	// asserting synchronously
	for i := 0; i < 50; i++ {
		select {
		case <-downFired:
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
	t.Fatal("channelDown must fire for a live-conn drop")
}

func TestStaleDropIgnored(t *testing.T) {
	c := smallClient("m-drop-stale")
	stale := &netConnStub{}
	fresh := &netConnStub{}
	c.mu.Lock()
	c.conn = fresh // redial already happened
	c.state = "active"
	c.mu.Unlock()

	downFired := make(chan struct{}, 1)
	c.OnChannelDown(func() { downFired <- struct{}{} })
	c.dropConn(stale, errors.New("late eof of a dead conn"))

	c.mu.Lock()
	intact := c.conn == fresh && c.state == "active"
	c.mu.Unlock()
	if !intact {
		t.Fatal("stale drop must NOT tear down the fresh conn (the 2026-12-25 freeze bug)")
	}
	// negative arm needs the dispatcher's verdict too: no fire within a
	// generous window (async hook path must stay silent)
	for i := 0; i < 50; i++ {
		select {
		case <-downFired:
			t.Fatal("stale drop must not fire channelDown (rows would re-freeze)")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// netConnStub satisfies the net.Conn surface dropConn touches (Close only).
type netConnStub struct{ net.Conn }

func (s *netConnStub) Close() error { return nil }

// smallClient builds a CompanionClient without a backend (drop paths touch
// no backend state — the literal mirrors NewCompanionClient's zero value).
func smallClient(machine string) *CompanionClient {
	return &CompanionClient{backend: nil, machine: machine, ownerID: "default",
		state: "disconnected", stopEvents: make(chan struct{}), pending: map[string]chan callResult{}}
}
