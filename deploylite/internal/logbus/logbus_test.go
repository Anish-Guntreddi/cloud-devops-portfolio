package logbus

import (
	"context"
	"testing"
	"time"
)

func TestFanoutToSubscriber(t *testing.T) {
	bus := New(nil) // nil pool: fanout only, no persistence.
	ch, cancel := bus.Subscribe(42)
	defer cancel()

	bus.AppendLine(context.Background(), 42, "hello")
	bus.AppendLine(context.Background(), 42, "world")

	got := drain(t, ch, 2)
	if got[0] != "hello" || got[1] != "world" {
		t.Fatalf("unexpected lines: %v", got)
	}
}

func TestUnsubscribedBuildNotDelivered(t *testing.T) {
	bus := New(nil)
	ch, cancel := bus.Subscribe(1)
	defer cancel()

	// Different build id; subscriber should receive nothing.
	bus.AppendLine(context.Background(), 2, "other")
	select {
	case line := <-ch:
		t.Fatalf("unexpected line for other build: %q", line)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestCancelStopsDelivery(t *testing.T) {
	bus := New(nil)
	ch, cancel := bus.Subscribe(7)
	cancel()
	// Channel is closed after cancel; receiving yields zero value + closed.
	if _, ok := <-ch; ok {
		t.Fatalf("expected channel to be closed after cancel")
	}
	// Appending after cancel must not panic.
	bus.AppendLine(context.Background(), 7, "late")
}

func drain(t *testing.T, ch <-chan string, n int) []string {
	t.Helper()
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		select {
		case line := <-ch:
			out = append(out, line)
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for line %d/%d", i+1, n)
		}
	}
	return out
}
