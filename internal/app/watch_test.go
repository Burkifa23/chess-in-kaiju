package app

import (
	"testing"

	"chessinkaiju/internal/network"
)

// A spectator lists the live games, watches one move by move without being
// able to play in it, sees the end, and the finished game leaves the list.
func TestSpectatorWatchesPvP(t *testing.T) {
	s, ctx := newServer(t)
	w, b := pvpPair(t, s, ctx, "5+0")
	spec := connect(t, s, ctx)
	spec.hello("")

	spec.send(network.Msg{T: "live"})
	live := spec.expect("live")
	if len(live.Games) != 1 || live.Games[0].White != "guest" || live.Games[0].TC != "5+0" {
		t.Fatalf("live = %+v", live.Games)
	}
	spec.send(network.Msg{T: "watch", GameID: live.Games[0].ID})
	if m := spec.expect("watching"); m.White != "guest" || m.Black != "guest" {
		t.Fatalf("watching = %+v", m)
	}
	if st := spec.expect("state"); st.Status != "playing" || len(st.Legal) != 0 {
		t.Fatalf("first state %+v", st.State)
	}

	spec.send(network.Msg{T: "move", UCI: "e2e4"}) // a spectator has no seat
	spec.expect("error")
	spec.send(network.Msg{T: "analyze"}) // nor engine help to pass on
	spec.expect("error")

	var last network.Msg
	for i, mv := range []string{"e2e4", "e7e5", "f1c4", "b8c6", "d1h5", "g8f6", "h5f7"} {
		mover := w
		if i%2 == 1 {
			mover = b
		}
		mover.send(network.Msg{T: "move", UCI: mv})
		w.expect("state")
		b.expect("state")
		last = spec.expect("state")
		if last.Last != mv {
			t.Fatalf("spectator saw %q, want %q", last.Last, mv)
		}
	}
	if last.Status != "checkmate" || last.Result != "1-0" {
		t.Fatalf("spectator's end: status=%q result=%q", last.Status, last.Result)
	}

	// The room is gone once its goroutine finishes: poll until it leaves the list.
	for {
		spec.send(network.Msg{T: "live"})
		if len(spec.expect("live").Games) == 0 {
			break
		}
	}
	spec.send(network.Msg{T: "watch", GameID: live.Games[0].ID})
	spec.expect("error")
}

// After unwatch the spectator gets no more states, and can then play.
func TestUnwatchStopsStates(t *testing.T) {
	s, ctx := newServer(t)
	w, b := pvpPair(t, s, ctx, "5+0")
	spec := connect(t, s, ctx)
	spec.hello("")
	spec.send(network.Msg{T: "live"})
	spec.send(network.Msg{T: "watch", GameID: spec.expect("live").Games[0].ID})
	spec.expect("watching")
	spec.expect("state")

	spec.send(network.Msg{T: "unwatch"})
	spec.send(network.Msg{T: "live"}) // handled in order: unwatch is done when this replies
	spec.expect("live")
	w.send(network.Msg{T: "move", UCI: "e2e4"})
	w.expect("state")
	b.expect("state")

	spec.send(network.Msg{T: "queue", Mode: "ai", TC: "5+0"})
	if st := spec.start(); st.Last != "" {
		t.Fatalf("after unwatch the next state should be our own new game, got %+v", st.State)
	}
}
