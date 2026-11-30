package realtime

import (
	"context"
	"testing"
)

func BenchmarkHubPublishFanout(b *testing.B) {
	h := New(64, 128)
	subs := make([]*Subscriber, 0, 100)
	for i := 0; i < 100; i++ {
		sub, _, _, err := h.Subscribe(context.Background(), 1, []string{"scoreboard"}, 0)
		if err != nil {
			b.Fatalf("Subscribe: %v", err)
		}
		subs = append(subs, sub)
	}
	defer func() {
		for _, sub := range subs {
			sub.Close()
		}
	}()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.Publish(1, "scoreboard", i)
		for _, sub := range subs {
			<-sub.Events()
		}
	}
}
