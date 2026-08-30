package kclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/ccontavalli/enkit/lib/retry"
)

// RetryPolicy reports whether an HTTP transport result should be attempted
// again. A policy may inspect the request, response, and transport error.
type RetryPolicy func(*http.Request, *http.Response, error) bool

// RetryWait waits between synchronous attempts. Implementations should return
// promptly when ctx is canceled.
type RetryWait func(context.Context, time.Duration) error

// DefaultRetryPolicy retries transport failures and conventional transient HTTP
// statuses. Context cancellation and deadline errors are never retried.
func DefaultRetryPolicy(req *http.Request, response *http.Response, err error) bool {
	if req.Context().Err() != nil {
		return false
	}
	switch req.Method {
	case http.MethodGet,
		http.MethodHead,
		http.MethodOptions,
		http.MethodPut,
		http.MethodDelete,
		http.MethodTrace:
	default:
		if req.Header.Get("Idempotency-Key") == "" {
			return false
		}
	}
	if err != nil {
		return true
	}
	if response == nil {
		return false
	}
	switch response.StatusCode {
	case http.StatusRequestTimeout,
		http.StatusTooEarly,
		http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// RetryTransport synchronously retries replayable requests through Transport.
// Requests with bodies are retried only when Request.GetBody can recreate the
// body. The final HTTP response is returned normally after attempts are
// exhausted so callers retain ordinary net/http status handling.
type RetryTransport struct {
	Transport http.RoundTripper
	Policy    RetryPolicy
	Options   retry.Modifiers
	Wait      RetryWait
}

func (t *RetryTransport) transport() http.RoundTripper {
	if t.Transport == nil {
		return http.DefaultTransport
	}
	return t.Transport
}

func closeRetryResponse(response *http.Response) {
	if response == nil || response.Body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4<<10))
	_ = response.Body.Close()
}

func retryRequest(req *http.Request, attempt int) (*http.Request, error) {
	if attempt == 0 {
		return req, nil
	}
	next := req.Clone(req.Context())
	if req.Body == nil || req.Body == http.NoBody {
		return next, nil
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, err
	}
	next.Body = body
	return next, nil
}

func requestReplayable(req *http.Request) bool {
	return req.Body == nil || req.Body == http.NoBody || req.GetBody != nil
}

type retryResponseError struct {
	status string
}

func (e *retryResponseError) Error() string {
	return "retryable HTTP response: " + e.status
}

func waitForRetry(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// RoundTrip implements http.RoundTripper.
func (t *RetryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.transport()
	policy := t.Policy
	if policy == nil {
		policy = DefaultRetryPolicy
	}
	mods := append(retry.Modifiers(nil), t.Options...)
	var waitErr error
	if t.Wait != nil {
		mods = append(mods, retry.WithSleep(func(delay time.Duration) {
			waitErr = t.Wait(req.Context(), delay)
		}))
	}
	retrier := retry.New(mods...)
	if retrier.AtMost == 1 || !requestReplayable(req) {
		return base.RoundTrip(req)
	}

	var response *http.Response
	var transportErr error
	runErr := retrier.RunAttempt(func(attempt int) error {
		if waitErr != nil {
			return retry.Fatal(waitErr)
		}
		if err := req.Context().Err(); err != nil {
			return retry.Fatal(err)
		}
		if attempt > 0 {
			closeRetryResponse(response)
			response = nil
		}
		attemptRequest, err := retryRequest(req, attempt)
		if err != nil {
			return retry.Fatal(err)
		}
		response, transportErr = base.RoundTrip(attemptRequest)
		if !policy(attemptRequest, response, transportErr) {
			if transportErr != nil {
				return retry.Fatal(transportErr)
			}
			return nil
		}
		if transportErr != nil {
			if retrier.AtMost > 0 && attempt+1 >= retrier.AtMost {
				return retry.Fatal(transportErr)
			}
			return transportErr
		}
		status := "missing response"
		if response != nil {
			status = response.Status
		}
		retryErr := &retryResponseError{status: status}
		if retrier.AtMost > 0 && attempt+1 >= retrier.AtMost {
			return retry.Fatal(retryErr)
		}
		return retryErr
	})
	if runErr == nil {
		return response, nil
	}
	var responseErr *retryResponseError
	if response != nil && transportErr == nil && errors.As(runErr, &responseErr) {
		return response, nil
	}
	closeRetryResponse(response)
	if transportErr != nil {
		return nil, runErr
	}
	return nil, fmt.Errorf("HTTP retry failed: %w", runErr)
}

// WithRetryPolicy wraps the client's current transport in a synchronous retry
// transport. A nil policy uses DefaultRetryPolicy.
func WithRetryPolicy(policy RetryPolicy, mods ...retry.Modifier) Modifier {
	return func(client *http.Client) error {
		transport := client.Transport
		if transport == nil {
			transport = http.DefaultTransport
		}
		client.Transport = &RetryTransport{
			Transport: transport,
			Policy:    policy,
			Options:   append(retry.Modifiers(nil), mods...),
			Wait:      waitForRetry,
		}
		return nil
	}
}

// WithRetryOptions enables synchronous retries with DefaultRetryPolicy.
func WithRetryOptions(mods ...retry.Modifier) Modifier {
	return WithRetryPolicy(nil, mods...)
}
