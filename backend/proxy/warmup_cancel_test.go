package proxy

import (
	"ai-proxy/config"
	"context"
	"sync"
	"testing"
	"time"
)

func TestWarmupStartStopsOnContextCancel(t *testing.T) {
	ResetTestState()
drain:
	for {
		select {
		case <-StatusEvents:
		default:
			break drain
		}
	}

	config.LoadTestConfig(config.Config{
		WarmupEnabled:  true,
		WarmupInterval: 3600,
		WarmupDebounce: 60,
		MaxRetries:     5,
		Providers: []config.Provider{
			{
				Name:     "warm",
				Priority: 1,
				Enabled:  BoolPtr(true),
				BaseURL:  "http://127.0.0.1:1",
				Models:   []config.Model{{Name: "m1"}},
			},
		},
	})

	originalProxy := ProxyFunc
	started := make(chan struct{})
	var once sync.Once
	ProxyFunc = func(context.Context, Request) (*Response, int, error) {
		once.Do(func() { close(started) })
		return &Response{
			Choices: []Choice{{Message: Message{Role: "assistant", Content: "ok"}}},
		}, 200, nil
	}
	t.Cleanup(func() {
		ProxyFunc = originalProxy
		ResetTestState()
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	wm := NewWarmupManager()
	go func() {
		wm.Start(ctx)
		close(done)
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("warmup did not issue the initial request")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("warmup Start did not return after context cancel")
	}
}
