package recognize

import (
	"context"
	"errors"
	"net/http"
	"time"

	"ledger-snap/internal/openrouter"
)

const (
	retryBaseDelay = 500 * time.Millisecond
	retryMaxDelay  = 5 * time.Second
)

func (r *Recognizer) extractWithFallback(
	ctx context.Context,
	stage, name string,
	schema map[string]any,
	prompt string,
	image []byte,
	trace *Trace,
	call func(openrouter.ChatRequest) error,
) error {
	primary := r.Config.Extraction.Primary()
	trace.ExtractionModel = primary.Model
	req := extractionRequest(primary, name, schema, prompt, image)
	err := r.retry(ctx, stage, primary.Model, func() error { return call(req) })
	if err == nil {
		return nil
	}
	fb := r.Config.Extraction.Fallback
	if !fb.Enabled || fb.Model == "" || !shouldFallback(ctx, err) {
		return err
	}
	if r.Log != nil {
		r.Log.Warn("主模型提取失败，切换到备用模型",
			"stage", stage,
			"from", primary.Model,
			"to", fb.Model,
			"err", err,
		)
	}
	trace.ExtractionModel = fb.Model
	fbReq := extractionRequest(fb.Spec(), name, schema, prompt, image)
	return r.retry(ctx, stage+"_fallback", fb.Model, func() error { return call(fbReq) })
}

func (r *Recognizer) retry(ctx context.Context, stage, model string, fn func() error) error {
	attempts := 1 + max(0, r.Config.Recognize.Retries)
	var err error
	for attempt := 1; attempt <= attempts; attempt++ {
		err = fn()
		if err == nil {
			return nil
		}
		if attempt == attempts || !shouldRetry(ctx, err) {
			return err
		}
		delay := retryDelay(attempt, err)
		if r.Log != nil {
			r.Log.Warn("模型调用失败，准备重试",
				"stage", stage,
				"model", model,
				"attempt", attempt,
				"max_attempts", attempts,
				"wait", delay.String(),
				"err", err,
			)
		}
		if waitErr := r.wait(ctx, delay); waitErr != nil {
			return waitErr
		}
	}
	return err
}

func (r *Recognizer) wait(ctx context.Context, d time.Duration) error {
	if r.sleep != nil {
		return r.sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func shouldRetry(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	var retryable interface{ Retryable() bool }
	if errors.As(err, &retryable) {
		return retryable.Retryable()
	}
	return true
}

func shouldFallback(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	var httpErr *openrouter.HTTPError
	if errors.As(err, &httpErr) && (httpErr.StatusCode == http.StatusUnauthorized || httpErr.StatusCode == http.StatusPaymentRequired) {
		return false
	}
	return true
}

func retryDelay(attempt int, err error) time.Duration {
	delay := retryBaseDelay
	for range attempt - 1 {
		delay = min(delay*2, retryMaxDelay)
	}
	var delayed interface{ RetryDelay() time.Duration }
	if errors.As(err, &delayed) {
		if d := delayed.RetryDelay(); d > delay {
			delay = min(d, retryMaxDelay)
		}
	}
	return delay
}
