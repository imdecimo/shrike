package realtime

import (
	"context"
	"testing"
	"time"
)

func TestPublisherIsNilSafeAndForwards(t *testing.T) {
	var nilPub *Publisher
	nilPub.Publish(1, "round", "ignored")

	h := New(8, 4)
	sub, _, _, err := h.Subscribe(context.Background(), 1, []string{"round"}, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()
	pub := NewPublisher(h)
	pub.Publish(1, "round", "started")
	pub.Publish(1, "bogus", "dropped")
	select {
	case ev := <-sub.Events():
		if ev.Topic != "round" || ev.Data != "started" {
			t.Fatalf("event = %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatalf("publisher did not forward")
	}
}
