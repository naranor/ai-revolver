package proxy

import (
	"testing"
	"time"
)

func TestExpiredTempBlockKeepsDegradedWhenEWMAStillHigh(t *testing.T) {
	ResetAllFailures()
	origThreshold := GetLatencyThreshold()
	SetLatencyThreshold(1000)
	t.Cleanup(func() {
		SetLatencyThreshold(origThreshold)
		ResetAllFailures()
	})

	RecordSuccess("p-slow", "m1", 4000)
	RecordFailure("p-slow", "m1", 500, nil)

	status, _ := GetModelStatus("p-slow", "m1")
	if status != StatusBlockedTemp {
		t.Fatalf("status after 500 = %v, want blocked temp", status)
	}

	tracker.mu.Lock()
	tracker.failures["p-slow:m1"].blockedUntil = time.Now().Add(-time.Second)
	tracker.mu.Unlock()

	status, reason := GetModelStatus("p-slow", "m1")
	if status != StatusDegraded || reason != ReasonSlow {
		t.Fatalf("expired slow block = status %v reason %v, want degraded/slow", status, reason)
	}
}

func TestExpiredTempBlockReturnsActiveWhenEWMAHealthy(t *testing.T) {
	ResetAllFailures()
	origThreshold := GetLatencyThreshold()
	SetLatencyThreshold(1000)
	t.Cleanup(func() {
		SetLatencyThreshold(origThreshold)
		ResetAllFailures()
	})

	RecordSuccess("p-fast", "m1", 50)
	RecordFailure("p-fast", "m1", 500, nil)

	tracker.mu.Lock()
	tracker.failures["p-fast:m1"].blockedUntil = time.Now().Add(-time.Second)
	tracker.mu.Unlock()

	status, reason := GetModelStatus("p-fast", "m1")
	if status != StatusActive || reason != ReasonNone {
		t.Fatalf("expired healthy block = status %v reason %v, want active/none", status, reason)
	}
}
