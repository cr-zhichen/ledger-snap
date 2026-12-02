package recognize

import (
	"context"
	"errors"
	"math"
	"net/http"
	"slices"
	"testing"
	"time"

	"ledger-snap/internal/config"
	"ledger-snap/internal/openrouter"
)

func TestExtractionRetriesUntilSuccessAndAccumulatesCost(t *testing.T) {
	cfg := configForTest()
	cfg.Recognize.Retries = 2
	var waits []time.Duration
	calls := 0
	r := &Recognizer{
		Config: cfg,
		sleep: func(_ context.Context, d time.Duration) error {
			waits = append(waits, d)
			return nil
		},
		Router: chatFunc(func(_ context.Context, _ openrouter.ChatRequest, out any) (*openrouter.ChatResponse, error) {
			calls++
			switch calls {
			case 1:
				return nil, &openrouter.HTTPError{Provider: "OpenRouter", StatusCode: http.StatusBadGateway, Body: "bad gateway"}
			case 2:
				resp := &openrouter.ChatResponse{}
				resp.Usage.Cost = 0.001
				return resp, errors.New("模型输出不是有效 JSON")
			default:
				resp := &openrouter.ChatResponse{}
				resp.Usage.Cost = 0.002
				return resp, decodeInto(Extraction{Transactions: []Fact{}, Reason: "不是交易"}, out)
			}
		}),
	}
	ds, trace, err := r.Recognize(context.Background(), Input{Image: testImage(), UploadTime: nowForTest()})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 3 || len(ds) != 0 || trace.Extraction.Reason != "不是交易" {
		t.Fatalf("calls=%d drafts=%v trace=%+v", calls, ds, trace)
	}
	if math.Abs(trace.Cost-0.003) > 1e-9 {
		t.Fatalf("cost=%f want 0.003", trace.Cost)
	}
	if len(waits) != 2 || waits[0] != 500*time.Millisecond || waits[1] != time.Second {
		t.Fatalf("waits=%v want [500ms 1s]", waits)
	}
}

func TestExtractionStopsAtMaxAttemptsAndSkipsNonRetryable(t *testing.T) {
	t.Run("exhausted", func(t *testing.T) {
		cfg := configForTest()
		cfg.Recognize.Retries = 2
		calls := 0
		r := &Recognizer{
			Config: cfg,
			sleep:  func(context.Context, time.Duration) error { return nil },
			Router: chatFunc(func(context.Context, openrouter.ChatRequest, any) (*openrouter.ChatResponse, error) {
				calls++
				return nil, errors.New("timeout")
			}),
		}
		if _, _, err := r.Recognize(context.Background(), Input{Image: testImage(), UploadTime: nowForTest()}); err == nil {
			t.Fatal("expected error")
		}
		if calls != 3 {
			t.Fatalf("calls=%d want 3", calls)
		}
	})

	t.Run("non-retryable 401", func(t *testing.T) {
		cfg := configForTest()
		cfg.Recognize.Retries = 2
		calls := 0
		r := &Recognizer{
			Config: cfg,
			sleep: func(context.Context, time.Duration) error {
				t.Fatal("should not sleep on 401")
				return nil
			},
			Router: chatFunc(func(context.Context, openrouter.ChatRequest, any) (*openrouter.ChatResponse, error) {
				calls++
				return nil, &openrouter.HTTPError{Provider: "OpenRouter", StatusCode: http.StatusUnauthorized, Body: "invalid key"}
			}),
		}
		if _, _, err := r.Recognize(context.Background(), Input{Image: testImage(), UploadTime: nowForTest()}); err == nil {
			t.Fatal("expected error")
		}
		if calls != 1 {
			t.Fatalf("calls=%d want 1", calls)
		}
	})

	t.Run("retries disabled", func(t *testing.T) {
		cfg := configForTest()
		cfg.Recognize.Retries = 0
		calls := 0
		r := &Recognizer{
			Config: cfg,
			Router: chatFunc(func(context.Context, openrouter.ChatRequest, any) (*openrouter.ChatResponse, error) {
				calls++
				return nil, errors.New("offline")
			}),
		}
		if _, _, err := r.Recognize(context.Background(), Input{Image: testImage(), UploadTime: nowForTest()}); err == nil {
			t.Fatal("expected error")
		}
		if calls != 1 {
			t.Fatalf("calls=%d want 1", calls)
		}
	})
}

func TestDecisionRetriesRespectRetryAfterAndValidateAnswers(t *testing.T) {
	cfg := configForTest()
	cfg.Recognize.Retries = 2
	var waits []time.Duration
	calls := 0
	r := &Recognizer{
		Config: cfg,
		sleep: func(_ context.Context, d time.Duration) error {
			waits = append(waits, d)
			return nil
		},
		Decider: decisionFunc(func(context.Context, openrouter.DecisionsRequest) (*openrouter.DecisionsResponse, error) {
			calls++
			switch calls {
			case 1:
				return nil, &openrouter.HTTPError{Provider: "OpenRouter", StatusCode: http.StatusTooManyRequests, RetryAfter: 30 * time.Second}
			case 2:
				resp := &openrouter.DecisionsResponse{Answers: map[string]openrouter.Answer{"b0_category": answer("nonexistent", .9), "b0_asset": answer("acredit", .9)}}
				resp.Usage.Cost = 0.0005
				return resp, nil
			default:
				resp := &openrouter.DecisionsResponse{Answers: map[string]openrouter.Answer{"b0_category": answer("cfood", .9), "b0_asset": answer("acredit", .9)}}
				resp.Usage.Cost = 0.0005
				return resp, nil
			}
		}),
	}
	d := &Draft{Status: "ok", Kind: KindExpense, Money: "20.00", Merchant: "超市", Payment: "花呗"}
	trace := &Trace{}
	if err := r.Match(context.Background(), []*Draft{d}, Input{Catalog: catalogForTest}, trace); err != nil {
		t.Fatal(err)
	}
	if calls != 3 || d.CategoryID != "food" || d.AssetID != "credit" {
		t.Fatalf("calls=%d draft=%+v", calls, d)
	}
	if math.Abs(trace.Cost-0.001) > 1e-9 {
		t.Fatalf("cost=%f want 0.001", trace.Cost)
	}
	if len(waits) != 2 || waits[0] != retryMaxDelay || waits[1] != time.Second {
		t.Fatalf("waits=%v want [%v 1s]", waits, retryMaxDelay)
	}
}

func TestCorrectionRetriesOnTransientFailure(t *testing.T) {
	cfg := configForTest()
	cfg.Recognize.Retries = 2
	calls := 0
	r := &Recognizer{
		Config: cfg,
		sleep:  func(context.Context, time.Duration) error { return nil },
		Router: chatFunc(func(_ context.Context, _ openrouter.ChatRequest, out any) (*openrouter.ChatResponse, error) {
			calls++
			if calls == 1 {
				return nil, &openrouter.HTTPError{Provider: "OpenRouter", StatusCode: http.StatusServiceUnavailable}
			}
			return &openrouter.ChatResponse{}, decodeInto(map[string]any{"amount": "21.00"}, out)
		}),
	}
	d := &Draft{Status: "ok", Kind: KindExpense, Money: "20.00", Currency: "CNY", Time: nowForTest(), Merchant: "超市", AssetID: "credit", CategoryID: "other", Payment: "花呗"}
	next, _, err := r.Correct(context.Background(), d, catalogForTest, "金额改成21", nowForTest())
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || next.Money != "21.00" {
		t.Fatalf("calls=%d next=%+v", calls, next)
	}
}

func TestRetryStopsWhenContextCanceled(t *testing.T) {
	cfg := configForTest()
	cfg.Recognize.Retries = 2
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	r := &Recognizer{
		Config: cfg,
		Router: chatFunc(func(context.Context, openrouter.ChatRequest, any) (*openrouter.ChatResponse, error) {
			calls++
			cancel()
			return nil, errors.New("offline")
		}),
	}
	_, _, err := r.Recognize(ctx, Input{Image: testImage(), UploadTime: nowForTest()})
	if err == nil || calls != 1 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestExtractionFallsBackAndRetriesFallback(t *testing.T) {
	cfg := configForTest()
	cfg.Recognize.Retries = 2
	cfg.Extraction = config.Extraction{
		Model:           "qwen/qwen3.8-27b",
		Route:           "cerebras",
		SchemaInPrompt:  true,
		ReasoningEffort: "none",
		Fallback: config.ExtractionFallback{
			Enabled:        true,
			Model:          "anthropic/claude-haiku-5.5",
			SchemaInPrompt: false,
		},
	}
	var models []string
	var fallbackReq openrouter.ChatRequest
	r := &Recognizer{
		Config: cfg,
		sleep:  func(context.Context, time.Duration) error { return nil },
		Router: chatFunc(func(_ context.Context, req openrouter.ChatRequest, out any) (*openrouter.ChatResponse, error) {
			models = append(models, req.Model)
			if req.Model == "qwen/qwen3.8-27b" {
				return nil, &openrouter.HTTPError{Provider: "OpenRouter", StatusCode: http.StatusServiceUnavailable}
			}
			fallbackReq = req
			if len(models) == 4 {
				resp := &openrouter.ChatResponse{}
				resp.Usage.Cost = 0.001
				return resp, errors.New("temporary fallback glitch")
			}
			resp := &openrouter.ChatResponse{}
			resp.Usage.Cost = 0.002
			return resp, decodeInto(Extraction{Transactions: []Fact{}, Reason: "不是交易"}, out)
		}),
	}
	ds, trace, err := r.Recognize(context.Background(), Input{Image: testImage(), UploadTime: nowForTest()})
	if err != nil {
		t.Fatal(err)
	}
	wantModels := []string{
		"qwen/qwen3.8-27b", "qwen/qwen3.8-27b", "qwen/qwen3.8-27b",
		"anthropic/claude-haiku-5.5", "anthropic/claude-haiku-5.5",
	}
	if !slices.Equal(models, wantModels) {
		t.Fatalf("models=%v want %v", models, wantModels)
	}
	if len(ds) != 0 || trace.ExtractionModel != "anthropic/claude-haiku-5.5" || math.Abs(trace.Cost-0.003) > 1e-9 {
		t.Fatalf("drafts=%v trace=%+v", ds, trace)
	}
	if fallbackReq.ResponseFormat == nil || fallbackReq.Reasoning != nil {
		t.Fatalf("fallback request did not use its own settings: %+v", fallbackReq)
	}
	if _, hasOrder := fallbackReq.Provider["order"]; hasOrder {
		t.Fatalf("fallback inherited primary route: %+v", fallbackReq.Provider)
	}
}

func TestExtractionFallbackRules(t *testing.T) {
	t.Run("disabled fallback is not used", func(t *testing.T) {
		cfg := configForTest()
		cfg.Recognize.Retries = 1
		cfg.Extraction.Fallback = config.ExtractionFallback{Enabled: false, Model: "anthropic/claude-haiku-5.5"}
		var models []string
		r := &Recognizer{
			Config: cfg,
			sleep:  func(context.Context, time.Duration) error { return nil },
			Router: chatFunc(func(_ context.Context, req openrouter.ChatRequest, _ any) (*openrouter.ChatResponse, error) {
				models = append(models, req.Model)
				return nil, &openrouter.HTTPError{Provider: "OpenRouter", StatusCode: http.StatusServiceUnavailable}
			}),
		}
		if _, _, err := r.Recognize(context.Background(), Input{Image: testImage(), UploadTime: nowForTest()}); err == nil {
			t.Fatal("expected error")
		}
		if !slices.Equal(models, []string{"vision", "vision"}) {
			t.Fatalf("models=%v want [vision vision]", models)
		}
	})

	t.Run("skips fallback on 401 and 402", func(t *testing.T) {
		for _, status := range []int{http.StatusUnauthorized, http.StatusPaymentRequired} {
			cfg := configForTest()
			cfg.Recognize.Retries = 2
			cfg.Extraction.Fallback = config.ExtractionFallback{Enabled: true, Model: "anthropic/claude-haiku-5.5"}
			var models []string
			r := &Recognizer{
				Config: cfg,
				sleep:  func(context.Context, time.Duration) error { return nil },
				Router: chatFunc(func(_ context.Context, req openrouter.ChatRequest, _ any) (*openrouter.ChatResponse, error) {
					models = append(models, req.Model)
					return nil, &openrouter.HTTPError{Provider: "OpenRouter", StatusCode: status}
				}),
			}
			if _, _, err := r.Recognize(context.Background(), Input{Image: testImage(), UploadTime: nowForTest()}); err == nil {
				t.Fatalf("status %d: expected error", status)
			}
			if !slices.Equal(models, []string{"vision"}) {
				t.Fatalf("status %d: models=%v want [vision]", status, models)
			}
		}
	})

	t.Run("switches immediately on primary 404 without retrying primary", func(t *testing.T) {
		cfg := configForTest()
		cfg.Recognize.Retries = 2
		cfg.Extraction.Fallback = config.ExtractionFallback{Enabled: true, Model: "anthropic/claude-haiku-5.5"}
		var models []string
		r := &Recognizer{
			Config: cfg,
			sleep:  func(context.Context, time.Duration) error { return nil },
			Router: chatFunc(func(_ context.Context, req openrouter.ChatRequest, out any) (*openrouter.ChatResponse, error) {
				models = append(models, req.Model)
				if req.Model == "vision" {
					return nil, &openrouter.HTTPError{Provider: "OpenRouter", StatusCode: http.StatusNotFound}
				}
				return &openrouter.ChatResponse{}, decodeInto(Extraction{Transactions: []Fact{}, Reason: "不是交易"}, out)
			}),
		}
		if _, trace, err := r.Recognize(context.Background(), Input{Image: testImage(), UploadTime: nowForTest()}); err != nil || trace.ExtractionModel != "anthropic/claude-haiku-5.5" {
			t.Fatalf("trace=%+v err=%v", trace, err)
		}
		if !slices.Equal(models, []string{"vision", "anthropic/claude-haiku-5.5"}) {
			t.Fatalf("models=%v want [vision anthropic/claude-haiku-5.5]", models)
		}
	})

	t.Run("correction falls back", func(t *testing.T) {
		cfg := configForTest()
		cfg.Recognize.Retries = 1
		cfg.Extraction.Fallback = config.ExtractionFallback{Enabled: true, Model: "anthropic/claude-haiku-5.5"}
		var models []string
		r := &Recognizer{
			Config: cfg,
			sleep:  func(context.Context, time.Duration) error { return nil },
			Router: chatFunc(func(_ context.Context, req openrouter.ChatRequest, out any) (*openrouter.ChatResponse, error) {
				models = append(models, req.Model)
				if req.Model == "vision" {
					return nil, &openrouter.HTTPError{Provider: "OpenRouter", StatusCode: http.StatusBadGateway}
				}
				return &openrouter.ChatResponse{}, decodeInto(map[string]any{"amount": "21.00"}, out)
			}),
		}
		d := &Draft{Status: "ok", Kind: KindExpense, Money: "20.00", Currency: "CNY", Time: nowForTest(), Merchant: "超市", AssetID: "credit", CategoryID: "other", Payment: "花呗"}
		next, trace, err := r.Correct(context.Background(), d, catalogForTest, "金额改成21", nowForTest())
		if err != nil {
			t.Fatal(err)
		}
		if next.Money != "21.00" || trace.ExtractionModel != "anthropic/claude-haiku-5.5" {
			t.Fatalf("next=%+v trace=%+v", next, trace)
		}
		if !slices.Equal(models, []string{"vision", "vision", "anthropic/claude-haiku-5.5"}) {
			t.Fatalf("models=%v", models)
		}
	})
}
