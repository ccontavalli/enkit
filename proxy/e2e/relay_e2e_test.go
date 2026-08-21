package e2e_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/bazelbuild/rules_go/go/runfiles"
)

const (
	enproxyRunfile = "enkit/proxy/enproxy_/enproxy"
	enkitRunfile   = "enkit/enkit/enkit_/enkit"
)

func TestRelayResumesAfterDisconnect(t *testing.T) {
	runRelayScenario(t, scenario{
		seed:         0x51a7e,
		bytesEachWay: 2 << 20,
		disconnects:  1,
		maxChunk:     32 << 10,
		maxPause:     time.Millisecond,
	})
}

func TestRelayResumeStress(t *testing.T) {
	seeds := []int64{0x5eed, 0xc0ffee, 0x51deca7}
	if value := os.Getenv("ENKIT_E2E_SEED"); value != "" {
		seed, err := strconv.ParseInt(value, 0, 64)
		if err != nil {
			t.Fatalf("invalid ENKIT_E2E_SEED %q: %v", value, err)
		}
		seeds = []int64{seed}
	}

	for _, seed := range seeds {
		seed := seed
		t.Run(fmt.Sprintf("seed_%x", seed), func(t *testing.T) {
			runRelayScenario(t, scenario{
				seed: seed,
				// Cross the 24-bit wire-counter wrap while repeatedly
				// reconnecting, rather than exercising only small offsets.
				bytesEachWay: 24 << 20,
				disconnects:  6,
				maxChunk:     64 << 10,
				maxPause:     4 * time.Millisecond,
			})
		})
	}
}

type scenario struct {
	seed         int64
	bytesEachWay int
	disconnects  int
	maxChunk     int
	maxPause     time.Duration
}

func runRelayScenario(t *testing.T, spec scenario) {
	t.Helper()
	if os.Getenv("TEST_SRCDIR") == "" && os.Getenv("RUNFILES_DIR") == "" && os.Getenv("RUNFILES_MANIFEST_FILE") == "" {
		t.Skip("requires Bazel-built enkit and enproxy binaries; run bazel test //proxy/e2e:relay_e2e_test")
	}
	t.Logf("relay E2E seed: %#x (re-run with --test_env=ENKIT_E2E_SEED=%d)", spec.seed, spec.seed)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	enproxy := mustRunfile(t, enproxyRunfile)
	enkit := mustRunfile(t, enkitRunfile)
	proxyReservation := reserveTCPListener(t)
	proxyAddr := proxyReservation.Addr().String()
	localReservation := reserveTCPListener(t)
	localAddr := localReservation.Addr().String()

	upload := randomBytes(spec.seed^0x13579, spec.bytesEachWay)
	download := randomBytes(spec.seed^0x24680, spec.bytesEachWay)
	backend := startBackend(t, upload, download, spec.seed, spec.maxChunk, spec.maxPause)

	configPath := writeConfig(t, proxyAddr)
	if err := proxyReservation.Close(); err != nil {
		t.Fatal(err)
	}
	proxyProcess := startProcess(t, "enproxy", enproxy,
		"--config="+configPath,
		"--config-store=directory:multi",
		"--config-store-directory-path=/",
		"--config-missing=error",
		"--without-authentication",
		"--http-port=0",
		"--log-file-path=",
	)
	waitForTCP(t, ctx, proxyAddr, proxyProcess)

	breaker := startFaultProxy(t, proxyAddr)
	_, targetPort, err := net.SplitHostPort(backend.addr)
	if err != nil {
		t.Fatal(err)
	}
	if err := localReservation.Close(); err != nil {
		t.Fatal(err)
	}
	tunnelProcess := startProcess(t, "enkit tunnel", enkit,
		"--log-file-path=",
		"tunnel",
		"--proxy=http://"+breaker.addr,
		"--listen="+localAddr,
		"--check-access=false",
		"--browser-ack-interval=20ms",
		"--browser-ping-interval=200ms",
		"--browser-ping-timeout=2s",
		"127.0.0.1",
		targetPort,
	)
	client := dialProcess(t, ctx, localAddr, tunnelProcess)
	defer client.Close()

	var uploaded atomic.Int64
	var downloaded atomic.Int64
	errCh := make(chan error, 2)
	uploadDone := make(chan struct{})
	go func() {
		defer close(uploadDone)
		errCh <- writeRandomly(ctx, client, upload, rand.New(rand.NewSource(spec.seed^0xabc)), spec.maxChunk, spec.maxPause, &uploaded)
	}()
	go func() {
		errCh <- readExactly(ctx, client, download, &downloaded, uploadDone)
	}()

	if err := waitForProgress(ctx, &uploaded, &downloaded, 1); err != nil {
		dumpProcesses(tunnelProcess, proxyProcess)
		t.Fatalf("waiting for bidirectional progress: %v (uploaded=%d downloaded=%d)\nenkit tunnel output:\n%s\nenproxy output:\n%s",
			err, uploaded.Load(), downloaded.Load(), tunnelProcess.output(), proxyProcess.output())
	}
	dropRand := rand.New(rand.NewSource(spec.seed ^ 0xdef))
	for drop := 0; drop < spec.disconnects; drop++ {
		beforeAccepts := breaker.accepted.Load()
		beforeProgress := uploaded.Load() + downloaded.Load()
		pause := time.Duration(dropRand.Int63n(int64(35 * time.Millisecond)))
		select {
		case <-ctx.Done():
			t.Fatalf("before disconnect %d: %v", drop+1, ctx.Err())
		case <-time.After(pause):
		}
		_, err := breaker.dropWhenActive(ctx)
		if err != nil {
			dumpProcesses(tunnelProcess, proxyProcess)
			t.Fatalf("disconnect %d: %v (uploaded=%d downloaded=%d)\nenkit tunnel output:\n%s\nenproxy output:\n%s",
				drop+1, err, uploaded.Load(), downloaded.Load(), tunnelProcess.output(), proxyProcess.output())
		}
		waitForReconnect(t, ctx, breaker, beforeAccepts)
		if drop+1 < spec.disconnects {
			if uploaded.Load()+downloaded.Load() == int64(2*spec.bytesEachWay) {
				t.Fatalf("stream completed before all disconnects were injected (%d of %d)", drop+1, spec.disconnects)
			}
			if err := waitForCombinedProgress(ctx, &uploaded, &downloaded, beforeProgress); err != nil {
				dumpProcesses(tunnelProcess, proxyProcess)
				t.Fatalf("stream made no progress after reconnect: %v (uploaded=%d downloaded=%d)\nenkit tunnel output:\n%s\nenproxy output:\n%s",
					err, uploaded.Load(), downloaded.Load(), tunnelProcess.output(), proxyProcess.output())
			}
		}
	}

	for completed := 0; completed < 2; completed++ {
		select {
		case err := <-errCh:
			if err != nil {
				t.Fatalf("end-to-end stream failed: %v\nenkit tunnel output:\n%s\nenproxy output:\n%s",
					err, tunnelProcess.output(), proxyProcess.output())
			}
		case <-ctx.Done():
			// SIGQUIT asks Go binaries for their goroutine dumps. This turns a
			// rare liveness failure into actionable process-level diagnostics.
			dumpProcesses(tunnelProcess, proxyProcess)
			t.Fatalf("end-to-end stream deadlocked: %v (uploaded=%d downloaded=%d)\nenkit tunnel output:\n%s\nenproxy output:\n%s",
				ctx.Err(), uploaded.Load(), downloaded.Load(), tunnelProcess.output(), proxyProcess.output())
		}
	}

	if err := backend.wait(ctx); err != nil {
		t.Fatalf("backend stream failed: %v\nenkit tunnel output:\n%s\nenproxy output:\n%s",
			err, tunnelProcess.output(), proxyProcess.output())
	}
	t.Logf("verified %d bytes in each direction across %d forced disconnects", spec.bytesEachWay, spec.disconnects)
}

func mustRunfile(t *testing.T, name string) string {
	t.Helper()
	path, err := runfiles.Rlocation(name)
	if err != nil {
		t.Fatalf("resolve %s: %v", name, err)
	}
	return path
}

func reserveTCPListener(t *testing.T) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return listener
}

func writeConfig(t *testing.T, proxyAddr string) string {
	t.Helper()
	path := t.TempDir() + "/enproxy.yaml"
	config := fmt.Sprintf(`listeners:
  - name: relay
    bind: %q
mapping:
  - name: nassh-relay
    from:
      path: /
    target:
      nassh:
        relayhost: %q
`, proxyAddr, proxyAddr)
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

type process struct {
	name string
	cmd  *exec.Cmd
	log  lockedBuffer
	done chan struct{}
	err  error
}

func startProcess(t *testing.T, name, binary string, args ...string) *process {
	t.Helper()
	p := &process{name: name, done: make(chan struct{})}
	p.cmd = exec.Command(binary, args...)
	p.cmd.Stdout = &p.log
	p.cmd.Stderr = &p.log
	if err := p.cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", name, err)
	}
	go func() {
		p.err = p.cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() {
		if p.cmd.Process != nil {
			_ = p.cmd.Process.Signal(syscall.SIGTERM)
		}
		select {
		case <-p.done:
		case <-time.After(3 * time.Second):
			if p.cmd.Process != nil {
				_ = p.cmd.Process.Kill()
			}
			<-p.done
		}
	})
	return p
}

func (p *process) output() string { return p.log.String() }

func dumpProcesses(processes ...*process) {
	for _, process := range processes {
		if process.cmd.Process != nil {
			_ = process.cmd.Process.Signal(syscall.SIGQUIT)
		}
	}
	time.Sleep(200 * time.Millisecond)
}

func waitForTCP(t *testing.T, ctx context.Context, addr string, process *process) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		conn, err := (&net.Dialer{Timeout: 100 * time.Millisecond}).DialContext(ctx, "tcp", addr)
		if err == nil {
			confirmListenerOwner(t, ctx, conn, process)
			_ = conn.Close()
			return
		}
		select {
		case <-process.done:
			t.Fatalf("%s exited before listening: %v\n%s", process.name, process.err, process.output())
		case <-ctx.Done():
			t.Fatalf("waiting for %s on %s: %v\n%s", process.name, addr, ctx.Err(), process.output())
		case <-ticker.C:
		}
	}
}

func dialProcess(t *testing.T, ctx context.Context, addr string, process *process) net.Conn {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		conn, err := (&net.Dialer{Timeout: 100 * time.Millisecond}).DialContext(ctx, "tcp", addr)
		if err == nil {
			confirmListenerOwner(t, ctx, conn, process)
			return conn
		}
		select {
		case <-process.done:
			t.Fatalf("%s exited before accepting connections: %v\n%s", process.name, process.err, process.output())
		case <-ctx.Done():
			t.Fatalf("waiting for %s on %s: %v\n%s", process.name, addr, ctx.Err(), process.output())
		case <-ticker.C:
		}
	}
}

// confirmListenerOwner prevents a parallel test from satisfying a dial after
// the process under test lost the close-and-bind race for a reserved address.
// Bind failures terminate immediately; a short stability interval lets Wait
// publish that exit before we accept the connection as belonging to process.
func confirmListenerOwner(t *testing.T, ctx context.Context, conn net.Conn, process *process) {
	t.Helper()
	timer := time.NewTimer(100 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-process.done:
		_ = conn.Close()
		t.Fatalf("%s exited after another listener answered on its address: %v\n%s", process.name, process.err, process.output())
	case <-ctx.Done():
		_ = conn.Close()
		t.Fatalf("confirming %s listener ownership: %v\n%s", process.name, ctx.Err(), process.output())
	case <-timer.C:
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *lockedBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(data)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

type backendServer struct {
	addr string
	done chan error
}

func startBackend(t *testing.T, upload, download []byte, seed int64, maxChunk int, maxPause time.Duration) *backendServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &backendServer{addr: listener.Addr().String(), done: make(chan error, 1)}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			server.done <- err
			return
		}
		defer conn.Close()
		writeDone := make(chan error, 1)
		go func() {
			writeDone <- writeRandomly(context.Background(), conn, download, rand.New(rand.NewSource(seed^0x987)), maxChunk, maxPause, nil)
		}()
		readErr := compareExactly(conn, upload)
		writeErr := <-writeDone
		server.done <- errors.Join(readErr, writeErr)
	}()
	return server
}

func (s *backendServer) wait(ctx context.Context) error {
	select {
	case err := <-s.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

type faultProxy struct {
	addr     string
	listener net.Listener
	target   string
	mu       sync.Mutex
	conns    map[*bridgedConn]struct{}
	accepted atomic.Int64
}

type bridgedConn struct {
	client net.Conn
	server net.Conn
	once   sync.Once
}

func (c *bridgedConn) close() {
	c.once.Do(func() {
		_ = c.client.Close()
		_ = c.server.Close()
	})
}

func startFaultProxy(t *testing.T, target string) *faultProxy {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &faultProxy{
		addr:     listener.Addr().String(),
		listener: listener,
		target:   target,
		conns:    make(map[*bridgedConn]struct{}),
	}
	t.Cleanup(func() {
		_ = listener.Close()
		p.dropAll()
	})
	go p.accept()
	return p
}

func (p *faultProxy) accept() {
	for {
		client, err := p.listener.Accept()
		if err != nil {
			return
		}
		server, err := net.Dial("tcp", p.target)
		if err != nil {
			_ = client.Close()
			continue
		}
		conn := &bridgedConn{client: client, server: server}
		p.mu.Lock()
		p.conns[conn] = struct{}{}
		p.mu.Unlock()
		p.accepted.Add(1)
		go p.bridge(conn)
	}
}

func (p *faultProxy) bridge(conn *bridgedConn) {
	done := make(chan struct{}, 2)
	copyOne := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		conn.close()
		done <- struct{}{}
	}
	go copyOne(conn.server, conn.client)
	go copyOne(conn.client, conn.server)
	<-done
	<-done
	p.mu.Lock()
	delete(p.conns, conn)
	p.mu.Unlock()
}

func (p *faultProxy) dropAll() int {
	p.mu.Lock()
	connections := make([]*bridgedConn, 0, len(p.conns))
	for conn := range p.conns {
		connections = append(connections, conn)
	}
	p.mu.Unlock()
	for _, conn := range connections {
		conn.close()
	}
	return len(connections)
}

func (p *faultProxy) dropWhenActive(ctx context.Context) (int, error) {
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if closed := p.dropAll(); closed != 0 {
			return closed, nil
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-ticker.C:
		}
	}
}

func waitForReconnect(t *testing.T, ctx context.Context, proxy *faultProxy, previous int64) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for proxy.accepted.Load() <= previous {
		select {
		case <-ctx.Done():
			t.Fatalf("relay did not reconnect after connection %d: %v", previous, ctx.Err())
		case <-ticker.C:
		}
	}
}

func waitForProgress(ctx context.Context, a, b *atomic.Int64, minimum int64) error {
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for a.Load() < minimum || b.Load() < minimum {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
	return nil
}

func waitForCombinedProgress(ctx context.Context, a, b *atomic.Int64, previous int64) error {
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for a.Load()+b.Load() <= previous {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
	return nil
}

func randomBytes(seed int64, size int) []byte {
	data := make([]byte, size)
	_, _ = rand.New(rand.NewSource(seed)).Read(data)
	return data
}

func writeRandomly(ctx context.Context, writer io.Writer, data []byte, random *rand.Rand, maxChunk int, maxPause time.Duration, progress *atomic.Int64) error {
	for offset := 0; offset < len(data); {
		chunk := 1 + random.Intn(maxChunk)
		if chunk > len(data)-offset {
			chunk = len(data) - offset
		}
		written, err := writer.Write(data[offset : offset+chunk])
		offset += written
		if progress != nil {
			progress.Store(int64(offset))
		}
		if err != nil {
			return err
		}
		if written == 0 {
			return io.ErrNoProgress
		}
		if maxPause > 0 && random.Intn(4) == 0 {
			pause := time.Duration(random.Int63n(int64(maxPause) + 1))
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(pause):
			}
		}
	}
	return nil
}

func readExactly(ctx context.Context, reader net.Conn, expected []byte, progress *atomic.Int64, uploadDone <-chan struct{}) error {
	actual := make([]byte, 32<<10)
	for offset := 0; offset < len(expected); {
		if deadline, ok := ctx.Deadline(); ok {
			_ = reader.SetReadDeadline(deadline)
		}
		want := len(actual)
		if want > len(expected)-offset {
			want = len(expected) - offset
		}
		read, err := io.ReadFull(reader, actual[:want])
		if !bytes.Equal(actual[:read], expected[offset:offset+read]) {
			return fmt.Errorf("download differs at byte %d", offset)
		}
		offset += read
		progress.Store(int64(offset))
		if err != nil {
			return err
		}
	}

	// Continue consuming until the opposite direction completes. A resume bug
	// that delivers replayed bytes must fail as corruption, rather than filling
	// the local TCP receive buffer and presenting as an unrelated deadlock.
	extra := []byte{0}
	for {
		select {
		case <-uploadDone:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		_ = reader.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
		read, err := reader.Read(extra)
		if read != 0 {
			return fmt.Errorf("received data beyond the expected %d download bytes", len(expected))
		}
		var networkError net.Error
		if err != nil && (!errors.As(err, &networkError) || !networkError.Timeout()) {
			return err
		}
	}
}

func compareExactly(reader io.Reader, expected []byte) error {
	actual := make([]byte, 32<<10)
	for offset := 0; offset < len(expected); {
		want := len(actual)
		if want > len(expected)-offset {
			want = len(expected) - offset
		}
		read, err := io.ReadFull(reader, actual[:want])
		if !bytes.Equal(actual[:read], expected[offset:offset+read]) {
			return fmt.Errorf("upload differs at byte %d", offset)
		}
		offset += read
		if err != nil {
			return err
		}
	}
	return nil
}
