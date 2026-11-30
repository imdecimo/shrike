package realtime

import (
	"context"
	"testing"
	"time"
)

func TestHubSeqReplayAndSnapshot(t *testing.T) {
	h := New(3, 4)
	h.Publish(1, "scoreboard", "a")
	h.Publish(1, "scoreboard", "b")
	h.Publish(1, "scoreboard", "c")
	h.Publish(1, "scoreboard", "d") // ring holds b,c,d

	sub, replay, needSnapshot, err := h.Subscribe(context.Background(), 1, []string{"scoreboard"}, 1)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()
	if needSnapshot {
		t.Fatalf("since=1 with ring b..d should not need snapshot")
	}
	if len(replay) != 3 || replay[0].Seq != 2 || replay[2].Seq != 4 {
		t.Fatalf("replay = %+v", replay)
	}

	if sub2, _, needSnapshot, _ := h.Subscribe(context.Background(), 1, []string{"scoreboard"}, 0); !needSnapshot {
		t.Fatalf("since=0 should need snapshot")
	} else {
		sub2.Close()
	}
	// Ring now holds 3,4,5: since=1 needs event 2, which has been evicted.
	h.Publish(1, "scoreboard", "e")
	if sub3, _, needSnapshot, _ := h.Subscribe(context.Background(), 1, []string{"scoreboard"}, 1); !needSnapshot {
		t.Fatalf("since older than ring should need snapshot")
	} else {
		sub3.Close()
	}
}

func TestHubFiltersTopicsAndDelivers(t *testing.T) {
	h := New(16, 4)
	sub, _, _, err := h.Subscribe(context.Background(), 1, []string{"round"}, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()
	h.Publish(1, "scoreboard", "ignored")
	h.Publish(1, "round", "round-1")
	select {
	case ev := <-sub.Events():
		if ev.Topic != "round" || ev.Data != "round-1" {
			t.Fatalf("event = %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatalf("round event not delivered")
	}
}

func TestHubSlowSubscriberIsClosed(t *testing.T) {
	h := New(16, 1)
	sub, _, _, _ := h.Subscribe(context.Background(), 1, []string{"scoreboard"}, 0)
	defer sub.Close()
	h.Publish(1, "scoreboard", 1)
	h.Publish(1, "scoreboard", 2) // buffer full -> close
	deadline := time.After(time.Second)
	for {
		select {
		case _, ok := <-sub.Events():
			if !ok {
				return
			}
		case <-deadline:
			t.Fatalf("slow subscriber was not closed")
		}
	}
}

func TestHubAheadSinceNeedsSnapshot(t *testing.T) {
	h := New(8, 4)
	h.Publish(1, "scoreboard", "a")
	h.Publish(1, "scoreboard", "b")
	h.Publish(1, "scoreboard", "c")
	h.Publish(1, "scoreboard", "d") // ring holds 1..4

	sub, replay, needSnapshot, err := h.Subscribe(context.Background(), 1, []string{"scoreboard"}, 99)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()
	if !needSnapshot {
		t.Fatalf("since=99 ahead of seq=4 should need snapshot")
	}
	if len(replay) != 0 {
		t.Fatalf("replay = %+v", replay)
	}
}

func TestHubDropsIdleEventState(t *testing.T) {
	h := New(4, 4)
	sub, _, _, err := h.Subscribe(context.Background(), 9, []string{"round"}, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	sub.Close()
	h.mu.Lock()
	_, exists := h.states[9]
	h.mu.Unlock()
	if exists {
		t.Fatalf("idle event state was not reclaimed")
	}
}

func TestHubSeqContinuesAfterReclaim(t *testing.T) {
	h := New(4, 4)
	h.Publish(9, "round", "a")
	h.Publish(9, "round", "b")
	h.Publish(9, "round", "c")
	sub, _, _, err := h.Subscribe(context.Background(), 9, []string{"round"}, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	sub.Close()
	if got := h.CurrentSeq(9); got != 3 {
		t.Fatalf("CurrentSeq after reclaim = %d, want 3", got)
	}
	// With no publish since the reclaim the ring is gone but the watermark is
	// not; since == watermark must ask for a snapshot, not silently replay.
	sub2, replay, needSnapshot, err := h.Subscribe(context.Background(), 9, []string{"round"}, 3)
	if err != nil {
		t.Fatalf("Subscribe since=3 after reclaim: %v", err)
	}
	if !needSnapshot || len(replay) != 0 {
		t.Fatalf("since=3 after reclaim needSnapshot=%v replay=%+v", needSnapshot, replay)
	}
	sub2.Close()
	h.Publish(9, "round", "d")
	if got := h.CurrentSeq(9); got != 4 {
		t.Fatalf("CurrentSeq after publish = %d, want 4", got)
	}
	sub4, replay, needSnapshot, err := h.Subscribe(context.Background(), 9, []string{"round"}, 3)
	if err != nil {
		t.Fatalf("Subscribe since=3: %v", err)
	}
	defer sub4.Close()
	if needSnapshot {
		t.Fatalf("since=3 should replay, not snapshot")
	}
	if len(replay) != 1 || replay[0].Seq != 4 {
		t.Fatalf("replay = %+v, want exactly seq 4", replay)
	}
	sub3, replay, needSnapshot, err := h.Subscribe(context.Background(), 9, []string{"round"}, 0)
	if err != nil {
		t.Fatalf("Subscribe since=0: %v", err)
	}
	defer sub3.Close()
	if !needSnapshot || len(replay) != 0 {
		t.Fatalf("since=0 needSnapshot=%v replay=%+v", needSnapshot, replay)
	}
}

func TestHubSnapshot(t *testing.T) {
	h := New(4, 4)
	h.SetSnapshot(func(_ context.Context, eventID int64, topic string) (any, error) {
		return map[string]any{"event_id": eventID, "topic": topic}, nil
	})
	v, err := h.Snapshot(context.Background(), 7, "round")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if v.(map[string]any)["event_id"] != int64(7) {
		t.Fatalf("snapshot = %+v", v)
	}
}
