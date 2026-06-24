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

var shutdownTimeout = 5 * time.Second

type Modifier func(*Options) error

// ApplyOption customizes one Plan.Apply call.
type ApplyOption func(*applyOptions)

// DrainWaitGroupOption customizes a DrainWaitGroup.
type DrainWaitGroupOption func(*DrainWaitGroup)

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
	Bind        string
	Operation   ServerOperation
	Err         error
}

func (e *ServerError) Error() string {
	return fmt.Sprintf("server %q listener %q %s: %v", e.Name, e.ListenerKey, e.Operation, e.Err)
}

func (e *ServerError) Unwrap() error {
	return e.Err
}

type StalePlanError struct {
	PlanGeneration    uint64
	CurrentGeneration uint64
}

func (e *StalePlanError) Error() string {
	return fmt.Sprintf("stale multiserver plan: planned against generation %d, current generation is %d", e.PlanGeneration, e.CurrentGeneration)
}

type ChangeOperation string

const (
	ChangeOperationKeep   ChangeOperation = "keep"
	ChangeOperationReload ChangeOperation = "reload"
	ChangeOperationOpen   ChangeOperation = "open"
	ChangeOperationClose  ChangeOperation = "close"
)

type Change struct {
	Operation           ChangeOperation
	Name                string
	ListenerKey         string
	Bind                string
	PreviousName        string
	PreviousListenerKey string
	PreviousBind        string
	Message             string
}

type DrainEvent struct {
	Name        string
	ListenerKey string
	Bind        string
	Operation   ChangeOperation
	Err         error
}

// DrainWaitGroup tracks listeners retired by one Plan.Apply call.
//
// It is backed by sync.WaitGroup: callers can wait for all retired listeners
// to drain, observe each listener drain event, or run a callback once the whole
// apply's retired listener set has drained. A DrainWaitGroup must not be copied
// after first use.
type DrainWaitGroup struct {
	wg sync.WaitGroup

	mu         sync.Mutex
	events     []DrainEvent
	onDrain    func(DrainEvent)
	onDrained  func([]DrainEvent)
	done       chan struct{}
	finishOnce sync.Once
}

// NewDrainWaitGroup creates a wait group for listeners retired by one
// Plan.Apply call.
func NewDrainWaitGroup(options ...DrainWaitGroupOption) *DrainWaitGroup {
	group := &DrainWaitGroup{done: make(chan struct{})}
	for _, option := range options {
		option(group)
	}
	return group
}

// OnDrain registers a callback for each listener retired by a Plan.Apply call.
func OnDrain(callback func(DrainEvent)) DrainWaitGroupOption {
	return func(group *DrainWaitGroup) {
		group.onDrain = callback
	}
}

// OnDrained registers a callback after all listeners retired by a Plan.Apply
// call have drained.
func OnDrained(callback func([]DrainEvent)) DrainWaitGroupOption {
	return func(group *DrainWaitGroup) {
		group.onDrained = callback
	}
}

// WithDrainWaitGroup attaches group to one Plan.Apply call.
func WithDrainWaitGroup(group *DrainWaitGroup) ApplyOption {
	return func(opts *applyOptions) {
		opts.drainGroup = group
	}
}

// Wait blocks until all listeners retired by the associated Plan.Apply call
// have drained and the OnDrained callback has returned.
func (group *DrainWaitGroup) Wait() {
	<-group.Done()
}

// Done is closed when all listeners retired by the associated Plan.Apply call
// have drained and the OnDrained callback has returned.
func (group *DrainWaitGroup) Done() <-chan struct{} {
	return group.done
}

// Events returns the drain events completed so far.
func (group *DrainWaitGroup) Events() []DrainEvent {
	group.mu.Lock()
	defer group.mu.Unlock()
	return append([]DrainEvent(nil), group.events...)
}

func (group *DrainWaitGroup) add() {
	if group == nil {
		return
	}
	group.wg.Add(1)
}

func (group *DrainWaitGroup) complete(event DrainEvent) {
	if group == nil {
		return
	}
	group.mu.Lock()
	group.events = append(group.events, event)
	group.mu.Unlock()
	if group.onDrain != nil {
		group.onDrain(event)
	}
	group.wg.Done()
}

func (group *DrainWaitGroup) finish() {
	if group == nil {
		return
	}
	group.finishOnce.Do(func() {
		go func() {
			group.wg.Wait()
			events := group.Events()
			if group.onDrained != nil {
				group.onDrained(events)
			}
			close(group.done)
		}()
	})
}

type applyOptions struct {
	drainGroup *DrainWaitGroup
}

// WithConfig adds a named server config. name identifies the runtime slot.
// listenerKey identifies the socket that can be reused for that slot. A later
// Apply using the same name and listenerKey replaces the http.Server on a
// dup(2) of the current listener, then drains the old server. A different
// listenerKey closes the old listener before starting the replacement.
//
// The multiserver takes ownership of cfg; callers must not modify it after
// passing it here.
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
	state := &serverState{name: name, listenerKey: listenerKey, server: server}
	opts.servers = append(opts.servers, state)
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

	// generation changes every time a planned update is accepted for apply.
	generation uint64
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
// are performed by planning a new configuration and applying the returned Plan
// while Run is active.
func (ms *MultiServer) Run(mods ...Modifier) error {
	if len(mods) > 0 {
		plan, err := ms.Plan(mods...)
		if err != nil {
			return err
		}
		if err := plan.Apply(); err != nil {
			_ = ms.requestClose(err)
		}
	}

	closeErr := <-ms.closeRequest

	ms.mu.Lock()
	servers := ms.servers
	ms.servers = map[string]*serverState{}
	ms.mu.Unlock()

	var errs []error
	for _, server := range servers {
		if err := server.shutdown(); err != nil {
			errs = append(errs, server.error(ServerOperationStop, err))
		}
	}
	return errors.Join(closeErr, multierror.New(errs))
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

func (ms *MultiServer) Generation() uint64 {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	return ms.generation
}

func (ms *MultiServer) Plan(mods ...Modifier) (*Plan, error) {
	opts := &Options{}
	if err := Modifiers(mods).Apply(opts); err != nil {
		return nil, err
	}

	ms.mu.Lock()
	defer ms.mu.Unlock()
	return &Plan{
		parent:     ms,
		generation: ms.generation,
		steps:      ms.planSteps(opts.servers),
	}, nil
}

type Plan struct {
	parent     *MultiServer
	generation uint64
	steps      []planStep
}

type planStep struct {
	change  Change
	current *serverState
	next    *serverState
}

func (ms *MultiServer) planSteps(desired []*serverState) []planStep {
	nextByListenerKey := map[string]*serverState{}
	for _, server := range desired {
		nextByListenerKey[server.listenerKey] = server
	}
	currentByListenerKey := map[string]*serverState{}
	for _, server := range ms.servers {
		currentByListenerKey[server.listenerKey] = server
	}

	steps := []planStep{}
	for _, current := range ms.servers {
		if _, found := nextByListenerKey[current.listenerKey]; found {
			continue
		}
		steps = append(steps, planStep{
			change: Change{
				Operation:   ChangeOperationClose,
				Name:        current.name,
				ListenerKey: current.listenerKey,
				Bind:        current.bind(),
				Message:     fmt.Sprintf("close listener %q on %s", current.name, current.bind()),
			},
			current: current,
		})
	}

	for _, next := range desired {
		current, found := currentByListenerKey[next.listenerKey]
		if !found {
			steps = append(steps, planStep{
				change: Change{
					Operation:   ChangeOperationOpen,
					Name:        next.name,
					ListenerKey: next.listenerKey,
					Bind:        next.bind(),
					Message:     fmt.Sprintf("open listener %q on %s", next.name, next.bind()),
				},
				next: next,
			})
			continue
		}

		operation := ChangeOperationReload
		message := fmt.Sprintf("reload listener %q on %s reusing listener key %q", next.name, next.bind(), next.listenerKey)
		if current == next {
			operation = ChangeOperationKeep
			message = fmt.Sprintf("keep listener %q on %s", next.name, next.bind())
		}
		steps = append(steps, planStep{
			change: Change{
				Operation:           operation,
				Name:                next.name,
				ListenerKey:         next.listenerKey,
				Bind:                next.bind(),
				PreviousName:        current.name,
				PreviousListenerKey: current.listenerKey,
				PreviousBind:        current.bind(),
				Message:             message,
			},
			current: current,
			next:    next,
		})
	}
	return steps
}

func (p *Plan) Changes() []Change {
	changes := make([]Change, len(p.steps))
	for ix, step := range p.steps {
		changes[ix] = step.change
	}
	return changes
}

func (p *Plan) Generation() uint64 {
	return p.generation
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
func (p *Plan) Apply(options ...ApplyOption) error {
	opts := &applyOptions{}
	for _, option := range options {
		option(opts)
	}
	if opts.drainGroup != nil {
		defer opts.drainGroup.finish()
	}

	ms := p.parent
	ms.mu.Lock()
	defer ms.mu.Unlock()

	if p.generation != ms.generation {
		return &StalePlanError{
			PlanGeneration:    p.generation,
			CurrentGeneration: ms.generation,
		}
	}
	live := map[string]*serverState{}
	var errs []error
	changed := false

	for _, step := range p.steps {
		switch step.change.Operation {
		case ChangeOperationClose:
			if err := step.current.drain(ChangeOperationClose, opts.drainGroup); err != nil {
				errs = append(errs, step.current.error(ServerOperationStop, err))
			}
			changed = true
		case ChangeOperationOpen:
			if err := step.next.start(func(err error) {
				_ = ms.requestClose(err)
			}); err != nil {
				errs = append(errs, step.next.error(ServerOperationStart, err))
				continue
			}
			live[step.next.name] = step.next
			changed = true
		case ChangeOperationReload:
			dup, err := knetwork.DuplicateListener(step.current.rawListener)
			if err != nil {
				live[step.current.name] = step.current
				errs = append(errs, step.next.error(ServerOperationDuplicate, err))
				continue
			}
			if err := step.next.startOnListener(dup, func(err error) {
				_ = ms.requestClose(err)
			}); err != nil {
				_ = dup.Close()
				live[step.current.name] = step.current
				errs = append(errs, step.next.error(ServerOperationStart, err))
				continue
			}
			live[step.next.name] = step.next
			changed = true
			if err := step.current.drain(ChangeOperationReload, opts.drainGroup); err != nil {
				errs = append(errs, step.current.error(ServerOperationStop, err))
			}
		case ChangeOperationKeep:
			live[step.current.name] = step.current
		}
	}
	ms.servers = live
	if changed {
		ms.generation++
	}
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
	closeErr := s.closeListener()
	return errors.Join(closeErr, s.shutdownServer())
}

func (s *serverState) drain(operation ChangeOperation, group *DrainWaitGroup) error {
	closeErr := s.closeListener()
	if group != nil {
		group.add()
	}
	go func() {
		event := s.finishShutdown(operation, closeErr)
		if group != nil {
			group.complete(event)
		}
	}()
	return closeErr
}

func (s *serverState) finishShutdown(operation ChangeOperation, closeErr error) DrainEvent {
	err := errors.Join(closeErr, s.shutdownServer())
	return DrainEvent{
		Name:        s.name,
		ListenerKey: s.listenerKey,
		Bind:        s.bind(),
		Operation:   operation,
		Err:         err,
	}
}

func (s *serverState) shutdownServer() error {
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	err := s.server.Shutdown(ctx)
	if isExpectedServeError(err) {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		if closeErr := s.server.Close(); !isExpectedServeError(closeErr) {
			return errors.Join(err, closeErr)
		}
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

func (s *serverState) bind() string {
	return s.server.Addr
}

func (s *serverState) error(operation ServerOperation, err error) *ServerError {
	return &ServerError{
		Name:        s.name,
		ListenerKey: s.listenerKey,
		Bind:        s.bind(),
		Operation:   operation,
		Err:         err,
	}
}

func isExpectedServeError(err error) bool {
	return err == nil || errors.Is(err, http.ErrServerClosed) || errors.Is(err, net.ErrClosed)
}
