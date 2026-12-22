package proxy

import (
	"testing"
	"time"
)

func drainStatusEvents() {
	for {
		select {
		case <-StatusEvents:
		default:
			return
		}
	}
}

func TestRecordFailureDoesNotBlockWhenStatusEventsFull(t *testing.T) {
	ResetAllFailures()
	drainStatusEvents()
	t.Cleanup(func() {
		drainStatusEvents()
		ResetAllFailures()
	})

	for i := 0; i < cap(StatusEvents); i++ {
		StatusEvents <- ModelStatusEvent{Provider: "filler", Model: "m"}
	}

	done := make(chan struct{})
	go func() {
		RecordFailure("drop-events", "m1", 500, nil)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("RecordFailure blocked while StatusEvents was full")
	}

	status, _ := GetModelStatus("drop-events", "m1")
	if status != StatusBlockedTemp {
		t.Fatalf("status = %v, want BlockedTemp even when the event was dropped", status)
	}
}
