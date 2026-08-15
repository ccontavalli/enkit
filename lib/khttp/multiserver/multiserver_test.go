package multiserver

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/ccontavalli/enkit/lib/khttp"
	"github.com/ccontavalli/enkit/lib/khttp/ktls"
	"github.com/ccontavalli/enkit/lib/multierror"
	"github.com/ccontavalli/enkit/lib/srand"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunBuilderAndUpdate(t *testing.T) {
	ms := New()
	done := runMultiServer(t, ms,
		WithBuilder("plain", "plain", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("one"))
			})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)

	addr, ok := waitAddr(t, ms, "plain")
	require.True(t, ok, "plain listener not found")
	assert.Equal(t, "one", getBody(t, "http://"+addr))

	update, err := ms.Plan(
		WithBuilder("plain", "plain", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("two"))
			})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	require.NoError(t, err)
	require.NoError(t, update.Apply())

	addr2, ok := waitAddr(t, ms, "plain")
	require.True(t, ok, "plain listener missing after update")
	assert.Equal(t, addr, addr2, "same listener key should preserve address")
	waitBody(t, "http://"+addr2, "two")

	closeMultiServer(t, ms, done)
}

func TestWithBuilderPlansPlainHTTPOnly(t *testing.T) {
	ms := New()
	update, err := ms.Plan(
		WithBuilder("plain", "plain", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	require.NoError(t, err)
	require.Len(t, update.steps, 1)
	assert.Equal(t, ChangeOperationOpen, update.steps[0].change.Operation)
	assert.Equal(t, "plain", update.steps[0].next.name)
	assert.Nil(t, update.steps[0].next.server.TLSConfig)
}

func TestWithBuilderPlansDualHTTPAndHTTPS(t *testing.T) {
	certPEM, keyPEM := selfSignedCert(t)

	ms := New()
	update, err := ms.Plan(
		WithBuilder("dual", "dual", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
			khttp.WithHTTPSAddr("127.0.0.1:0"),
			khttp.WithTLSOptions(ktls.WithCert(certPEM, keyPEM)),
		)),
	)
	require.NoError(t, err)
	require.Len(t, update.steps, 2)
	assert.Equal(t, ChangeOperationOpen, update.steps[0].change.Operation)
	assert.Equal(t, "dual:http", update.steps[0].next.name)
	assert.Nil(t, update.steps[0].next.server.TLSConfig)
	assert.Equal(t, ChangeOperationOpen, update.steps[1].change.Operation)
	assert.Equal(t, "dual:https", update.steps[1].next.name)
	assert.NotNil(t, update.steps[1].next.server.TLSConfig)
}

func TestWithConfigRejectsTLSOnHTTP(t *testing.T) {
	ms := New()
	_, err := ms.Plan(WithConfig("plain", "plain", &khttp.Config{
		HTTP: &http.Server{
			Addr:      "127.0.0.1:0",
			TLSConfig: &tls.Config{},
		},
	}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exposes http with TLSConfig")
}

func TestWithBuilderStartsPlainHTTPOnly(t *testing.T) {
	ms := New()
	done := runMultiServer(t, ms,
		WithBuilder("plain", "plain", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	defer closeMultiServer(t, ms, done)

	httpAddr, ok := waitAddr(t, ms, "plain")
	require.True(t, ok, "plain listener not found")
	assert.NotEmpty(t, httpAddr)
}

func TestPlanAddAndRemoveServer(t *testing.T) {
	ms := New()
	done := runMultiServer(t, ms,
		WithBuilder("one", "one", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("one"))
			})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)

	oneHTTP, ok := waitAddr(t, ms, "one")
	require.True(t, ok, "missing first server")

	update, err := ms.Plan(
		WithBuilder("one", "one", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("one"))
			})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
		WithBuilder("two", "two", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("two"))
			})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	require.NoError(t, err)
	require.NoError(t, update.Apply())

	oneHTTP, ok = waitAddr(t, ms, "one")
	require.True(t, ok, "missing first server after update")
	twoHTTP, ok := waitAddr(t, ms, "two")
	require.True(t, ok, "missing second server")
	assert.Equal(t, "one", getBody(t, "http://"+oneHTTP))
	assert.Equal(t, "two", getBody(t, "http://"+twoHTTP))

	remove, err := ms.Plan(
		WithBuilder("two", "two", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("two"))
			})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	require.NoError(t, err)
	require.NoError(t, remove.Apply())

	assert.Empty(t, ms.Addr("one"), "expected first server to be removed")
	twoHTTP, ok = waitAddr(t, ms, "two")
	require.True(t, ok, "missing second server after removal")
	assert.Equal(t, "two", getBody(t, "http://"+twoHTTP))

	closeMultiServer(t, ms, done)
}

func TestRunWaitsForShutdown(t *testing.T) {
	handlerStarted := make(chan struct{})
	handlerRelease := make(chan struct{})
	var handlerStartedOnce sync.Once

	ms := New()
	done := runMultiServer(t, ms,
		WithBuilder("plain", "plain", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				handlerStartedOnce.Do(func() { close(handlerStarted) })
				<-handlerRelease
				_, _ = w.Write([]byte("done"))
			})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)

	addr, ok := waitAddr(t, ms, "plain")
	require.True(t, ok, "plain listener not found")

	clientDone := make(chan error, 1)
	go func() {
		resp, err := http.Get("http://" + addr)
		if err != nil {
			clientDone <- err
			return
		}
		_, err = io.ReadAll(resp.Body)
		if closeErr := resp.Body.Close(); err == nil {
			err = closeErr
		}
		clientDone <- err
	}()

	select {
	case <-handlerStarted:
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for handler to start")
	}

	require.NoError(t, ms.Close())
	select {
	case err := <-done:
		require.Failf(t, "Run() returned before shutdown completed", "%v", err)
	case <-time.After(100 * time.Millisecond):
	}

	close(handlerRelease)
	select {
	case err := <-clientDone:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for client request")
	}
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for Run() to exit")
	}
}

func TestWithServerSupportsHTTPS(t *testing.T) {
	certPEM, keyPEM := selfSignedCert(t)
	srv, err := khttp.New(
		khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("secure"))
			})),
			khttp.WithHTTPAddr(""),
			khttp.WithHTTPSAddr("127.0.0.1:0"),
			khttp.WithTLSOptions(ktls.WithCert(certPEM, keyPEM)),
		),
	)
	require.NoError(t, err)

	ms := New()

	done := runMultiServer(t, ms, WithServer("secure", "secure", srv))
	httpsAddr, ok := waitAddr(t, ms, "secure")
	require.True(t, ok && httpsAddr != "", "secure https listener not found")

	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	resp, err := client.Get("https://" + httpsAddr)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	assert.NoError(t, resp.Body.Close())
	require.NoError(t, err)
	assert.Equal(t, "secure", string(body))

	closeMultiServer(t, ms, done)
}

func TestWithServerRejectsCustomRunner(t *testing.T) {
	var wg sync.WaitGroup
	wg.Add(1)
	srv, err := khttp.New(
		khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("one"))
			})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		),
		khttp.WithWaiter(&wg, nil, nil),
	)
	require.NoError(t, err)

	ms := New()
	require.Error(t, ms.Run(WithServer("plain", "plain", srv)))
}

func TestApplyReplacesSameListenerKey(t *testing.T) {
	ms := New()
	done := runMultiServer(t, ms,
		WithBuilder("plain", "plain", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("one"))
			})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	defer closeMultiServer(t, ms, done)
	_, ok := waitAddr(t, ms, "plain")
	require.True(t, ok, "plain listener not found")
	addr := ms.Addr("plain")

	update, err := ms.Plan(
		WithBuilder("plain", "plain", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("two"))
			})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
			khttp.WithH2C(),
		)),
	)
	require.NoError(t, err)
	require.NoError(t, update.Apply())
	addr2, ok := waitAddr(t, ms, "plain")
	require.True(t, ok, "plain listener missing after update")
	assert.Equal(t, addr, addr2, "same listener key should preserve address")
	waitBody(t, "http://"+addr, "two")
}

func TestPlanChangesArePrecomputedAndStable(t *testing.T) {
	ms := New()
	done := runMultiServer(t, ms,
		WithBuilder("one", "one", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	defer closeMultiServer(t, ms, done)
	_, ok := waitAddr(t, ms, "one")
	require.True(t, ok, "one listener not found")

	plan, err := ms.Plan(
		WithBuilder("two", "two", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	require.NoError(t, err)
	first := plan.Changes()

	other, err := ms.Plan(
		WithBuilder("three", "three", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	require.NoError(t, err)
	require.NoError(t, other.Apply())

	assert.Equal(t, first, plan.Changes())
}

func TestPlanApplyRejectsStaleGeneration(t *testing.T) {
	ms := New()
	done := runMultiServer(t, ms,
		WithBuilder("one", "one", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	defer closeMultiServer(t, ms, done)
	_, ok := waitAddr(t, ms, "one")
	require.True(t, ok, "one listener not found")

	stale, err := ms.Plan(
		WithBuilder("two", "two", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	require.NoError(t, err)
	replacement, err := ms.Plan(
		WithBuilder("three", "three", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	require.NoError(t, err)
	require.NoError(t, replacement.Apply())

	err = stale.Apply()
	require.Error(t, err)
	var staleErr *StalePlanError
	require.True(t, errors.As(err, &staleErr), "expected StalePlanError, got %T", err)
	assert.Equal(t, uint64(1), staleErr.PlanGeneration)
	assert.Equal(t, uint64(2), staleErr.CurrentGeneration)
	assert.Empty(t, ms.Addr("two"), "stale plan should not open two")
	_, ok = waitAddr(t, ms, "three")
	assert.True(t, ok, "current listener should remain live")
}

func TestGenerationChangesOnlyOnAcceptedApply(t *testing.T) {
	ms := New()
	done := runMultiServer(t, ms)
	defer closeMultiServer(t, ms, done)

	assert.Equal(t, uint64(0), ms.Generation())
	plan, err := ms.Plan(
		WithBuilder("plain", "plain", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	require.NoError(t, err)
	assert.Equal(t, uint64(0), ms.Generation(), "planning must not change generation")

	require.NoError(t, plan.Apply())
	assert.Equal(t, uint64(1), ms.Generation())
	_, ok := waitAddr(t, ms, "plain")
	require.True(t, ok, "plain listener not found")

	stale, err := ms.Plan(
		WithBuilder("stale", "stale", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	require.NoError(t, err)
	next, err := ms.Plan(
		WithBuilder("next", "next", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	require.NoError(t, err)
	require.NoError(t, next.Apply())
	assert.Equal(t, uint64(2), ms.Generation())

	require.Error(t, stale.Apply())
	assert.Equal(t, uint64(2), ms.Generation(), "stale rejection must not change generation")
}

func TestGenerationDoesNotChangeWhenFailedApplyLeavesStateUnchanged(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()

	addr := ln.Addr().String()
	ms := New()
	plan, err := ms.Plan(
		WithBuilder("blocked", "blocked", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr(addr),
		)),
	)
	require.NoError(t, err)

	err = plan.Apply()
	require.Error(t, err)
	assert.Equal(t, uint64(0), ms.Generation())
	assert.Empty(t, ms.Addr("blocked"))
}

func TestGenerationChangesWhenFailedApplyChangesState(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()

	ms := New()
	done := runMultiServer(t, ms,
		WithBuilder("plain", "plain", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	defer closeMultiServer(t, ms, done)
	_, ok := waitAddr(t, ms, "plain")
	require.True(t, ok, "plain listener not found")
	require.Equal(t, uint64(1), ms.Generation())

	plan, err := ms.Plan(
		WithBuilder("blocked", "blocked", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr(ln.Addr().String()),
		)),
	)
	require.NoError(t, err)

	err = plan.Apply()
	require.Error(t, err)
	assert.Equal(t, uint64(2), ms.Generation())
	assert.Empty(t, ms.Addr("plain"))
	assert.Empty(t, ms.Addr("blocked"))
}

func TestPlanChangesReportsReloadForSameListenerKey(t *testing.T) {
	ms := New()
	done := runMultiServer(t, ms,
		WithBuilder("plain", "plain", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	defer closeMultiServer(t, ms, done)
	_, ok := waitAddr(t, ms, "plain")
	require.True(t, ok, "plain listener not found")

	plan, err := ms.Plan(
		WithBuilder("plain", "plain", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
			khttp.WithH2C(),
		)),
	)
	require.NoError(t, err)
	changes := plan.Changes()
	require.Len(t, changes, 1)
	assert.Equal(t, ChangeOperationReload, changes[0].Operation)
	assert.Equal(t, "plain", changes[0].Name)
	assert.Equal(t, "plain", changes[0].PreviousName)
	assert.Equal(t, "plain", changes[0].ListenerKey)
	assert.Equal(t, "127.0.0.1:0", changes[0].Bind)
	assert.Contains(t, changes[0].Message, "reload")
}

func TestDrainWaitGroupReportsReload(t *testing.T) {
	events := make(chan DrainEvent, 1)
	ms := New()
	done := runMultiServer(t, ms,
		withHTTPHandler(t, "plain", "plain", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
	)
	defer closeMultiServer(t, ms, done)
	_, ok := waitAddr(t, ms, "plain")
	require.True(t, ok, "plain listener not found")

	plan, err := ms.Plan(
		WithBuilder("plain", "plain", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	require.NoError(t, err)
	drains := NewDrainWaitGroup(OnDrain(func(event DrainEvent) { events <- event }))
	require.NoError(t, plan.Apply(WithDrainWaitGroup(drains)))
	drains.Wait()

	event := waitDrainEvent(t, events)
	assert.Equal(t, ChangeOperationReload, event.Operation)
	assert.Equal(t, "plain", event.Name)
	assert.Equal(t, "plain", event.ListenerKey)
	assert.NoError(t, event.Err)
}

func TestDrainWaitGroupReportsClose(t *testing.T) {
	events := make(chan DrainEvent, 1)
	ms := New()
	done := runMultiServer(t, ms,
		withHTTPHandler(t, "plain", "plain", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
	)
	defer closeMultiServer(t, ms, done)
	_, ok := waitAddr(t, ms, "plain")
	require.True(t, ok, "plain listener not found")

	plan, err := ms.Plan()
	require.NoError(t, err)
	drains := NewDrainWaitGroup(OnDrain(func(event DrainEvent) { events <- event }))
	require.NoError(t, plan.Apply(WithDrainWaitGroup(drains)))
	drains.Wait()

	event := waitDrainEvent(t, events)
	assert.Equal(t, ChangeOperationClose, event.Operation)
	assert.Equal(t, "plain", event.Name)
	assert.NoError(t, event.Err)
}

func TestDrainWaitGroupWaitsForAllRetiredListeners(t *testing.T) {
	requestStarted := make(chan struct{})
	releaseRequest := make(chan struct{})
	clientDone := make(chan error, 1)
	var startedOnce sync.Once
	events := make(chan DrainEvent, 2)
	allDrained := make(chan []DrainEvent, 1)

	ms := New()
	done := runMultiServer(t, ms,
		withHTTPHandler(t, "slow", "slow", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			startedOnce.Do(func() { close(requestStarted) })
			<-releaseRequest
			_, _ = w.Write([]byte("slow"))
		})),
		withHTTPHandler(t, "fast", "fast", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
	)
	defer closeMultiServer(t, ms, done)
	slowAddr, ok := waitAddr(t, ms, "slow")
	require.True(t, ok, "slow listener not found")
	_, ok = waitAddr(t, ms, "fast")
	require.True(t, ok, "fast listener not found")

	go func() {
		resp, err := http.Get("http://" + slowAddr)
		if resp != nil {
			_, copyErr := io.Copy(io.Discard, resp.Body)
			closeErr := resp.Body.Close()
			err = errors.Join(err, copyErr, closeErr)
		}
		clientDone <- err
	}()
	select {
	case <-requestStarted:
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for blocked request")
	}

	drains := NewDrainWaitGroup(
		OnDrain(func(event DrainEvent) { events <- event }),
		OnDrained(func(events []DrainEvent) { allDrained <- events }),
	)
	plan, err := ms.Plan()
	require.NoError(t, err)
	require.NoError(t, plan.Apply(WithDrainWaitGroup(drains)))

	select {
	case <-drains.Done():
		require.Fail(t, "drain wait group completed before slow listener drained")
	case <-time.After(100 * time.Millisecond):
	}

	close(releaseRequest)
	select {
	case err := <-clientDone:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for old response")
	}
	drains.Wait()

	drainEvents := drains.Events()
	require.Len(t, drainEvents, 2)
	assert.ElementsMatch(t, []string{"slow", "fast"}, []string{drainEvents[0].Name, drainEvents[1].Name})
	assert.Equal(t, ChangeOperationClose, drainEvents[0].Operation)
	assert.Equal(t, ChangeOperationClose, drainEvents[1].Operation)
	assert.NoError(t, drainEvents[0].Err)
	assert.NoError(t, drainEvents[1].Err)

	select {
	case drainedEvents := <-allDrained:
		require.Len(t, drainedEvents, 2)
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for all-drained callback")
	}
}

func TestDrainWaitGroupCompletesWhenApplyRetiresNoListeners(t *testing.T) {
	allDrained := make(chan []DrainEvent, 1)
	ms := New()
	done := runMultiServer(t, ms)
	defer closeMultiServer(t, ms, done)

	drains := NewDrainWaitGroup(OnDrained(func(events []DrainEvent) { allDrained <- events }))
	plan, err := ms.Plan(
		withHTTPHandler(t, "plain", "plain", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
	)
	require.NoError(t, err)
	require.NoError(t, plan.Apply(WithDrainWaitGroup(drains)))

	select {
	case events := <-allDrained:
		assert.Empty(t, events)
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for all-drained callback")
	}
	drains.Wait()
	assert.Empty(t, drains.Events())
}

func TestDrainClosesIdleKeepAliveConnection(t *testing.T) {
	events := make(chan DrainEvent, 1)
	ms := New()
	done := runMultiServer(t, ms,
		withHTTPHandler(t, "plain", "plain", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("ok"))
		})),
	)
	defer closeMultiServer(t, ms, done)
	addr, ok := waitAddr(t, ms, "plain")
	require.True(t, ok, "plain listener not found")

	conn, err := net.Dial("tcp", addr)
	require.NoError(t, err)
	defer conn.Close()
	reader := bufio.NewReader(conn)

	_, err = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: example.test\r\nConnection: keep-alive\r\n\r\n")
	require.NoError(t, err)
	resp, err := http.ReadResponse(reader, nil)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, "ok", string(body))

	plan, err := ms.Plan()
	require.NoError(t, err)
	drains := NewDrainWaitGroup(OnDrain(func(event DrainEvent) { events <- event }))
	require.NoError(t, plan.Apply(WithDrainWaitGroup(drains)))
	drains.Wait()

	event := waitDrainEvent(t, events)
	assert.Equal(t, ChangeOperationClose, event.Operation)
	assert.NoError(t, event.Err)

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Second)))
	_, err = reader.Peek(1)
	require.ErrorIs(t, err, io.EOF)
}

func TestDrainWaitGroupDoesNotReportReloadFailureBeforeRetiringCurrent(t *testing.T) {
	events := make(chan DrainEvent, 1)
	ms := New()
	done := runMultiServer(t, ms,
		withHTTPHandler(t, "plain", "plain", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
	)
	defer closeMultiServer(t, ms, done)
	_, ok := waitAddr(t, ms, "plain")
	require.True(t, ok, "plain listener not found")

	ms.mu.Lock()
	require.NoError(t, ms.servers["plain"].rawListener.Close())
	ms.mu.Unlock()

	plan, err := ms.Plan(
		WithBuilder("plain", "plain", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	require.NoError(t, err)
	drains := NewDrainWaitGroup(OnDrain(func(event DrainEvent) { events <- event }))
	err = plan.Apply(WithDrainWaitGroup(drains))
	require.Error(t, err)
	drains.Wait()

	select {
	case event := <-events:
		require.Failf(t, "unexpected drain event", "%+v", event)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestDrainTimeoutForceClosesAndReportsError(t *testing.T) {
	oldTimeout := shutdownTimeout
	shutdownTimeout = 50 * time.Millisecond
	defer func() { shutdownTimeout = oldTimeout }()

	handlerStarted := make(chan struct{})
	releaseHandler := make(chan struct{})
	var startedOnce sync.Once
	events := make(chan DrainEvent, 1)

	ms := New()
	done := runMultiServer(t, ms,
		withHTTPHandler(t, "plain", "plain", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			startedOnce.Do(func() { close(handlerStarted) })
			<-releaseHandler
		})),
	)
	defer closeMultiServer(t, ms, done)
	addr, ok := waitAddr(t, ms, "plain")
	require.True(t, ok, "plain listener not found")

	clientDone := make(chan error, 1)
	go func() {
		resp, err := http.Get("http://" + addr)
		if resp != nil {
			_, copyErr := io.Copy(io.Discard, resp.Body)
			closeErr := resp.Body.Close()
			err = errors.Join(err, copyErr, closeErr)
		}
		clientDone <- err
	}()

	select {
	case <-handlerStarted:
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for handler")
	}

	plan, err := ms.Plan()
	require.NoError(t, err)
	drains := NewDrainWaitGroup(OnDrain(func(event DrainEvent) { events <- event }))
	require.NoError(t, plan.Apply(WithDrainWaitGroup(drains)))
	drains.Wait()

	event := waitDrainEvent(t, events)
	assert.Equal(t, ChangeOperationClose, event.Operation)
	assert.ErrorIs(t, event.Err, context.DeadlineExceeded)

	select {
	case err := <-clientDone:
		require.Error(t, err, "client connection should be force-closed before handler releases")
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for client connection to close")
	}
	close(releaseHandler)
}

func TestPlanChangesReportsOpenAndCloseForKeyChanges(t *testing.T) {
	ms := New()
	done := runMultiServer(t, ms,
		WithBuilder("one", "one", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	defer closeMultiServer(t, ms, done)
	_, ok := waitAddr(t, ms, "one")
	require.True(t, ok, "one listener not found")

	plan, err := ms.Plan(
		WithBuilder("two", "two", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	require.NoError(t, err)
	changes := plan.Changes()
	require.Len(t, changes, 2)
	assert.Equal(t, ChangeOperationClose, changes[0].Operation)
	assert.Equal(t, "one", changes[0].Name)
	assert.Equal(t, "one", changes[0].ListenerKey)
	assert.Equal(t, ChangeOperationOpen, changes[1].Operation)
	assert.Equal(t, "two", changes[1].Name)
	assert.Equal(t, "two", changes[1].ListenerKey)
}

func TestPlanChangesReportsRenameWithSameFixedBindAsReload(t *testing.T) {
	addr := freeAddr(t)
	key := "bind:" + addr
	ms := New()
	done := runMultiServer(t, ms,
		WithBuilder("before", key, khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr(addr),
		)),
	)
	defer closeMultiServer(t, ms, done)
	_, ok := waitAddr(t, ms, "before")
	require.True(t, ok, "before listener not found")

	plan, err := ms.Plan(
		WithBuilder("after", key, khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr(addr),
		)),
	)
	require.NoError(t, err)
	changes := plan.Changes()
	require.Len(t, changes, 1)
	assert.Equal(t, ChangeOperationReload, changes[0].Operation)
	assert.Equal(t, "after", changes[0].Name)
	assert.Equal(t, "before", changes[0].PreviousName)
	assert.Equal(t, addr, changes[0].Bind)
	assert.Equal(t, addr, changes[0].PreviousBind)
}

func TestApplyRenamesSameListenerKey(t *testing.T) {
	ms := New()
	done := runMultiServer(t, ms,
		WithBuilder("before", "shared", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("before"))
			})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	defer closeMultiServer(t, ms, done)

	addr, ok := waitAddr(t, ms, "before")
	require.True(t, ok, "before listener not found")
	assert.Equal(t, "before", getBody(t, "http://"+addr))

	update, err := ms.Plan(
		WithBuilder("after", "shared", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("after"))
			})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	require.NoError(t, err)
	require.NoError(t, update.Apply())

	assert.Empty(t, ms.Addr("before"), "old server name should no longer be live")
	addr2, ok := waitAddr(t, ms, "after")
	require.True(t, ok, "after listener missing after update")
	assert.Equal(t, addr, addr2, "same listener key should preserve address")
	waitBody(t, "http://"+addr2, "after")
}

func TestApplyReplacesHTTPWithHTTPSSameListenerKey(t *testing.T) {
	certPEM, keyPEM := selfSignedCert(t)

	ms := New()
	done := runMultiServer(t, ms,
		WithBuilder("proxy", "proxy", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("plain"))
			})),
			khttp.WithHTTPAddr("127.0.0.1:0"),
		)),
	)
	defer closeMultiServer(t, ms, done)

	addr, ok := waitAddr(t, ms, "proxy")
	require.True(t, ok, "proxy listener not found")
	assert.Equal(t, "plain", getBody(t, "http://"+addr))

	update, err := ms.Plan(
		WithBuilder("proxy", "proxy", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("secure"))
			})),
			khttp.WithHTTPAddr(""),
			khttp.WithHTTPSAddr("127.0.0.1:0"),
			khttp.WithTLSOptions(ktls.WithCert(certPEM, keyPEM)),
		)),
	)
	require.NoError(t, err)
	require.NoError(t, update.Apply())

	httpsAddr, ok := waitAddr(t, ms, "proxy")
	require.True(t, ok, "proxy listener missing after update")
	assert.Equal(t, addr, httpsAddr, "same listener key should preserve address")

	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	resp, err := client.Get("https://" + httpsAddr)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	assert.NoError(t, resp.Body.Close())
	require.NoError(t, err)
	assert.Equal(t, "secure", string(body))
}

func TestApplyReportsStructuredServerErrors(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()

	addr := ln.Addr().String()
	ms := New()
	update, err := ms.Plan(
		WithBuilder("one", "one", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr(addr),
		)),
		WithBuilder("two", "two", khttp.WithConfigModifiers(
			khttp.WithHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})),
			khttp.WithHTTPAddr(addr),
		)),
	)
	require.NoError(t, err)

	err = update.Apply()
	require.Error(t, err)
	assert.Equal(t, uint64(0), ms.Generation(), "failed apply that leaves state unchanged should not advance generation")
	errs, ok := err.(multierror.MultiError)
	require.True(t, ok, "expected multierror.MultiError, got %T", err)
	require.Len(t, errs, 2)

	want := map[string]string{
		"one": "one",
		"two": "two",
	}
	for _, err := range errs {
		serverErr, ok := err.(*ServerError)
		require.True(t, ok, "expected *ServerError, got %T", err)
		assert.Equal(t, ServerOperationStart, serverErr.Operation)
		assert.Equal(t, want[serverErr.Name], serverErr.ListenerKey)
		assert.Equal(t, addr, serverErr.Bind)
		delete(want, serverErr.Name)
	}
	assert.Empty(t, want)
}

func runMultiServer(t *testing.T, ms *MultiServer, mods ...Modifier) chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		done <- ms.Run(mods...)
	}()
	return done
}

func closeMultiServer(t *testing.T, ms *MultiServer, done chan error) {
	t.Helper()
	require.NoError(t, ms.Close())
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for Run() to exit")
	}
}

func waitAddr(t *testing.T, ms *MultiServer, name string) (string, bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		addr := ms.Addr(name)
		if addr != "" {
			return addr, true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return "", false
}

func getBody(t *testing.T, url string) string {
	t.Helper()
	resp, err := http.Get(url)
	require.NoErrorf(t, err, "GET %s failed", url)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoErrorf(t, err, "reading %s failed", url)
	return string(body)
}

func waitBody(t *testing.T, url, want string) {
	t.Helper()
	require.Eventually(t, func() bool {
		return getBody(t, url) == want
	}, 5*time.Second, 10*time.Millisecond)
}

func waitDrainEvent(t *testing.T, events <-chan DrainEvent) DrainEvent {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for drain event")
		return DrainEvent{}
	}
}

func withHTTPHandler(t *testing.T, name, listenerKey string, handler http.Handler) Modifier {
	t.Helper()
	cfg, err := khttp.NewConfig(
		khttp.WithHandler(handler),
		khttp.WithHTTPAddr("127.0.0.1:0"),
		khttp.WithHTTPSAddr(""),
	)
	require.NoError(t, err)
	return WithConfig(name, listenerKey, cfg)
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	return ln.Addr().String()
}

func selfSignedCert(t *testing.T) ([]byte, []byte) {
	t.Helper()
	priv, err := rsa.GenerateKey(srand.Reader, 2048)
	require.NoError(t, err)

	serialNumber, err := rand.Int(srand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	require.NoError(t, err)

	tmpl := &x509.Certificate{
		SerialNumber: serialNumber,
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage: []x509.ExtKeyUsage{
			x509.ExtKeyUsageServerAuth,
		},
		DNSNames:    []string{"localhost"},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}

	derBytes, err := x509.CreateCertificate(srand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	require.NoError(t, err)

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: derBytes})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)})
	return certPEM, keyPEM
}
