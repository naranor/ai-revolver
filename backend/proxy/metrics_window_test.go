package proxy

import (
	"errors"
	"testing"
	"time"
)

func TestMetricsErrorRateUsesLastHundredRequests(t *testing.T) {
	ms := &MetricsStore{
		metrics: make(map[string]*ProviderMetrics),
		window:  time.Minute,
	}

	ms.ReportRequest("windowed", 5, errors.New("first failure"))
	for i := 0; i < 100; i++ {
		ms.ReportRequest("windowed", 10, nil)
	}

	metrics := ms.GetMetrics()["windowed"]
	if metrics.TotalRequests != 101 {
		t.Fatalf("total requests = %d, want 101", metrics.TotalRequests)
	}
	if metrics.TotalErrors != 1 {
		t.Fatalf("total errors = %d, want 1", metrics.TotalErrors)
	}
	if metrics.ErrorRate != 0 {
		t.Fatalf("error rate = %v, want 0 after the first failure left the 100-request window", metrics.ErrorRate)
	}

	ms.ReportRequest("windowed", 0, errors.New("latest failure"))
	metrics = ms.GetMetrics()["windowed"]
	if metrics.ErrorRate != 0.01 {
		t.Fatalf("error rate = %v, want 0.01 for one failure in the last 100", metrics.ErrorRate)
	}
}

func TestMetricsLatencyAverageKeepsLastTenSuccesses(t *testing.T) {
	ms := &MetricsStore{
		metrics: make(map[string]*ProviderMetrics),
		window:  time.Minute,
	}

	ms.ReportRequest("lat", 1000, nil)
	for i := 0; i < 10; i++ {
		ms.ReportRequest("lat", 10, nil)
	}

	metrics := ms.GetMetrics()["lat"]
	if metrics.Latency != 10 {
		t.Fatalf("latency = %v, want 10 after the first sample left the 10-success window", metrics.Latency)
	}
}
