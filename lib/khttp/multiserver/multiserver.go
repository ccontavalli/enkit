package multiserver

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/ccontavalli/enkit/lib/khttp"
	"github.com/ccontavalli/enkit/lib/knetwork"
	"github.com/ccontavalli/enkit/lib/multierror"
)

const shutdownTimeout = 5 * time.Second

type Modifier func(*Options) error

type Modifiers []Modifier

func (mods Modifiers) Apply(opts *Options) error {
	for _, mod := range mods {
		if err := mod(opts); err != nil {
			return err
		}
	}
	return nil
}

type Options struct {
	servers []*serverState
}

type ServerOperation string

const (
	ServerOperationDuplicate ServerOperation = "duplicate"
	ServerOperationStart     ServerOperation = "start"
	ServerOperationStop      ServerOperation = "stop"
)

type ServerError struct {
	Name        string
	ListenerKey string
	Operation   ServerOperation
	Err         error
}

func (e *ServerError) Error() string {
	return fmt.Sprintf("server %q listener %q %s: %v", e.Name, e.ListenerKey, e.Operation, e.Err)
}

func (e *ServerError) Unwrap() error {
	return e.Err
}

// WithConfig adds a named server config. name identifies the runtime slot.
// listenerKey identifies the socket that can be reused for that slot. A later
// Apply using the same name and listenerKey replaces the http.Server on a
// dup(2) of the current listener, then drains the old server. A different
// listenerKey closes the old listener before starting the replacement.
//
// The multiserver takes ownership of cfg; callers must not modify it
// after passing it here.
func WithConfig(name, listenerKey string, cfg *khttp.Config) Modifier {
	return func(opts *Options) error {
		if name == "" {
			return fmt.Errorf("server name cannot be empty")
		}
		if listenerKey == "" {
			return fmt.Errorf("server %q: listener key cannot be empty", name)
		}
		if cfg == nil {
			return fmt.Errorf("server %q: nil config", name)
		}
		http := cfg.HTTP != nil && cfg.HTTP.Addr != ""
		https := cfg.HTTPS != nil && cfg.HTTPS.Addr != ""
		if !http && !https {
			return fmt.Errorf("server %q does not expose http or https", name)
		}
		if http && cfg.HTTP.TLSConfig != nil {
			return fmt.Errorf("server %q exposes http with TLSConfig; use HTTPS instead", name)
		}
		if https && cfg.HTTPS.TLSConfig == nil {
			return fmt.Errorf("server %q exposes https without TLSConfig", name)
		}

		if http && !https {
			return opts.addServer(name, listenerKey, cfg.HTTP)
		}
		if https && !http {
			return opts.addServer(name, listenerKey, cfg.HTTPS)
		}

		if err := opts.addServer(name+":http", listenerKey+":http", cfg.HTTP); err != nil {
			return err
		}
		if err := opts.addServer(name+":https", listenerKey+":https", cfg.HTTPS); err != nil {
			return err
		}
		return nil
	}
}

func (opts *Options) addServer(name, listenerKey string, server *http.Server) error {
	for _, existing := range opts.servers {
		if existing.name == name {
			return fmt.Errorf("server %q already configured", name)
		}
		if existing.listenerKey == listenerKey {
			return fmt.Errorf("server %q uses listener key %q already configured by server %q", name, listenerKey, existing.name)
		}
	}
	opts.servers = append(opts.servers, &serverState{name: name, listenerKey: listenerKey, server: server})
	return nil
}

func WithServer(name, listenerKey string, srv *khttp.Server) Modifier {
	return func(opts *Options) error {
		cfg, err := khttp.ConfigFromServer(srv)
		if err != nil {
			return fmt.Errorf("server %q: %w", name, err)
		}
		return WithConfig(name, listenerKey, cfg)(opts)
	}
}

func WithBuilder(name, listenerKey string, mods ...khttp.ServerModifier) Modifier {
	return func(opts *Options) error {
		srv, err := khttp.New(mods...)
		if err != nil {
			return fmt.Errorf("server %q: %w", name, err)
		}
		return WithServer(name, listenerKey, srv)(opts)
	}
}

type MultiServer struct {
	// mu guards servers. Apply holds it across stop/start work so live-state
	// changes are serialized and easy to reason about.
	mu sync.Mutex

	// closeRequest receives the first shutdown cause. A buffered channel lets a
	// close request succeed without a separate boolean or error field.
	closeRequest chan error

	// servers contains only currently live server slots.
	servers map[string]*serverState
}

func New() *MultiServer {
	ms := &MultiServer{
		closeRequest: make(chan error, 1),
		servers:      map[string]*serverState{},
	}
	return ms
}

// Run starts the optional initial configuration, waits until Close is requested,
// then gracefully shuts down all live servers.
//
// A MultiServer is single-use: callers must call Run at most once. Live updates
// are performed by planning a new configuration and applying the returned
// Update while Run is active.
func (ms *MultiServer) Run(mods ...Modifier) error {
	if len(mods) > 0 {
		update, err := ms.Plan(mods...)
		if err != nil {
			return err
		}
		if err := update.Apply(); err != nil {
			_ = ms.requestClose(err)
		}
	}

	closeErr := <-ms.closeRequest

	ms.mu.Lock()
	servers := ms.servers
	ms.servers = map[string]*serverState{}
	ms.mu.Unlock()

	err := shutdownServers(servers)
	return errors.Join(closeErr, err)
}

// Close requests shutdown. The actual graceful server shutdown is performed by
// Run, so Close returns after recording the request. Applying new
// configurations after Close is invalid.
func (ms *MultiServer) Close() error {
	return ms.requestClose(nil)
}

func (ms *MultiServer) Addr(name string) string {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if srv, found := ms.servers[name]; found {
		return srv.addr()
	}
	return ""
}

func (ms *MultiServer) Plan(mods ...Modifier) (*Update, error) {
	opts := &Options{}
	if err := Modifiers(mods).Apply(opts); err != nil {
		return nil, err
	}

	return &Update{
		parent:  ms,
		servers: opts.servers,
	}, nil
}

type Update struct {
	parent  *MultiServer
	servers []*serverState
}

// Apply makes this update the desired live server set.
//
// Apply is not transactional. Replacements using an existing listener key keep
// the old server if duplicating or starting the replacement fails, even when
// the server name changes. Servers using listener keys not present in the new
// desired set are stopped before fresh listeners are opened.
//
// Per-server failures are returned as a multierror.MultiError containing
// *ServerError values.
func (u *Update) Apply() error {
	ms := u.parent
	return ms.apply(u.servers)
}

func (ms *MultiServer) apply(next []*serverState) error {
	ms.mu.Lock()
	defer ms.mu.Unlock()

	nextByListenerKey := map[string]*serverState{}
	for _, server := range next {
		nextByListenerKey[server.listenerKey] = server
	}
	currentByListenerKey := map[string]*serverState{}
	for _, server := range ms.servers {
		currentByListenerKey[server.listenerKey] = server
	}

	live := map[string]*serverState{}
	var errs []error

	for _, current := range ms.servers {
		_, found := nextByListenerKey[current.listenerKey]
		if !found {
			if err := current.drain(); err != nil {
				errs = append(errs, current.error(ServerOperationStop, err))
			}
		}
	}

	for _, server := range next {
		current, found := currentByListenerKey[server.listenerKey]
		if !found {
			if err := server.start(func(err error) {
				_ = ms.requestClose(err)
			}); err != nil {
				errs = append(errs, server.error(ServerOperationStart, err))
				continue
			}
			live[server.name] = server
			continue
		}

		dup, err := knetwork.DuplicateListener(current.rawListener)
		if err != nil {
			live[current.name] = current
			errs = append(errs, server.error(ServerOperationDuplicate, err))
			continue
		}
		if err := server.startOnListener(dup, func(err error) {
			_ = ms.requestClose(err)
		}); err != nil {
			_ = dup.Close()
			live[current.name] = current
			errs = append(errs, server.error(ServerOperationStart, err))
			continue
		}
		live[server.name] = server
		if err := current.drain(); err != nil {
			errs = append(errs, current.error(ServerOperationStop, err))
		}
	}
	ms.servers = live
	return multierror.New(errs)
}

func (ms *MultiServer) requestClose(err error) error {
	select {
	case ms.closeRequest <- err:
	default:
	}
	return nil
}

type serverState struct {
	name        string
	listenerKey string
	server      *http.Server
	rawListener net.Listener
}

func shutdownServers(servers map[string]*serverState) error {
	var errs []error
	for _, server := range servers {
		if err := server.shutdown(); err != nil {
			errs = append(errs, server.error(ServerOperationStop, err))
		}
	}
	return multierror.New(errs)
}

func (s *serverState) start(report func(error)) error {
	listener, err := net.Listen("tcp", s.server.Addr)
	if err != nil {
		return err
	}
	return s.startOnListener(listener, report)
}

func (s *serverState) startOnListener(raw net.Listener, report func(error)) error {
	s.rawListener = raw
	serveListener := raw
	if s.server.TLSConfig != nil {
		serveListener = tls.NewListener(raw, s.server.TLSConfig)
	}
	go func() {
		if err := s.server.Serve(serveListener); !isExpectedServeError(err) {
			report(fmt.Errorf("listener %q failed: %w", raw.Addr(), err))
		}
	}()
	return nil
}

func (s *serverState) shutdown() error {
	if err := s.closeListener(); err != nil {
		return err
	}
	return s.shutdownServer()
}

func (s *serverState) drain() error {
	if err := s.closeListener(); err != nil {
		return err
	}
	go func() {
		_ = s.shutdownServer()
	}()
	return nil
}

func (s *serverState) shutdownServer() error {
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	err := s.server.Shutdown(ctx)
	if isExpectedServeError(err) {
		return nil
	}
	return err
}

func (s *serverState) closeListener() error {
	err := s.rawListener.Close()
	if isExpectedServeError(err) {
		return nil
	}
	return err
}

func (s *serverState) addr() string {
	return s.rawListener.Addr().String()
}

func (s *serverState) error(operation ServerOperation, err error) *ServerError {
	return &ServerError{
		Name:        s.name,
		ListenerKey: s.listenerKey,
		Operation:   operation,
		Err:         err,
	}
}

func isExpectedServeError(err error) bool {
	return err == nil || errors.Is(err, http.ErrServerClosed) || errors.Is(err, net.ErrClosed)
}
