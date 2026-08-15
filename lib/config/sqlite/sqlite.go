// Config store backed by SQLite.
//
// SQLite uses JSON encoding for values and is optimized for programmatic access.
//
// Tuning knobs:
// - WithJournalMode, WithSynchronous, WithBusyTimeout control SQLite pragmas.
// - WithMaxOpenConns, WithMaxIdleConns configure connection pool limits.
//
// Defaults: journal_mode=WAL, synchronous=NORMAL, busy_timeout=5000ms.
//
// If the DSN contains modernc.org/sqlite _pragma parameters, the driver applies
// those first. Enkit then applies its configured PRAGMA defaults/options, so
// enkit settings override overlapping DSN pragmas. Set numeric PRAGMA options to
// 0, and string PRAGMA options to "", to skip the enkit setting and let the DSN
// value stand.
package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ccontavalli/enkit/lib/srand"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/directory"
	"github.com/ccontavalli/enkit/lib/config/revision"
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/multierror"
	modernsqlite "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS configs (
  scope TEXT NOT NULL,
  name TEXT NOT NULL,
  data BLOB NOT NULL,
  revision INTEGER,
  PRIMARY KEY (scope, name)
);
`

type SQLite struct {
	db             *sql.DB
	revisions      *revision.Generator
	checkpointStop chan struct{}
	checkpointDone chan struct{}
	closeOnce      sync.Once
	checkpointMu   sync.Mutex
	lastCheckpoint CheckpointStatus
}

const backgroundCheckpointInterval = time.Minute

type CheckpointMode string

const (
	CheckpointPassive  CheckpointMode = "PASSIVE"
	CheckpointFull     CheckpointMode = "FULL"
	CheckpointRestart  CheckpointMode = "RESTART"
	CheckpointTruncate CheckpointMode = "TRUNCATE"
)

type CheckpointResult struct {
	Busy               bool
	LogFrames          int
	CheckpointedFrames int
}

type CheckpointStatus struct {
	Result CheckpointResult
	At     time.Time
	Error  string
}

type options struct {
	dsn string

	journalMode       string
	synchronous       string
	busyTimeout       int
	maxOpenConns      int
	maxIdleConns      int
	cacheSize         int
	mmapSize          int
	tempStore         string
	journalSizeLimit  int
	walAutoCheckpoint int
	atomic            bool
	rng               srand.Rand
}

type Modifier func(*options) error

// Flags holds configuration options for SQLite stores.
type Flags struct {
	// Path specifies a filesystem path to the SQLite database.
	Path string
	// JournalMode configures PRAGMA journal_mode (for example, WAL). Empty skips
	// the enkit setting, allowing a DSN _pragma value to stand.
	JournalMode string
	// Synchronous configures PRAGMA synchronous (for example, NORMAL). Empty
	// skips the enkit setting, allowing a DSN _pragma value to stand.
	Synchronous string
	// BusyTimeoutMs configures PRAGMA busy_timeout in milliseconds. Zero skips
	// the enkit setting, allowing a DSN _pragma value to stand.
	BusyTimeoutMs int
	// MaxOpenConns configures the database/sql connection pool limit.
	MaxOpenConns int
	// MaxIdleConns configures the database/sql idle connection pool size.
	MaxIdleConns int
	// CacheSize configures PRAGMA cache_size (pages; negative means KiB). Zero
	// skips the enkit setting, allowing a DSN _pragma value to stand.
	CacheSize int
	// MmapSize configures PRAGMA mmap_size in bytes. Zero skips the enkit
	// setting, allowing a DSN _pragma value to stand.
	MmapSize int
	// TempStore configures PRAGMA temp_store (DEFAULT, FILE, MEMORY). Empty
	// skips the enkit setting, allowing a DSN _pragma value to stand.
	TempStore string
	// JournalSizeLimit configures PRAGMA journal_size_limit in bytes. Zero
	// leaves SQLite's current setting unchanged.
	JournalSizeLimit int
	// WALAutoCheckpoint configures PRAGMA wal_autocheckpoint in pages. Zero
	// leaves SQLite's current setting unchanged.
	WALAutoCheckpoint int
}

// DefaultFlags returns a new Flags struct with default values.
func DefaultFlags() *Flags {
	return &Flags{
		JournalMode:       "WAL",
		Synchronous:       "NORMAL",
		BusyTimeoutMs:     5000,
		MaxOpenConns:      8,
		MaxIdleConns:      8,
		CacheSize:         -2000,
		MmapSize:          64 * 1024 * 1024,
		TempStore:         "MEMORY",
		JournalSizeLimit:  256 * 1024 * 1024,
		WALAutoCheckpoint: 1000,
	}
}

// Register registers the sqlite flags with the provided FlagSet.
func (f *Flags) Register(set kflags.FlagSet, prefix string) *Flags {
	set.StringVar(&f.Path, prefix+"config-store-sqlite-path", f.Path, "Custom path for SQLite config backend (optional, defaults to user config dir)")
	set.StringVar(&f.JournalMode, prefix+"config-store-sqlite-journal-mode", f.JournalMode, "SQLite journal mode (for example, WAL); overrides DSN _pragma, set empty to leave DSN/default driver behavior unchanged")
	set.StringVar(&f.Synchronous, prefix+"config-store-sqlite-synchronous", f.Synchronous, "SQLite synchronous mode (for example, NORMAL); overrides DSN _pragma, set empty to leave DSN/default driver behavior unchanged")
	set.IntVar(&f.BusyTimeoutMs, prefix+"config-store-sqlite-busy-timeout-ms", f.BusyTimeoutMs, "SQLite busy timeout in milliseconds; overrides DSN _pragma, set 0 to leave DSN/default driver behavior unchanged")
	set.IntVar(&f.MaxOpenConns, prefix+"config-store-sqlite-max-open-conns", f.MaxOpenConns, "SQLite max open connections (database/sql)")
	set.IntVar(&f.MaxIdleConns, prefix+"config-store-sqlite-max-idle-conns", f.MaxIdleConns, "SQLite max idle connections (database/sql)")
	set.IntVar(&f.CacheSize, prefix+"config-store-sqlite-cache-size", f.CacheSize, "SQLite cache_size pragma (pages; negative means KiB); overrides DSN _pragma, set 0 to leave DSN/default driver behavior unchanged")
	set.IntVar(&f.MmapSize, prefix+"config-store-sqlite-mmap-size", f.MmapSize, "SQLite mmap_size pragma in bytes; overrides DSN _pragma, set 0 to leave DSN/default driver behavior unchanged")
	set.StringVar(&f.TempStore, prefix+"config-store-sqlite-temp-store", f.TempStore, "SQLite temp_store pragma (DEFAULT, FILE, MEMORY); overrides DSN _pragma, set empty to leave DSN/default driver behavior unchanged")
	set.IntVar(&f.JournalSizeLimit, prefix+"config-store-sqlite-journal-size-limit", f.JournalSizeLimit, "SQLite journal_size_limit in bytes; set 0 to leave SQLite's current setting unchanged")
	set.IntVar(&f.WALAutoCheckpoint, prefix+"config-store-sqlite-wal-autocheckpoint", f.WALAutoCheckpoint, "SQLite WAL auto-checkpoint interval in pages; set 0 to leave SQLite's current setting unchanged")
	return f
}

// FromFlags returns a Modifier that applies SQLite flags.
func FromFlags(flags *Flags) Modifier {
	return func(o *options) error {
		if flags == nil {
			return nil
		}
		if flags.Path != "" {
			o.dsn = flags.Path
		}
		o.journalMode = flags.JournalMode
		o.synchronous = flags.Synchronous
		o.busyTimeout = flags.BusyTimeoutMs
		o.maxOpenConns = flags.MaxOpenConns
		o.maxIdleConns = flags.MaxIdleConns
		o.cacheSize = flags.CacheSize
		o.mmapSize = flags.MmapSize
		o.tempStore = flags.TempStore
		o.journalSizeLimit = flags.JournalSizeLimit
		o.walAutoCheckpoint = flags.WALAutoCheckpoint
		return nil
	}
}

// WithDSN specifies the SQLite data source name. DSN _pragma parameters are
// applied by modernc.org/sqlite before enkit applies configured PRAGMA
// defaults/options; set overlapping enkit PRAGMA options to zero or empty to let
// DSN values stand.
func WithDSN(dsn string) Modifier {
	return func(o *options) error {
		o.dsn = dsn
		return nil
	}
}

// WithPath specifies a filesystem path to the SQLite database.
func WithPath(path string) Modifier {
	return func(o *options) error {
		o.dsn = path
		return nil
	}
}

// WithJournalMode sets the SQLite journal_mode pragma (for example, WAL).
func WithJournalMode(mode string) Modifier {
	return func(o *options) error {
		o.journalMode = mode
		return nil
	}
}

// WithSynchronous sets the SQLite synchronous pragma (for example, NORMAL).
func WithSynchronous(mode string) Modifier {
	return func(o *options) error {
		o.synchronous = mode
		return nil
	}
}

// WithBusyTimeout sets the SQLite busy_timeout pragma in milliseconds.
func WithBusyTimeout(timeoutMs int) Modifier {
	return func(o *options) error {
		o.busyTimeout = timeoutMs
		return nil
	}
}

// WithMaxOpenConns configures the database/sql connection pool limit.
func WithMaxOpenConns(count int) Modifier {
	return func(o *options) error {
		o.maxOpenConns = count
		return nil
	}
}

// WithMaxIdleConns configures the database/sql idle connection pool size.
func WithMaxIdleConns(count int) Modifier {
	return func(o *options) error {
		o.maxIdleConns = count
		return nil
	}
}

// WithCacheSize sets the SQLite cache_size pragma (pages; negative means KiB).
func WithCacheSize(size int) Modifier {
	return func(o *options) error {
		o.cacheSize = size
		return nil
	}
}

// WithMmapSize sets the SQLite mmap_size pragma in bytes.
func WithMmapSize(size int) Modifier {
	return func(o *options) error {
		o.mmapSize = size
		return nil
	}
}

// WithTempStore sets the SQLite temp_store pragma (DEFAULT, FILE, MEMORY).
func WithTempStore(mode string) Modifier {
	return func(o *options) error {
		o.tempStore = mode
		return nil
	}
}

// WithJournalSizeLimit sets SQLite's journal_size_limit in bytes.
func WithJournalSizeLimit(bytes int) Modifier {
	return func(o *options) error {
		o.journalSizeLimit = bytes
		return nil
	}
}

// WithAtomic enables or disables atomic descriptor operations. It is enabled
// by default.
func WithAtomic(enabled bool) Modifier {
	return func(o *options) error {
		o.atomic = enabled
		return nil
	}
}

// WithWALAutoCheckpoint sets SQLite's WAL auto-checkpoint interval in pages.
func WithWALAutoCheckpoint(pages int) Modifier {
	return func(o *options) error {
		o.walAutoCheckpoint = pages
		return nil
	}
}

// WithRng sets the RNG used to initialize per-record revisions.
func WithRng(rng srand.Rand) Modifier {
	return func(o *options) error {
		o.rng = rng
		return nil
	}
}

// New opens a SQLite database and ensures the schema is ready.
func New(mods ...Modifier) (*SQLite, error) {
	opts, err := configuredOptions(mods...)
	if err != nil {
		return nil, err
	}
	var revisions *revision.Generator
	if opts.atomic {
		revisions, err = revision.NewGenerator(opts.rng)
		if err != nil {
			return nil, err
		}
	}
	db, err := openDB(opts)
	if err != nil {
		return nil, err
	}
	s := &SQLite{
		db:             db,
		revisions:      revisions,
		checkpointStop: make(chan struct{}),
		checkpointDone: make(chan struct{}),
	}
	go s.runBackgroundCheckpoints()
	return s, nil
}

// DefaultPath returns the default sqlite database path for an app/namespace.
func DefaultPath(app string, namespaces ...string) (string, error) {
	dir, err := directory.GetConfigDir(app, namespaces...)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.db"), nil
}

// Close releases the underlying database resources.
func (s *SQLite) Close() error {
	s.closeOnce.Do(func() { close(s.checkpointStop) })
	<-s.checkpointDone
	return s.db.Close()
}

// Checkpoint requests a WAL checkpoint and reports whether active readers
// prevented all frames from being checkpointed.
func (s *SQLite) Checkpoint(ctx context.Context, mode CheckpointMode) (CheckpointResult, error) {
	switch mode {
	case CheckpointPassive, CheckpointFull, CheckpointRestart, CheckpointTruncate:
	default:
		return CheckpointResult{}, fmt.Errorf("invalid SQLite checkpoint mode %q", mode)
	}
	var busy int
	var result CheckpointResult
	err := s.db.QueryRowContext(ctx, "PRAGMA wal_checkpoint("+string(mode)+");").Scan(
		&busy,
		&result.LogFrames,
		&result.CheckpointedFrames,
	)
	result.Busy = busy != 0
	s.recordCheckpoint(result, err)
	return result, err
}

func (s *SQLite) LastCheckpoint() CheckpointStatus {
	s.checkpointMu.Lock()
	defer s.checkpointMu.Unlock()
	return s.lastCheckpoint
}

func (s *SQLite) recordCheckpoint(result CheckpointResult, err error) {
	status := CheckpointStatus{Result: result, At: time.Now().UTC()}
	if err != nil {
		status.Error = err.Error()
	}
	s.checkpointMu.Lock()
	s.lastCheckpoint = status
	s.checkpointMu.Unlock()
}

func (s *SQLite) runBackgroundCheckpoints() {
	defer close(s.checkpointDone)
	ticker := time.NewTicker(backgroundCheckpointInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.checkpointStop:
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, _ = s.Checkpoint(ctx, CheckpointPassive)
			cancel()
		}
	}
}

// Open returns a Loader scoped to the provided app and namespaces.
func (s *SQLite) Open(app string, namespaces ...string) (config.Loader, error) {
	scope, err := storeScope(app, namespaces...)
	if err != nil {
		return nil, err
	}
	loader, err := newLoader(s.db, scope, s.revisions)
	if err != nil {
		return nil, err
	}
	return loader, nil
}

// Explore returns a store that lists child namespaces under the provided path.
func (s *SQLite) Explore(app string, namespaces ...string) (config.Explorer, error) {
	if err := config.ValidateScope(app, namespaces...); err != nil {
		return nil, err
	}
	return &explorator{db: s.db, app: app, base: append([]string(nil), namespaces...)}, nil
}

func (s *SQLite) ParsePath(path string) (config.ParsedPath, error) {
	return config.DefaultParsePath(path)
}

type explorator struct {
	db   *sql.DB
	app  string
	base []string
}

func (s *explorator) List(mods ...config.ListModifier) ([]config.Descriptor, error) {
	opts := &config.ListOptions{}
	if err := config.ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	if opts.Unmarshal != nil {
		return nil, fmt.Errorf("namespace list does not support unmarshal")
	}
	if opts.Data != nil {
		return nil, fmt.Errorf("namespace list does not support data callbacks")
	}

	scope, err := storeScope(s.app, s.base...)
	if err != nil {
		return nil, err
	}
	lower, upper := descendantScopeBounds(scope)
	rows, err := s.db.Query(
		`SELECT DISTINCT scope FROM configs WHERE scope COLLATE BINARY >= ? AND scope COLLATE BINARY < ?`,
		lower,
		upper,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	childSet := map[string]struct{}{}
	for rows.Next() {
		var scope string
		if err := rows.Scan(&scope); err != nil {
			return nil, err
		}
		if !strings.HasPrefix(scope, lower) {
			return nil, fmt.Errorf("scope query returned %q outside prefix %q", scope, lower)
		}
		rest := strings.TrimPrefix(scope, lower)
		if rest == "" {
			continue
		}
		parts := strings.Split(rest, "/")
		if len(parts) == 0 || parts[0] == "" {
			continue
		}
		childSet[config.DecodeKey(parts[0])] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	descs := config.SortedNamespaceDescriptors(s.base, config.KeysFromSet(childSet))
	return opts.Finalize(nil, descs, 0)
}

func (s *explorator) Delete(desc config.Descriptor) error {
	path := config.NamespacePathFromDescriptor(s.base, desc)
	target, err := storeScope(s.app, path...)
	if err != nil {
		return err
	}
	lower, upper := descendantScopeBounds(target)

	res, err := s.db.Exec(
		`DELETE FROM configs WHERE scope = ? OR (scope COLLATE BINARY >= ? AND scope COLLATE BINARY < ?)`,
		target,
		lower,
		upper,
	)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return os.ErrNotExist
	}
	return nil
}

func (s *explorator) Close() error { return nil }

func descendantScopeBounds(scope string) (string, string) {
	// Scope components may contain UTF-8, but both bounds share those bytes.
	// Incrementing the final ASCII '/' gives the exclusive prefix bound.
	lower := scope + "/"
	upper := scope + "0"
	return lower, upper
}

type Loader struct {
	db        *sql.DB
	scope     string
	revisions *revision.Generator

	listStmtLimit          *sql.Stmt
	listStmtStartLimit     *sql.Stmt
	listDataStmtLimit      *sql.Stmt
	listDataStmtStartLimit *sql.Stmt
	readStmt               *sql.Stmt
	writeStmt              *sql.Stmt
	writeRevisionStmt      *sql.Stmt
	createStmt             *sql.Stmt
	updateAtomicStmt       *sql.Stmt
	deleteStmt             *sql.Stmt
	deleteAtomicStmt       *sql.Stmt
}

func (l *Loader) List(mods ...config.ListModifier) ([]string, error) {
	opts := &config.ListOptions{}
	if err := config.ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	callback, needsData := opts.SelectedCallback()
	limit := -1
	if opts.Limit > 0 {
		limit = opts.Limit
	}
	stmt := l.listStmtLimit
	args := []interface{}{l.scope, limit, opts.Offset}
	if opts.StartFrom != "" {
		stmt = l.listStmtStartLimit
		args = []interface{}{l.scope, opts.StartFrom, limit, opts.Offset}
	}
	if callback != nil && needsData {
		stmt = l.listDataStmtLimit
		args = []interface{}{l.scope, limit, opts.Offset}
		if opts.StartFrom != "" {
			stmt = l.listDataStmtStartLimit
			args = []interface{}{l.scope, opts.StartFrom, limit, opts.Offset}
		}
		rows, err := stmt.Query(args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			var data []byte
			var storedRevision sql.NullInt64
			if err := rows.Scan(&name, &data, &storedRevision); err != nil {
				return nil, err
			}
			desc := config.Descriptor(config.Key(name))
			if l.revisions != nil {
				parsed, err := sqliteRevision(storedRevision)
				if err != nil {
					return nil, err
				}
				desc = revision.NewDescriptor(config.Key(name), parsed)
			}
			if err := callback(desc, data); err != nil {
				return nil, err
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return opts.FinalizeKeys(
			l.Read,
			nil,
			config.OptimizedStartFrom|config.OptimizedOffsetLimit|config.OptimizedData,
		)
	}

	rows, err := stmt.Query(args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if callback != nil {
			if err := callback(config.Key(name), nil); err != nil {
				return nil, err
			}
		} else {
			names = append(names, name)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return opts.FinalizeKeys(l.Read, names, config.OptimizedStartFrom|config.OptimizedOffsetLimit)
}

func (l *Loader) Read(desc config.Descriptor) (config.Descriptor, []byte, error) {
	name := desc.Key()
	atomic := config.IsAtomic(desc)
	if atomic && l.revisions == nil {
		return nil, nil, config.ErrAtomicUnsupported
	}
	var data []byte
	var storedRevision sql.NullInt64
	err := l.readStmt.QueryRow(l.scope, name).Scan(&data, &storedRevision)
	if err == sql.ErrNoRows {
		return nil, nil, os.ErrNotExist
	}
	if err != nil {
		return nil, nil, err
	}
	result := config.Descriptor(config.Key(name))
	if atomic {
		parsed, err := sqliteRevision(storedRevision)
		if err != nil {
			return nil, nil, err
		}
		result = revision.NewDescriptor(config.Key(name), parsed)
	}
	return result, data, nil
}

func (l *Loader) Write(desc config.Descriptor, data []byte) (config.Descriptor, error) {
	observed, hasObservation := desc.(*revision.Descriptor)
	name := desc.Key()
	atomicDesc, atomic := desc.(config.AtomicDescriptor)
	if hasObservation {
		if l.revisions == nil {
			return nil, config.ErrAtomicUnsupported
		}
		result, err := l.updateAtomicStmt.Exec(
			data, revision.MaxInt64, revision.MinInt64, l.scope, name, observed.Revision().Int64(),
		)
		if err := conflictIfUnchanged(result, err); err != nil {
			return nil, err
		}
		return revision.NewDescriptor(observed.Unwrap(), observed.Revision().Next()), nil
	}
	if atomic {
		if l.revisions == nil {
			return nil, config.ErrAtomicUnsupported
		}
		next := l.revisions.New()
		result, err := l.createStmt.Exec(l.scope, name, data, next.Int64())
		if err := conflictIfUnchanged(result, err); err != nil {
			return nil, err
		}
		return revision.NewDescriptor(atomicDesc.Unwrap(), next), nil
	}
	if l.revisions == nil {
		_, err := l.writeStmt.Exec(l.scope, name, data)
		if err != nil {
			return nil, err
		}
		return desc, nil
	}
	initial := l.revisions.New()
	var storedRevision int64
	err := l.writeRevisionStmt.QueryRow(
		l.scope, name, data, initial.Int64(), revision.MaxInt64, revision.MinInt64,
	).Scan(&storedRevision)
	if err != nil {
		return nil, err
	}
	return revision.NewDescriptor(desc, revision.FromInt64(storedRevision)), nil
}

func (l *Loader) Delete(desc config.Descriptor) error {
	observed, hasObservation := desc.(*revision.Descriptor)
	name := desc.Key()
	atomic := config.IsAtomic(desc)
	var result sql.Result
	var err error
	if hasObservation {
		if l.revisions == nil {
			return config.ErrAtomicUnsupported
		}
		result, err = l.deleteAtomicStmt.Exec(l.scope, name, observed.Revision().Int64())
		return conflictIfUnchanged(result, err)
	}
	if atomic {
		if l.revisions == nil {
			return config.ErrAtomicUnsupported
		}
		return config.ErrInvalidAtomicDescriptor
	}
	result, err = l.deleteStmt.Exec(l.scope, name)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return os.ErrNotExist
	}
	return nil
}

func (l *Loader) Close() error {
	return multierror.New([]error{
		closeStmt(l.listStmtLimit),
		closeStmt(l.listStmtStartLimit),
		closeStmt(l.listDataStmtLimit),
		closeStmt(l.listDataStmtStartLimit),
		closeStmt(l.readStmt),
		closeStmt(l.writeStmt),
		closeStmt(l.writeRevisionStmt),
		closeStmt(l.createStmt),
		closeStmt(l.updateAtomicStmt),
		closeStmt(l.deleteStmt),
		closeStmt(l.deleteAtomicStmt),
	})
}

func sqliteRevision(stored sql.NullInt64) (revision.Revision, error) {
	if !stored.Valid {
		return revision.Revision{}, fmt.Errorf("sqlite config revision is missing")
	}
	return revision.FromInt64(stored.Int64), nil
}

func conflictIfUnchanged(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return config.ErrConflict
	}
	return nil
}

func closeStmt(stmt *sql.Stmt) error {
	if stmt == nil {
		return nil
	}
	return stmt.Close()
}

func configuredOptions(mods ...Modifier) (options, error) {
	opts := options{
		journalMode:       "WAL",
		synchronous:       "NORMAL",
		busyTimeout:       5000,
		maxOpenConns:      8,
		maxIdleConns:      8,
		cacheSize:         -2000,
		mmapSize:          64 * 1024 * 1024,
		tempStore:         "MEMORY",
		journalSizeLimit:  256 * 1024 * 1024,
		walAutoCheckpoint: 1000,
		atomic:            true,
	}
	for _, m := range mods {
		if err := m(&opts); err != nil {
			return options{}, err
		}
	}
	if opts.dsn == "" {
		return options{}, fmt.Errorf("sqlite dsn is required")
	}
	stringPragmas := []struct {
		name  string
		value *string
	}{
		{name: "journal_mode", value: &opts.journalMode},
		{name: "synchronous", value: &opts.synchronous},
		{name: "temp_store", value: &opts.tempStore},
	}
	for _, pragma := range stringPragmas {
		normalized, err := normalizePragmaValue(pragma.name, *pragma.value)
		if err != nil {
			return options{}, err
		}
		*pragma.value = normalized
	}
	return opts, nil
}

func openDB(opts options) (*sql.DB, error) {
	db := sql.OpenDB(newSQLiteConnector(opts))
	if opts.maxOpenConns > 0 {
		db.SetMaxOpenConns(opts.maxOpenConns)
	}
	if opts.maxIdleConns > 0 {
		db.SetMaxIdleConns(opts.maxIdleConns)
	}
	if opts.journalMode != "" {
		if _, err := db.Exec("PRAGMA journal_mode=" + opts.journalMode + ";"); err != nil {
			db.Close()
			return nil, err
		}
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	var revisionType string
	err := db.QueryRow(`SELECT type FROM pragma_table_info('configs') WHERE name = 'revision'`).Scan(&revisionType)
	if err != nil || !strings.EqualFold(revisionType, "INTEGER") {
		db.Close()
		return nil, fmt.Errorf("incompatible sqlite config schema: revision column must be INTEGER")
	}
	return db, nil
}

func normalizePragmaValue(name string, value string) (string, error) {
	normalized := strings.ToUpper(strings.TrimSpace(value))
	if normalized == "" {
		return "", nil
	}

	valid := false
	switch name {
	case "journal_mode":
		switch normalized {
		case "DELETE", "TRUNCATE", "PERSIST", "MEMORY", "WAL", "OFF":
			valid = true
		}
	case "synchronous":
		switch normalized {
		case "OFF", "NORMAL", "FULL", "EXTRA", "0", "1", "2", "3":
			valid = true
		}
	case "temp_store":
		switch normalized {
		case "DEFAULT", "FILE", "MEMORY", "0", "1", "2":
			valid = true
		}
	default:
		return "", fmt.Errorf("unknown SQLite PRAGMA %q", name)
	}
	if !valid {
		return "", fmt.Errorf("invalid SQLite %s value %q", name, value)
	}
	return normalized, nil
}

type sqliteConnector struct {
	driver *modernsqlite.Driver
	dsn    string
}

func newSQLiteConnector(opts options) *sqliteConnector {
	sqliteDriver := &modernsqlite.Driver{}
	pragmas := sqliteConnectionPragmas{
		busyTimeout:       opts.busyTimeout,
		synchronous:       opts.synchronous,
		cacheSize:         opts.cacheSize,
		mmapSize:          opts.mmapSize,
		tempStore:         opts.tempStore,
		journalSizeLimit:  opts.journalSizeLimit,
		walAutoCheckpoint: opts.walAutoCheckpoint,
	}
	if pragmas.enabled() {
		sqliteDriver.RegisterConnectionHook(func(conn modernsqlite.ExecQuerierContext, dsn string) error {
			_ = dsn
			return pragmas.apply(conn)
		})
	}
	return &sqliteConnector{
		driver: sqliteDriver,
		dsn:    opts.dsn,
	}
}

type sqliteConnectionPragmas struct {
	busyTimeout       int
	synchronous       string
	cacheSize         int
	mmapSize          int
	tempStore         string
	journalSizeLimit  int
	walAutoCheckpoint int
}

func (p sqliteConnectionPragmas) enabled() bool {
	return p.busyTimeout > 0 || p.synchronous != "" || p.cacheSize != 0 || p.mmapSize > 0 || p.tempStore != "" || p.journalSizeLimit > 0 || p.walAutoCheckpoint > 0
}

func (p sqliteConnectionPragmas) apply(conn modernsqlite.ExecQuerierContext) error {
	ctx := context.Background()
	if p.busyTimeout > 0 {
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA busy_timeout=%d;", p.busyTimeout), nil); err != nil {
			return err
		}
	}
	if p.synchronous != "" {
		if _, err := conn.ExecContext(ctx, "PRAGMA synchronous="+p.synchronous+";", nil); err != nil {
			return err
		}
	}
	if p.cacheSize != 0 {
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA cache_size=%d;", p.cacheSize), nil); err != nil {
			return err
		}
	}
	if p.mmapSize > 0 {
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA mmap_size=%d;", p.mmapSize), nil); err != nil {
			return err
		}
	}
	if p.tempStore != "" {
		if _, err := conn.ExecContext(ctx, "PRAGMA temp_store="+p.tempStore+";", nil); err != nil {
			return err
		}
	}
	if p.journalSizeLimit > 0 {
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA journal_size_limit=%d;", p.journalSizeLimit), nil); err != nil {
			return err
		}
	}
	if p.walAutoCheckpoint > 0 {
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA wal_autocheckpoint=%d;", p.walAutoCheckpoint), nil); err != nil {
			return err
		}
	}
	return nil
}

func (c *sqliteConnector) Connect(ctx context.Context) (driver.Conn, error) {
	_ = ctx
	return c.driver.Open(c.dsn)
}

func (c *sqliteConnector) Driver() driver.Driver {
	return c.driver
}

func newLoader(db *sql.DB, scope string, revisions *revision.Generator) (*Loader, error) {
	loader := &Loader{db: db, scope: scope, revisions: revisions}
	statements := []struct {
		target **sql.Stmt
		query  string
	}{
		{&loader.listStmtLimit, `SELECT name FROM configs WHERE scope = ? ORDER BY name LIMIT ? OFFSET ?`},
		{&loader.listStmtStartLimit, `SELECT name FROM configs WHERE scope = ? AND name >= ? ORDER BY name LIMIT ? OFFSET ?`},
		{&loader.listDataStmtLimit, `SELECT name, data, revision FROM configs WHERE scope = ? ORDER BY name LIMIT ? OFFSET ?`},
		{&loader.listDataStmtStartLimit, `SELECT name, data, revision FROM configs WHERE scope = ? AND name >= ? ORDER BY name LIMIT ? OFFSET ?`},
		{&loader.readStmt, `SELECT data, revision FROM configs WHERE scope = ? AND name = ?`},
		{&loader.writeStmt, `INSERT INTO configs (scope, name, data, revision) VALUES (?, ?, ?, NULL)
		 ON CONFLICT(scope, name) DO UPDATE SET data = excluded.data`},
		{&loader.writeRevisionStmt, `INSERT INTO configs (scope, name, data, revision) VALUES (?, ?, ?, ?)
		 ON CONFLICT(scope, name) DO UPDATE SET data = excluded.data, revision = CASE configs.revision
		 WHEN ? THEN ? ELSE configs.revision + 1 END RETURNING revision`},
		{&loader.createStmt, `INSERT INTO configs (scope, name, data, revision) VALUES (?, ?, ?, ?)
		 ON CONFLICT(scope, name) DO NOTHING`},
		{&loader.updateAtomicStmt, `UPDATE configs SET data = ?, revision = CASE revision
		 WHEN ? THEN ? ELSE revision + 1 END WHERE scope = ? AND name = ? AND revision = ?`},
		{&loader.deleteStmt, `DELETE FROM configs WHERE scope = ? AND name = ?`},
		{&loader.deleteAtomicStmt, `DELETE FROM configs WHERE scope = ? AND name = ? AND revision = ?`},
	}
	for _, statement := range statements {
		prepared, err := db.Prepare(statement.query)
		if err != nil {
			_ = loader.Close()
			return nil, err
		}
		*statement.target = prepared
	}
	return loader, nil
}

func storeScope(app string, namespaces ...string) (string, error) {
	return config.JoinScope(config.DefaultKeyCodec(), "/", app, namespaces...)
}
