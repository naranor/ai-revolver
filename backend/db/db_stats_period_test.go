package db

import (
	"fmt"
	"testing"
	"time"
)

func TestGetStatsWithPeriodExcludesOldRows(t *testing.T) {
	if _, err := DB.Exec(
		`INSERT INTO requests(timestamp, provider, model, status, latency_ms, is_warmup) VALUES(datetime('now', '-2 hours'), ?, ?, ?, ?, ?)`,
		"period-old", "m", 200, 11, false,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := DB.Exec(
		`INSERT INTO requests(timestamp, provider, model, status, latency_ms, is_warmup) VALUES(datetime('now'), ?, ?, ?, ?, ?)`,
		"period-new", "m", 500, 22, false,
	); err != nil {
		t.Fatal(err)
	}

	hourStats, err := GetStatsWithPeriod("hour")
	if err != nil {
		t.Fatal(err)
	}
	if modelPresent(hourStats, "period-old") {
		t.Fatal("hour window included a two-hour-old request")
	}
	if !modelPresent(hourStats, "period-new") {
		t.Fatal("hour window dropped a current request")
	}

	allStats, err := GetStatsWithPeriod("")
	if err != nil {
		t.Fatal(err)
	}
	if !modelPresent(allStats, "period-old") || !modelPresent(allStats, "period-new") {
		t.Fatal("unfiltered stats dropped inserted rows")
	}
}

func TestStatsHistoryReturnsDeltas(t *testing.T) {
	baseTotal, baseSuccess, baseFailed, baseRL, baseErr := lastHistoryTotals(t)
	stamp := time.Now().UTC().UnixNano()
	firstTS := fmt.Sprintf("2099-01-01 00:00:00.%d", stamp)
	secondTS := fmt.Sprintf("2099-01-01 00:00:00.%d", stamp+1)

	if _, err := DB.Exec(
		`INSERT INTO stats_history(timestamp, total_requests, successful_requests, failed_requests, rate_limit_events, error_events, avg_latency) VALUES(?, ?, ?, ?, ?, ?, 100)`,
		firstTS, baseTotal+10, baseSuccess+8, baseFailed+2, baseRL+1, baseErr,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := DB.Exec(
		`INSERT INTO stats_history(timestamp, total_requests, successful_requests, failed_requests, rate_limit_events, error_events, avg_latency) VALUES(?, ?, ?, ?, ?, ?, 80)`,
		secondTS, baseTotal+15, baseSuccess+12, baseFailed+3, baseRL+1, baseErr+1,
	); err != nil {
		t.Fatal(err)
	}

	var n int
	if err := DB.QueryRow(`SELECT COUNT(*) FROM stats_history`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	history, err := GetStatsHistory(n)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) < 2 {
		t.Fatalf("history length = %d, want at least 2", len(history))
	}

	prev := history[len(history)-2]
	last := history[len(history)-1]
	if prev["total_requests"] != 10 || prev["successful_requests"] != 8 || prev["failed_requests"] != 2 {
		t.Fatalf("first snapshot deltas = %#v", prev)
	}
	if last["total_requests"] != 5 || last["successful_requests"] != 4 || last["failed_requests"] != 1 {
		t.Fatalf("request deltas = %#v after %#v", last, prev)
	}
	if last["rate_limit_events"] != 0 || last["error_events"] != 1 {
		t.Fatalf("event deltas = %#v", last)
	}
	if last["avg_latency"] != 80 {
		t.Fatalf("avg_latency = %#v, want 80", last["avg_latency"])
	}
}

func lastHistoryTotals(t *testing.T) (total, success, failed, rateLimits, errors int) {
	t.Helper()
	err := DB.QueryRow(
		`SELECT total_requests, successful_requests, failed_requests, rate_limit_events, error_events FROM stats_history ORDER BY timestamp DESC, id DESC LIMIT 1`,
	).Scan(&total, &success, &failed, &rateLimits, &errors)
	if err != nil {
		return 0, 0, 0, 0, 0
	}
	return total, success, failed, rateLimits, errors
}

func TestEnqueueDoesNotBlockWhenQueueFull(t *testing.T) {
	job := dbJob{typ: jobRequest, provider: "queue-fill", model: "m", status: 200, latency: 1}
	deadline := time.Now().Add(time.Second)
	filled := false
	for time.Now().Before(deadline) {
		select {
		case dbChan <- job:
		default:
			filled = true
		}
		if filled {
			break
		}
	}
	if !filled {
		t.Fatal("could not fill the stats queue")
	}

	done := make(chan struct{})
	go func() {
		enqueue(dbJob{typ: jobRequest, provider: "dropped", model: "m", status: 200, latency: 1})
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("enqueue blocked on a full queue")
	}

	drainDeadline := time.Now().Add(2 * time.Second)
	for len(dbChan) > 0 {
		if time.Now().After(drainDeadline) {
			t.Fatal("stats queue did not drain after the full-queue test")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestEnqueueNoopsBeforeInit(t *testing.T) {
	prev := initialized
	initialized = false
	t.Cleanup(func() { initialized = prev })

	done := make(chan struct{})
	go func() {
		enqueue(dbJob{typ: jobError, provider: "uninit"})
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("enqueue blocked before InitDB")
	}
}

func modelPresent(stats map[string]interface{}, provider string) bool {
	models, _ := stats["models"].([]map[string]interface{})
	for _, model := range models {
		if model["provider"] == provider {
			return true
		}
	}
	return false
}
