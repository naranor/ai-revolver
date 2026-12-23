package proxy

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ai-proxy/config"
)

func warmupTestConfig(enabled bool, providers ...config.Provider) config.Config {
	return config.Config{
		WarmupEnabled:  enabled,
		WarmupInterval: 3600,
		WarmupDebounce: 1,
		MaxRetries:     5,
		Providers:      providers,
	}
}

func TestWarmupStartDisabledReturnsImmediately(t *testing.T) {
	config.LoadTestConfig(warmupTestConfig(false, config.Provider{
		Name:    "armed",
		Enabled: BoolPtr(true),
		Models:  []config.Model{{Name: "m1"}},
	}))
	t.Cleanup(config.ResetTestConfig)

	done := make(chan struct{})
	go func() {
		NewWarmupManager().Start(context.Background())
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("disabled warmup Start did not return")
	}
}

func TestWarmupStopUnblocksStart(t *testing.T) {
	ResetTestState()
	original := ProxyFunc
	warmed := make(chan struct{})
	var once sync.Once
	ProxyFunc = func(_ context.Context, req Request) (*Response, int, error) {
		if req.IsWarmup {
			once.Do(func() { close(warmed) })
		}
		return &Response{}, 200, nil
	}
	t.Cleanup(func() { ProxyFunc = original })

	config.LoadTestConfig(warmupTestConfig(true, config.Provider{
		Name:     "armed",
		Priority: 1,
		Enabled:  BoolPtr(true),
		Models:   []config.Model{{Name: "m1"}},
	}))
	t.Cleanup(config.ResetTestConfig)

	wm := NewWarmupManager()
	done := make(chan struct{})
	go func() {
		wm.Start(context.Background())
		close(done)
	}()

	select {
	case <-warmed:
	case <-time.After(2 * time.Second):
		t.Fatal("initial warmup did not run")
	}

	wm.Stop()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop did not unblock Start")
	}
}

func TestPeriodicWarmupHitsTop2Only(t *testing.T) {
	ResetTestState()
	original := ProxyFunc
	var mu sync.Mutex
	got := map[string]int{}
	ProxyFunc = func(_ context.Context, req Request) (*Response, int, error) {
		if !req.IsWarmup {
			t.Errorf("periodic warmup sent a non-warmup request: %+v", req)
		}
		mu.Lock()
		got[req.Provider+":"+req.Model]++
		mu.Unlock()
		return &Response{}, 200, nil
	}
	t.Cleanup(func() { ProxyFunc = original })

	cfg := warmupTestConfig(true,
		config.Provider{Name: "p1", Priority: 1, Enabled: BoolPtr(true), Models: []config.Model{{Name: "m1"}, {Name: "m2"}}},
		config.Provider{Name: "p2", Priority: 2, Enabled: BoolPtr(true), Models: []config.Model{{Name: "m1"}}},
	)
	config.LoadTestConfig(cfg)
	t.Cleanup(config.ResetTestConfig)

	NewWarmupManager().handlePeriodicWarmup()

	mu.Lock()
	defer mu.Unlock()
	if got["p1:m1"] != 1 || got["p2:m1"] != 1 {
		t.Fatalf("top-2 warmup calls = %v, want p1:m1 and p2:m1 once", got)
	}
	if got["p1:m2"] != 0 {
		t.Fatalf("periodic warmup contacted model outside top-2: %v", got)
	}
}

func TestPeriodicWarmupNoopsWhenDisabled(t *testing.T) {
	original := ProxyFunc
	var calls atomic.Int32
	ProxyFunc = func(context.Context, Request) (*Response, int, error) {
		calls.Add(1)
		return &Response{}, 200, nil
	}
	t.Cleanup(func() { ProxyFunc = original })

	config.LoadTestConfig(warmupTestConfig(false, config.Provider{
		Name:    "armed",
		Enabled: BoolPtr(true),
		Models:  []config.Model{{Name: "m1"}},
	}))
	t.Cleanup(config.ResetTestConfig)

	NewWarmupManager().handlePeriodicWarmup()
	if calls.Load() != 0 {
		t.Fatalf("disabled periodic warmup made %d proxy calls", calls.Load())
	}
}

func TestWarmupSkipsUnknownProviderAndOverlappingSend(t *testing.T) {
	ResetTestState()
	original := ProxyFunc
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	ProxyFunc = func(_ context.Context, req Request) (*Response, int, error) {
		calls.Add(1)
		if req.Provider == "armed" {
			select {
			case <-started:
			default:
				close(started)
			}
			<-release
		}
		return &Response{}, 200, nil
	}
	t.Cleanup(func() { ProxyFunc = original })

	config.LoadTestConfig(warmupTestConfig(true, config.Provider{
		Name:    "armed",
		Enabled: BoolPtr(true),
		Models:  []config.Model{{Name: "m1"}},
	}))
	t.Cleanup(config.ResetTestConfig)

	wm := NewWarmupManager()
	wm.sendWarmupRequest("ghost", "m1")
	if calls.Load() != 0 {
		t.Fatal("unknown provider received a warmup request")
	}

	done := make(chan struct{})
	go func() {
		wm.sendWarmupRequest("armed", "m1")
		close(done)
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("first warmup did not start")
	}

	wm.sendWarmupRequest("armed", "m1")
	if calls.Load() != 1 {
		close(release)
		t.Fatalf("overlapping warmup calls = %d, want 1", calls.Load())
	}

	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("first warmup did not finish")
	}
}

func TestWarmupDebounceCanceledWhenModelLeavesTop2(t *testing.T) {
	ResetTestState()
	original := ProxyFunc
	var mu sync.Mutex
	got := map[string]int{}
	ProxyFunc = func(_ context.Context, req Request) (*Response, int, error) {
		mu.Lock()
		got[req.Provider+":"+req.Model]++
		mu.Unlock()
		return &Response{}, 200, nil
	}
	t.Cleanup(func() { ProxyFunc = original })

	p1 := config.Provider{Name: "p1", Priority: 1, Enabled: BoolPtr(true), Models: []config.Model{{Name: "m1"}}}
	p2 := config.Provider{Name: "p2", Priority: 1, Enabled: BoolPtr(true), Models: []config.Model{{Name: "m1"}}}
	config.LoadTestConfig(warmupTestConfig(true, p1))
	t.Cleanup(config.ResetTestConfig)

	wm := NewWarmupManager()
	debounceTimers := make(map[string]*time.Timer)
	lastTop2 := map[string]bool{"p1:m1": true}

	config.LoadTestConfig(warmupTestConfig(true, p1, p2))
	lastTop2 = wm.handleStatusChange(lastTop2, debounceTimers)
	if _, ok := debounceTimers["p2:m1"]; !ok {
		t.Fatal("new top-2 model did not start a debounce timer")
	}

	config.LoadTestConfig(warmupTestConfig(true, p1))
	_ = wm.handleStatusChange(lastTop2, debounceTimers)
	if _, ok := debounceTimers["p2:m1"]; ok {
		t.Fatal("debounce timer survived after the model left top-2")
	}

	time.Sleep(1200 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if got["p2:m1"] != 0 {
		t.Fatalf("canceled debounce still warmed p2:m1 (%d calls)", got["p2:m1"])
	}
}
