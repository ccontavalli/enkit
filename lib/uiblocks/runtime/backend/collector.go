package runtimebackend

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	runtimepb "github.com/ccontavalli/enkit/lib/uiblocks/runtime/proto"
)

const (
	DefaultClockTicksPerSecond    = 100.0
	DefaultGoroutineGroupLimit    = 40
	DefaultMaxGoroutineGroupLimit = 400
	DefaultThreadLimit            = 128
	DefaultMaxThreadLimit         = 512
	DefaultChildProcessLimit      = 128
	DefaultMaxChildProcessLimit   = 512
	DefaultSampleStackMaxLines    = 10
	DefaultSampleStackMaxBytes    = 2000
)

type CollectorOptions struct {
	ProcessEnabled        bool
	GoRuntimeEnabled      bool
	GoroutinesEnabled     bool
	ThreadsEnabled        bool
	ChildProcessesEnabled bool

	DefaultGoroutineGroupLimit    int
	MaxGoroutineGroupLimit        int
	DefaultGoroutineGroupingMode  runtimepb.RuntimeGoroutineGroupingMode
	AllowedGoroutineGroupingModes []runtimepb.RuntimeGoroutineGroupingMode
	DefaultThreadLimit            int
	MaxThreadLimit                int
	DefaultChildProcessLimit      int
	MaxChildProcessLimit          int

	SampleStackMaxLines int
	SampleStackMaxBytes int

	ProcRoot            string
	ClockTicksPerSecond float64
}

type CollectorOption func(*CollectorOptions)

type Collector struct {
	mu      sync.Mutex
	options CollectorOptions

	startedAt time.Time
	lastCPU   cpuSample
}

type cpuSample struct {
	at    time.Time
	ticks uint64
}

type runtimeGoroutineRow struct {
	state       string
	topFunction string
	count       int
	sampleStack string
	filterText  string
}

type runtimeGoroutineEntry struct {
	state          string
	topFunction    string
	canonicalStack string
	sampleStack    string
}

func NewCollector(opts ...CollectorOption) *Collector {
	options := defaultCollectorOptions()
	for _, opt := range opts {
		opt(&options)
	}
	options.normalize()
	return &Collector{
		options:   options,
		startedAt: time.Now().UTC(),
	}
}

func defaultCollectorOptions() CollectorOptions {
	return CollectorOptions{
		ProcessEnabled:        true,
		GoRuntimeEnabled:      true,
		GoroutinesEnabled:     true,
		ThreadsEnabled:        true,
		ChildProcessesEnabled: true,

		DefaultGoroutineGroupLimit:    DefaultGoroutineGroupLimit,
		MaxGoroutineGroupLimit:        DefaultMaxGoroutineGroupLimit,
		DefaultGoroutineGroupingMode:  runtimepb.DefaultGoroutineGroupingMode(),
		AllowedGoroutineGroupingModes: runtimepb.DefaultGoroutineGroupingModes(),
		DefaultThreadLimit:            DefaultThreadLimit,
		MaxThreadLimit:                DefaultMaxThreadLimit,
		DefaultChildProcessLimit:      DefaultChildProcessLimit,
		MaxChildProcessLimit:          DefaultMaxChildProcessLimit,

		SampleStackMaxLines: DefaultSampleStackMaxLines,
		SampleStackMaxBytes: DefaultSampleStackMaxBytes,

		ProcRoot:            "/proc",
		ClockTicksPerSecond: DefaultClockTicksPerSecond,
	}
}

func (o *CollectorOptions) normalize() {
	o.DefaultGoroutineGroupLimit, o.MaxGoroutineGroupLimit = normalizeLimitPair(o.DefaultGoroutineGroupLimit, o.MaxGoroutineGroupLimit, DefaultGoroutineGroupLimit)
	o.DefaultThreadLimit, o.MaxThreadLimit = normalizeLimitPair(o.DefaultThreadLimit, o.MaxThreadLimit, DefaultThreadLimit)
	o.DefaultChildProcessLimit, o.MaxChildProcessLimit = normalizeLimitPair(o.DefaultChildProcessLimit, o.MaxChildProcessLimit, DefaultChildProcessLimit)
	o.AllowedGoroutineGroupingModes = normalizeGoroutineGroupingModes(o.AllowedGoroutineGroupingModes)
	if !runtimepb.IsKnownGoroutineGroupingMode(o.DefaultGoroutineGroupingMode) {
		o.DefaultGoroutineGroupingMode = runtimepb.DefaultGoroutineGroupingMode()
	}
	if !goroutineGroupingModeAllowed(o.DefaultGoroutineGroupingMode, o.AllowedGoroutineGroupingModes) {
		o.DefaultGoroutineGroupingMode = o.AllowedGoroutineGroupingModes[0]
	}
	if o.SampleStackMaxLines <= 0 {
		o.SampleStackMaxLines = DefaultSampleStackMaxLines
	}
	if o.SampleStackMaxBytes <= 0 {
		o.SampleStackMaxBytes = DefaultSampleStackMaxBytes
	}
	if strings.TrimSpace(o.ProcRoot) == "" {
		o.ProcRoot = "/proc"
	}
	if o.ClockTicksPerSecond <= 0 {
		o.ClockTicksPerSecond = DefaultClockTicksPerSecond
	}
}

func normalizeLimitPair(defaultLimit int, maxLimit int, fallbackDefault int) (int, int) {
	if defaultLimit <= 0 {
		defaultLimit = fallbackDefault
	}
	if maxLimit <= 0 {
		maxLimit = defaultLimit
	}
	if defaultLimit > maxLimit {
		defaultLimit = maxLimit
	}
	return defaultLimit, maxLimit
}

func normalizeGoroutineGroupingModes(modes []runtimepb.RuntimeGoroutineGroupingMode) []runtimepb.RuntimeGoroutineGroupingMode {
	seen := map[runtimepb.RuntimeGoroutineGroupingMode]bool{}
	normalized := make([]runtimepb.RuntimeGoroutineGroupingMode, 0, len(modes))
	for _, mode := range modes {
		if !runtimepb.IsKnownGoroutineGroupingMode(mode) || seen[mode] {
			continue
		}
		seen[mode] = true
		normalized = append(normalized, mode)
	}
	if len(normalized) == 0 {
		return runtimepb.DefaultGoroutineGroupingModes()
	}
	return normalized
}

func WithProcessEnabled(enabled bool) CollectorOption {
	return func(o *CollectorOptions) {
		o.ProcessEnabled = enabled
	}
}

func WithGoRuntimeEnabled(enabled bool) CollectorOption {
	return func(o *CollectorOptions) {
		o.GoRuntimeEnabled = enabled
	}
}

func WithGoroutinesEnabled(enabled bool) CollectorOption {
	return func(o *CollectorOptions) {
		o.GoroutinesEnabled = enabled
	}
}

func WithThreadsEnabled(enabled bool) CollectorOption {
	return func(o *CollectorOptions) {
		o.ThreadsEnabled = enabled
	}
}

func WithChildProcessesEnabled(enabled bool) CollectorOption {
	return func(o *CollectorOptions) {
		o.ChildProcessesEnabled = enabled
	}
}

func WithDefaultGoroutineGroupLimit(limit int) CollectorOption {
	return func(o *CollectorOptions) {
		o.DefaultGoroutineGroupLimit = limit
	}
}

func WithMaxGoroutineGroupLimit(limit int) CollectorOption {
	return func(o *CollectorOptions) {
		o.MaxGoroutineGroupLimit = limit
	}
}

func WithDefaultGoroutineGroupingMode(mode runtimepb.RuntimeGoroutineGroupingMode) CollectorOption {
	return func(o *CollectorOptions) {
		o.DefaultGoroutineGroupingMode = mode
	}
}

func WithAllowedGoroutineGroupingModes(modes ...runtimepb.RuntimeGoroutineGroupingMode) CollectorOption {
	return func(o *CollectorOptions) {
		o.AllowedGoroutineGroupingModes = append([]runtimepb.RuntimeGoroutineGroupingMode{}, modes...)
	}
}

func WithDefaultThreadLimit(limit int) CollectorOption {
	return func(o *CollectorOptions) {
		o.DefaultThreadLimit = limit
	}
}

func WithMaxThreadLimit(limit int) CollectorOption {
	return func(o *CollectorOptions) {
		o.MaxThreadLimit = limit
	}
}

func WithDefaultChildProcessLimit(limit int) CollectorOption {
	return func(o *CollectorOptions) {
		o.DefaultChildProcessLimit = limit
	}
}

func WithMaxChildProcessLimit(limit int) CollectorOption {
	return func(o *CollectorOptions) {
		o.MaxChildProcessLimit = limit
	}
}

func WithSampleStackLimits(maxLines int, maxBytes int) CollectorOption {
	return func(o *CollectorOptions) {
		o.SampleStackMaxLines = maxLines
		o.SampleStackMaxBytes = maxBytes
	}
}

func WithProcRoot(root string) CollectorOption {
	return func(o *CollectorOptions) {
		o.ProcRoot = root
	}
}

func WithClockTicksPerSecond(ticks float64) CollectorOption {
	return func(o *CollectorOptions) {
		o.ClockTicksPerSecond = ticks
	}
}

func (c *Collector) Collect(req *runtimepb.GetRuntimeDiagnosticsRequest) *runtimepb.RuntimeDiagnosticsResponse {
	now := time.Now().UTC()
	options := c.options
	limit := effectiveLimit(0, options.DefaultGoroutineGroupLimit, options.MaxGoroutineGroupLimit)
	threadLimit := effectiveLimit(0, options.DefaultThreadLimit, options.MaxThreadLimit)
	childProcessLimit := effectiveLimit(0, options.DefaultChildProcessLimit, options.MaxChildProcessLimit)
	groupingMode := options.DefaultGoroutineGroupingMode
	rowFilter := ""
	if req != nil {
		limit = effectiveLimit(int(req.GetGoroutineGroupLimit()), options.DefaultGoroutineGroupLimit, options.MaxGoroutineGroupLimit)
		threadLimit = effectiveLimit(int(req.GetThreadLimit()), options.DefaultThreadLimit, options.MaxThreadLimit)
		childProcessLimit = effectiveLimit(int(req.GetChildProcessLimit()), options.DefaultChildProcessLimit, options.MaxChildProcessLimit)
		if req.GetGoroutineGroupingMode() != runtimepb.RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_UNSPECIFIED {
			groupingMode = req.GetGoroutineGroupingMode()
		}
		if !goroutineGroupingModeAllowed(groupingMode, options.AllowedGoroutineGroupingModes) {
			groupingMode = options.DefaultGoroutineGroupingMode
		}
		rowFilter = req.GetGoroutineRowFilter()
	}
	warnings := []string{}

	config := &runtimepb.RuntimeDiagnosticsConfig{
		ProcessEnabled:                 options.ProcessEnabled,
		GoRuntimeEnabled:               options.GoRuntimeEnabled,
		GoroutinesEnabled:              options.GoroutinesEnabled,
		ThreadsEnabled:                 options.ThreadsEnabled,
		ChildProcessesEnabled:          options.ChildProcessesEnabled,
		DefaultGoroutineGroupLimit:     int32(options.DefaultGoroutineGroupLimit),
		MaxGoroutineGroupLimit:         int32(options.MaxGoroutineGroupLimit),
		EffectiveGoroutineGroupLimit:   int32(limit),
		DefaultThreadLimit:             int32(options.DefaultThreadLimit),
		MaxThreadLimit:                 int32(options.MaxThreadLimit),
		EffectiveThreadLimit:           int32(threadLimit),
		DefaultChildProcessLimit:       int32(options.DefaultChildProcessLimit),
		MaxChildProcessLimit:           int32(options.MaxChildProcessLimit),
		EffectiveChildProcessLimit:     int32(childProcessLimit),
		SampleStackMaxLines:            int32(options.SampleStackMaxLines),
		SampleStackMaxBytes:            int32(options.SampleStackMaxBytes),
		AllowedGoroutineGroupingModes:  append([]runtimepb.RuntimeGoroutineGroupingMode{}, options.AllowedGoroutineGroupingModes...),
		EffectiveGoroutineGroupingMode: groupingMode,
		EffectiveGoroutineRowFilter:    rowFilter,
	}
	data := &runtimepb.RuntimeDiagnosticsData{
		CollectedAtUnix: now.Unix(),
	}

	if options.ProcessEnabled {
		process, available, processWarnings := c.collectProcessDiagnostics(now)
		data.Process = process
		config.ProcessAvailable = available
		warnings = append(warnings, processWarnings...)
	}
	if options.GoRuntimeEnabled {
		data.GoRuntime = collectRuntimeGoDiagnostics()
		config.GoRuntimeAvailable = true
	}
	if options.ThreadsEnabled {
		threads, available, threadWarnings := c.collectRuntimeThreads(threadLimit)
		data.Threads = threads
		config.ThreadsAvailable = available
		warnings = append(warnings, threadWarnings...)
	}
	if options.ChildProcessesEnabled {
		children, available, childWarnings := c.collectRuntimeChildProcesses(childProcessLimit)
		data.ChildProcesses = children
		config.ChildProcessesAvailable = available
		warnings = append(warnings, childWarnings...)
	}
	if options.GoroutinesEnabled {
		goroutineRows, available := c.collectRuntimeGoroutineRows(groupingMode)
		config.GoroutinesAvailable = available
		if available {
			goroutineGroups, goroutineWarning := filterAndLimitRuntimeGoroutineRows(goroutineRows, rowFilter, limit)
			data.GoroutineGroups = goroutineGroups
			if goroutineWarning != "" {
				warnings = append(warnings, goroutineWarning)
			}
		} else {
			warnings = append(warnings, "goroutine profile is unavailable")
		}
	}

	return &runtimepb.RuntimeDiagnosticsResponse{
		Config:   config,
		Data:     data,
		Warnings: warnings,
	}
}

func effectiveLimit(requested int, defaultLimit int, maxLimit int) int {
	limit := defaultLimit
	if requested > 0 {
		limit = requested
	}
	if maxLimit > 0 && limit > maxLimit {
		return maxLimit
	}
	return limit
}

func goroutineGroupingModeAllowed(mode runtimepb.RuntimeGoroutineGroupingMode, allowedModes []runtimepb.RuntimeGoroutineGroupingMode) bool {
	for _, allowed := range allowedModes {
		if mode == allowed {
			return true
		}
	}
	return false
}

func collectRuntimeGoDiagnostics() *runtimepb.RuntimeGoDiagnostics {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	lastGCUnix := int64(0)
	if mem.LastGC > 0 {
		lastGCUnix = time.Unix(0, int64(mem.LastGC)).Unix()
	}
	return &runtimepb.RuntimeGoDiagnostics{
		Goroutines:      int32(runtime.NumGoroutine()),
		Gomaxprocs:      int32(runtime.GOMAXPROCS(0)),
		NumCpu:          int32(runtime.NumCPU()),
		CgoCalls:        runtime.NumCgoCall(),
		AllocBytes:      int64(mem.Alloc),
		TotalAllocBytes: int64(mem.TotalAlloc),
		SysBytes:        int64(mem.Sys),
		HeapAllocBytes:  int64(mem.HeapAlloc),
		HeapObjects:     int64(mem.HeapObjects),
		GcCount:         int64(mem.NumGC),
		LastGcUnix:      lastGCUnix,
	}
}

func (c *Collector) procPath(parts ...string) string {
	items := append([]string{c.options.ProcRoot}, parts...)
	return filepath.Join(items...)
}

func (c *Collector) collectProcessDiagnostics(now time.Time) (*runtimepb.RuntimeProcessDiagnostics, bool, []string) {
	warnings := []string{}
	available := true
	stat, err := readProcStat(c.procPath("self", "stat"))
	if err != nil {
		warnings = append(warnings, "read /proc/self/stat: "+err.Error())
		available = false
	}
	executable, err := os.Executable()
	if err != nil {
		warnings = append(warnings, "read executable path: "+err.Error())
	}
	rssBytes, statusThreads, err := readProcStatusRSSAndThreads(c.procPath("self", "status"))
	if err != nil {
		warnings = append(warnings, "read /proc/self/status: "+err.Error())
		available = false
	}
	openFDCount := int32(0)
	if entries, err := os.ReadDir(c.procPath("self", "fd")); err == nil {
		openFDCount = int32(len(entries))
	} else {
		warnings = append(warnings, "read /proc/self/fd: "+err.Error())
		available = false
	}

	cpuTicks := stat.utimeTicks + stat.stimeTicks
	cpuSeconds := float64(cpuTicks) / c.options.ClockTicksPerSecond
	uptimeSeconds := c.processUptimeSeconds(now, stat, &warnings)
	averageCPU := 0.0
	if uptimeSeconds > 0 {
		averageCPU = cpuSeconds / float64(uptimeSeconds) * 100
	}
	threadCount := int32(stat.numThreads)
	if statusThreads > 0 {
		threadCount = int32(statusThreads)
	}

	return &runtimepb.RuntimeProcessDiagnostics{
		Pid:               int32(os.Getpid()),
		Ppid:              int32(stat.ppid),
		Executable:        executable,
		UptimeSeconds:     uptimeSeconds,
		CpuSeconds:        cpuSeconds,
		RecentCpuPercent:  c.processCPUPercent(now, cpuTicks),
		AverageCpuPercent: averageCPU,
		RssBytes:          rssBytes,
		ThreadCount:       threadCount,
		OpenFdCount:       openFDCount,
	}, available, warnings
}

func (c *Collector) processCPUPercent(now time.Time, ticks uint64) float64 {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.lastCPU.at.IsZero() {
		c.lastCPU = cpuSample{at: now, ticks: ticks}
		return 0
	}
	elapsed := now.Sub(c.lastCPU.at).Seconds()
	if elapsed <= 0 {
		return 0
	}
	deltaTicks := uint64(0)
	if ticks >= c.lastCPU.ticks {
		deltaTicks = ticks - c.lastCPU.ticks
	}
	c.lastCPU = cpuSample{at: now, ticks: ticks}
	return (float64(deltaTicks) / c.options.ClockTicksPerSecond) / elapsed * 100
}

func (c *Collector) processUptimeSeconds(now time.Time, stat procStat, warnings *[]string) int64 {
	if stat.starttimeTicks > 0 {
		if bootUnix, err := readProcStatBootTime(c.procPath("stat")); err == nil && bootUnix > 0 {
			startUnix := float64(bootUnix) + float64(stat.starttimeTicks)/c.options.ClockTicksPerSecond
			uptime := now.Sub(time.Unix(int64(startUnix), 0)).Seconds()
			if uptime > 0 {
				return int64(uptime)
			}
		} else if err != nil {
			*warnings = append(*warnings, "read /proc/stat btime: "+err.Error())
		}
	}
	if !c.startedAt.IsZero() {
		return int64(now.Sub(c.startedAt).Seconds())
	}
	return 0
}

type procStat struct {
	pid            int
	name           string
	state          string
	ppid           int
	utimeTicks     uint64
	stimeTicks     uint64
	numThreads     int
	starttimeTicks uint64
}

func readProcStat(path string) (procStat, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return procStat{}, err
	}
	return parseProcStat(string(data))
}

func parseProcStat(line string) (procStat, error) {
	line = strings.TrimSpace(line)
	open := strings.Index(line, "(")
	close := strings.LastIndex(line, ")")
	if open < 0 || close <= open {
		return procStat{}, os.ErrInvalid
	}
	pid, err := strconv.Atoi(strings.TrimSpace(line[:open]))
	if err != nil {
		return procStat{}, err
	}
	fields := strings.Fields(strings.TrimSpace(line[close+1:]))
	if len(fields) < 20 {
		return procStat{}, os.ErrInvalid
	}
	ppid, _ := strconv.Atoi(fields[1])
	utime, _ := strconv.ParseUint(fields[11], 10, 64)
	stime, _ := strconv.ParseUint(fields[12], 10, 64)
	numThreads, _ := strconv.Atoi(fields[17])
	starttime, _ := strconv.ParseUint(fields[19], 10, 64)
	return procStat{
		pid:            pid,
		name:           line[open+1 : close],
		state:          fields[0],
		ppid:           ppid,
		utimeTicks:     utime,
		stimeTicks:     stime,
		numThreads:     numThreads,
		starttimeTicks: starttime,
	}, nil
}

func readProcStatBootTime(path string) (int64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[0] != "btime" {
			continue
		}
		return strconv.ParseInt(fields[1], 10, 64)
	}
	return 0, os.ErrNotExist
}

func readProcStatusRSSAndThreads(path string) (int64, int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, err
	}
	rssBytes := int64(0)
	threads := 0
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch strings.TrimSuffix(fields[0], ":") {
		case "VmRSS":
			kb, _ := strconv.ParseInt(fields[1], 10, 64)
			rssBytes = kb * 1024
		case "Threads":
			threads, _ = strconv.Atoi(fields[1])
		}
	}
	return rssBytes, threads, nil
}

func (c *Collector) collectRuntimeThreads(limit int) ([]*runtimepb.RuntimeThread, bool, []string) {
	entries, err := os.ReadDir(c.procPath("self", "task"))
	if err != nil {
		return nil, false, []string{"read /proc/self/task: " + err.Error()}
	}
	threads := make([]*runtimepb.RuntimeThread, 0, len(entries))
	warnings := []string{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		tid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		stat, err := readProcStat(c.procPath("self", "task", entry.Name(), "stat"))
		if err != nil {
			warnings = append(warnings, "read thread stat "+entry.Name()+": "+err.Error())
			continue
		}
		waitChannel := ""
		if data, err := os.ReadFile(c.procPath("self", "task", entry.Name(), "wchan")); err == nil {
			waitChannel = strings.TrimSpace(string(data))
		}
		threads = append(threads, &runtimepb.RuntimeThread{
			Tid:         int32(tid),
			Name:        stat.name,
			State:       stat.state,
			CpuSeconds:  float64(stat.utimeTicks+stat.stimeTicks) / c.options.ClockTicksPerSecond,
			WaitChannel: waitChannel,
		})
	}
	sortRuntimeRowsByCPU(threads, func(thread *runtimepb.RuntimeThread) float64 {
		return thread.CpuSeconds
	}, func(thread *runtimepb.RuntimeThread) int32 {
		return thread.Tid
	})
	threads, truncationWarning := truncateRuntimeRows(threads, limit, "thread")
	if truncationWarning != "" {
		warnings = append(warnings, truncationWarning)
	}
	return threads, true, warnings
}

func (c *Collector) collectRuntimeChildProcesses(limit int) ([]*runtimepb.RuntimeChildProcess, bool, []string) {
	entries, err := os.ReadDir(c.options.ProcRoot)
	if err != nil {
		return nil, false, []string{"read /proc: " + err.Error()}
	}
	selfPID := os.Getpid()
	children := []*runtimepb.RuntimeChildProcess{}
	warnings := []string{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid == selfPID {
			continue
		}
		stat, err := readProcStat(c.procPath(entry.Name(), "stat"))
		if err != nil || stat.ppid != selfPID {
			continue
		}
		command := stat.name
		if data, err := os.ReadFile(c.procPath(entry.Name(), "cmdline")); err == nil {
			parts := strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
			if joined := strings.TrimSpace(strings.Join(parts, " ")); joined != "" {
				command = joined
			}
		} else {
			warnings = append(warnings, "read child cmdline "+entry.Name()+": "+err.Error())
		}
		children = append(children, &runtimepb.RuntimeChildProcess{
			Pid:        int32(pid),
			Name:       stat.name,
			State:      stat.state,
			CpuSeconds: float64(stat.utimeTicks+stat.stimeTicks) / c.options.ClockTicksPerSecond,
			Command:    command,
		})
	}
	sortRuntimeRowsByCPU(children, func(child *runtimepb.RuntimeChildProcess) float64 {
		return child.CpuSeconds
	}, func(child *runtimepb.RuntimeChildProcess) int32 {
		return child.Pid
	})
	children, truncationWarning := truncateRuntimeRows(children, limit, "child process")
	if truncationWarning != "" {
		warnings = append(warnings, truncationWarning)
	}
	return children, true, warnings
}

func sortRuntimeRowsByCPU[T any](rows []T, cpu func(T) float64, id func(T) int32) {
	sort.SliceStable(rows, func(i, j int) bool {
		leftCPU := cpu(rows[i])
		rightCPU := cpu(rows[j])
		if leftCPU != rightCPU {
			return leftCPU > rightCPU
		}
		return id(rows[i]) < id(rows[j])
	})
}

func truncateRuntimeRows[T any](rows []T, limit int, label string) ([]T, string) {
	if limit <= 0 || len(rows) <= limit {
		return rows, ""
	}
	total := len(rows)
	return rows[:limit], fmt.Sprintf("%s rows truncated: showing %d of %d", label, limit, total)
}

func (c *Collector) collectRuntimeGoroutineRows(mode runtimepb.RuntimeGoroutineGroupingMode) ([]runtimeGoroutineRow, bool) {
	dump, ok := goroutineDump()
	if !ok {
		return nil, false
	}
	entries := c.parseRuntimeGoroutineEntries(dump)
	if len(entries) == 0 {
		return nil, true
	}
	switch mode {
	case runtimepb.RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_NONE:
		rows := make([]runtimeGoroutineRow, 0, len(entries))
		for _, entry := range entries {
			rows = append(rows, newRuntimeGoroutineRow(entry.state, entry.topFunction, 1, entry.sampleStack))
		}
		return sortRuntimeGoroutineRows(rows), true
	case runtimepb.RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_STACK:
		return groupRuntimeGoroutineEntries(entries, func(entry runtimeGoroutineEntry) string {
			return entry.state + "\x00" + entry.canonicalStack
		}), true
	default:
		return groupRuntimeGoroutineEntries(entries, func(entry runtimeGoroutineEntry) string {
			return entry.state + "\x00" + entry.topFunction
		}), true
	}
}

func groupRuntimeGoroutineEntries(entries []runtimeGoroutineEntry, keyFn func(runtimeGoroutineEntry) string) []runtimeGoroutineRow {
	groups := map[string]*runtimeGoroutineRow{}
	for _, entry := range entries {
		key := keyFn(entry)
		item := groups[key]
		if item == nil {
			row := newRuntimeGoroutineRow(entry.state, entry.topFunction, 0, entry.sampleStack)
			groups[key] = &row
			item = &row
		}
		item.count++
	}
	rows := make([]runtimeGoroutineRow, 0, len(groups))
	for _, item := range groups {
		rows = append(rows, *item)
	}
	return sortRuntimeGoroutineRows(rows)
}

func sortRuntimeGoroutineRows(rows []runtimeGoroutineRow) []runtimeGoroutineRow {
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].count != rows[j].count {
			return rows[i].count > rows[j].count
		}
		if rows[i].state != rows[j].state {
			return rows[i].state < rows[j].state
		}
		if rows[i].topFunction != rows[j].topFunction {
			return rows[i].topFunction < rows[j].topFunction
		}
		return rows[i].sampleStack < rows[j].sampleStack
	})
	return rows
}

func newRuntimeGoroutineRow(state, topFunction string, count int, sampleStack string) runtimeGoroutineRow {
	return runtimeGoroutineRow{
		state:       state,
		topFunction: topFunction,
		count:       count,
		sampleStack: sampleStack,
		filterText:  strings.ToLower(strings.Join([]string{state, topFunction, sampleStack}, "\n")),
	}
}

func filterAndLimitRuntimeGoroutineRows(rows []runtimeGoroutineRow, rowFilter string, limit int) ([]*runtimepb.RuntimeGoroutineGroup, string) {
	needle := strings.ToLower(strings.TrimSpace(rowFilter))
	capacity := len(rows)
	if limit > 0 && limit < capacity {
		capacity = limit
	}
	out := make([]*runtimepb.RuntimeGoroutineGroup, 0, capacity)
	for _, row := range rows {
		if needle != "" && !strings.Contains(row.filterText, needle) {
			continue
		}
		if limit > 0 && len(out) >= limit {
			return out, fmt.Sprintf("goroutine rows truncated after filtering: showing %d matching rows; refine the row filter or request a higher goroutine_group_limit to inspect more", limit)
		}
		out = append(out, &runtimepb.RuntimeGoroutineGroup{
			State:       row.state,
			TopFunction: row.topFunction,
			Count:       int32(row.count),
			SampleStack: row.sampleStack,
		})
	}
	return out, ""
}

func goroutineDump() (string, bool) {
	var buffer bytes.Buffer
	if profile := pprof.Lookup("goroutine"); profile != nil {
		_ = profile.WriteTo(&buffer, 2)
		return buffer.String(), true
	}
	return "", false
}

func (c *Collector) parseRuntimeGoroutineEntries(text string) []runtimeGoroutineEntry {
	entries := []runtimeGoroutineEntry{}
	for _, block := range strings.Split(text, "\n\n") {
		lines := nonEmptyLines(block)
		if len(lines) == 0 || !strings.HasPrefix(lines[0], "goroutine ") {
			continue
		}
		state := goroutineHeaderState(lines[0])
		frames := canonicalStackFrames(lines[1:])
		top := "unknown"
		if len(frames) > 0 {
			top = frames[0]
		}
		entries = append(entries, runtimeGoroutineEntry{
			state:          state,
			topFunction:    top,
			canonicalStack: strings.Join(frames, "\n"),
			sampleStack:    sampleStack(lines, c.options.SampleStackMaxLines, c.options.SampleStackMaxBytes),
		})
	}
	return entries
}

func canonicalStackFrames(lines []string) []string {
	frames := make([]string, 0, len(lines)/2+1)
	for _, line := range lines {
		if line == "" {
			continue
		}
		if line[0] == '\t' || line[0] == ' ' {
			continue
		}
		frames = append(frames, canonicalFunctionName(line))
	}
	return frames
}

func canonicalFunctionName(line string) string {
	line = strings.TrimSpace(line)
	if line == "" {
		return "unknown"
	}
	if strings.HasPrefix(line, "created by ") {
		line = strings.TrimPrefix(line, "created by ")
		if idx := strings.Index(line, " in goroutine "); idx >= 0 {
			line = line[:idx]
		}
	}
	if open := lastCallOpenParen(line); open > 0 {
		return strings.TrimSpace(line[:open])
	}
	return line
}

func lastCallOpenParen(line string) int {
	close := strings.LastIndex(line, ")")
	if close < 0 {
		return -1
	}
	depth := 0
	for i := close; i >= 0; i-- {
		switch line[i] {
		case ')':
			depth++
		case '(':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func goroutineHeaderState(header string) string {
	open := strings.Index(header, "[")
	close := strings.Index(header, "]")
	if open < 0 || close <= open {
		return "unknown"
	}
	return strings.TrimSpace(header[open+1 : close])
}

func nonEmptyLines(block string) []string {
	raw := strings.Split(strings.TrimSpace(block), "\n")
	out := make([]string, 0, len(raw))
	for _, line := range raw {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

func sampleStack(lines []string, maxLines int, maxBytes int) string {
	if len(lines) > maxLines {
		lines = lines[:maxLines]
	}
	text := strings.Join(lines, "\n")
	if len(text) > maxBytes {
		return text[:maxBytes]
	}
	return text
}
