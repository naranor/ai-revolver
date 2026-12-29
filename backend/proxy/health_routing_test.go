package proxy

import (
	"testing"
	"time"
)

func TestRecordSuccessBlendsEWMALatency(t *testing.T) {
	ResetAllFailures()
	origThreshold := GetLatencyThreshold()
	SetLatencyThreshold(150)
	t.Cleanup(func() {
		SetLatencyThreshold(origThreshold)
		ResetAllFailures()
	})

	RecordSuccess("blend", "m1", 100)
	if got := GetModelLatency("blend", "m1"); got != 100 {
		t.Fatalf("first sample latency = %d, want 100", got)
	}

	// EWMA: 0.8*100 + 0.2*200 = 120, still under the 150ms threshold.
	RecordSuccess("blend", "m1", 200)
	if got := GetModelLatency("blend", "m1"); got != 120 {
		t.Fatalf("blended latency = %d, want 120", got)
	}
	if status, _ := GetModelStatus("blend", "m1"); status != StatusActive {
		t.Fatalf("status after blend = %v, want active", status)
	}

	// EWMA: 0.8*120 + 0.2*400 = 176, now above the threshold.
	RecordSuccess("blend", "m1", 400)
	if got := GetModelLatency("blend", "m1"); got != 176 {
		t.Fatalf("degraded latency = %d, want 176", got)
	}
	status, reason := GetModelStatus("blend", "m1")
	if status != StatusDegraded || reason != ReasonSlow {
		t.Fatalf("status = %v reason = %v, want degraded/slow", status, reason)
	}
}

func TestLatencyThresholdZeroDisablesDegradation(t *testing.T) {
	ResetAllFailures()
	origThreshold := GetLatencyThreshold()
	SetLatencyThreshold(0)
	t.Cleanup(func() {
		SetLatencyThreshold(origThreshold)
		ResetAllFailures()
	})

	RecordSuccess("nolimit", "slow", 50000)
	status, reason := GetModelStatus("nolimit", "slow")
	if status != StatusActive || reason != ReasonNone {
		t.Fatalf("threshold 0 marked model %v/%v, want active", status, reason)
	}
}

func TestGetBestFallbackModelSkipsFatal(t *testing.T) {
	ResetAllFailures()
	origThreshold := GetLatencyThreshold()
	SetLatencyThreshold(1000)
	t.Cleanup(func() {
		SetLatencyThreshold(origThreshold)
		ResetAllFailures()
	})

	RecordSuccess("dead", "fast-but-fatal", 50)
	RecordFailure("dead", "fast-but-fatal", 401, nil)
	RecordSuccess("live", "slow-but-usable", 4000)

	if status, _ := GetModelStatus("dead", "fast-but-fatal"); status != StatusBlockedFatal {
		t.Fatalf("fatal status = %v, want blocked fatal", status)
	}
	if status, _ := GetModelStatus("live", "slow-but-usable"); status != StatusDegraded {
		t.Fatalf("usable status = %v, want degraded", status)
	}

	provider, model, latency := GetBestFallbackModel()
	if provider != "live" || model != "slow-but-usable" {
		t.Fatalf("fallback = %s/%s, want live/slow-but-usable", provider, model)
	}
	if latency != 4000 {
		t.Fatalf("fallback latency = %d, want 4000", latency)
	}
}

func TestCleanupOldEntriesKeepsCurrentlyBlockedModels(t *testing.T) {
	ResetAllFailures()
	t.Cleanup(ResetAllFailures)

	RecordFailure("held", "m1", 500, nil)
	tracker.mu.Lock()
	track := tracker.failures["held:m1"]
	track.lastFailure = time.Now().Add(-2 * failureCooldown)
	track.blockedUntil = time.Now().Add(failureCooldown)
	tracker.mu.Unlock()

	CleanupOldEntries()

	if GetFailureCount("held", "m1") == 0 {
		t.Fatal("cleanup removed a model that is still inside its block window")
	}
	if status, _ := GetModelStatus("held", "m1"); status != StatusBlockedTemp {
		t.Fatalf("status after cleanup = %v, want blocked temp", status)
	}
}
