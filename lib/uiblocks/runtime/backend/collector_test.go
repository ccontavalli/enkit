package runtimebackend

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	runtimepb "github.com/ccontavalli/enkit/lib/uiblocks/runtime/proto"
)

const sampleGoroutineDump = `goroutine 1 [select]:
net/http.(*persistConn).roundTrip(0xc000111111, 0xc000222222)
	/usr/local/go/src/net/http/transport.go:2755 +0x7b0
main.main()
	/work/main.go:10 +0x1

goroutine 2 [select]:
net/http.(*persistConn).roundTrip(0xc000333333, 0xc000444444)
	/usr/local/go/src/net/http/transport.go:2755 +0x7b0
main.main()
	/work/main.go:10 +0x1

goroutine 3 [select]:
net/http.(*persistConn).roundTrip(0xc000555555, 0xc000666666)
	/usr/local/go/src/net/http/transport.go:2755 +0x7b0
other.entry()
	/work/other.go:15 +0x2

goroutine 4 [chan receive]:
google.golang.org/grpc/internal/transport.(*loopyWriter).run(0xc000777777)
	/work/grpc.go:20 +0x1
`

func TestCollectorIncludesProcessAndRuntime(t *testing.T) {
	diagnostics := NewCollector().Collect(&runtimepb.GetRuntimeDiagnosticsRequest{GoroutineGroupLimit: 10})
	data := diagnostics.GetData()
	if data.GetGoRuntime().GetGoroutines() <= 0 {
		t.Fatalf("goroutines = %d, want > 0", data.GetGoRuntime().GetGoroutines())
	}
	if data.GetProcess().GetPid() != int32(os.Getpid()) {
		t.Fatalf("pid = %d, want %d", data.GetProcess().GetPid(), os.Getpid())
	}
	if data.GetProcess().GetThreadCount() <= 0 {
		t.Fatalf("thread count = %d, want > 0", data.GetProcess().GetThreadCount())
	}
	if len(data.GetGoroutineGroups()) == 0 {
		t.Fatalf("goroutine groups = 0, want at least one")
	}
	if len(data.GetThreads()) == 0 {
		t.Fatalf("threads = 0, want at least one")
	}
	if !diagnostics.GetConfig().GetProcessAvailable() || !diagnostics.GetConfig().GetGoroutinesAvailable() {
		t.Fatalf("config = %+v, want process and goroutines available", diagnostics.GetConfig())
	}
}

func TestCollectorHonorsDisabledSections(t *testing.T) {
	diagnostics := NewCollector(
		WithProcessEnabled(false),
		WithGoRuntimeEnabled(false),
		WithGoroutinesEnabled(false),
		WithThreadsEnabled(false),
		WithChildProcessesEnabled(false),
		WithProcRoot("/path/that/does/not/exist"),
	).Collect(&runtimepb.GetRuntimeDiagnosticsRequest{})

	config := diagnostics.GetConfig()
	if config.GetProcessEnabled() || config.GetGoRuntimeEnabled() || config.GetGoroutinesEnabled() || config.GetThreadsEnabled() || config.GetChildProcessesEnabled() {
		t.Fatalf("config = %+v, want all sections disabled", config)
	}
	if diagnostics.GetData().GetProcess() != nil || diagnostics.GetData().GetGoRuntime() != nil || len(diagnostics.GetData().GetThreads()) != 0 {
		t.Fatalf("data = %+v, want disabled sections omitted", diagnostics.GetData())
	}
	if len(diagnostics.GetWarnings()) != 0 {
		t.Fatalf("warnings = %v, want none when disabled sections are not collected", diagnostics.GetWarnings())
	}
}

func TestCollectorReadsProcessFromProcRoot(t *testing.T) {
	root := t.TempDir()
	self := filepath.Join(root, "self")
	if err := os.MkdirAll(filepath.Join(self, "fd"), 0700); err != nil {
		t.Fatal(err)
	}
	bootUnix := time.Now().Unix() - 20
	if err := os.WriteFile(filepath.Join(root, "stat"), []byte("btime "+strconv.FormatInt(bootUnix, 10)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(self, "stat"), []byte(testProcStatLine(os.Getpid(), "fixture", "S", 123, 100, 50, 7, 200)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(self, "status"), []byte("VmRSS:\t42 kB\nThreads:\t7\n"), 0600); err != nil {
		t.Fatal(err)
	}

	diagnostics := NewCollector(
		WithProcRoot(root),
		WithClockTicksPerSecond(100),
		WithGoRuntimeEnabled(false),
		WithGoroutinesEnabled(false),
		WithThreadsEnabled(false),
		WithChildProcessesEnabled(false),
	).Collect(&runtimepb.GetRuntimeDiagnosticsRequest{})
	process := diagnostics.GetData().GetProcess()
	if process.GetPpid() != 123 || process.GetThreadCount() != 7 || process.GetRssBytes() != 42*1024 {
		t.Fatalf("process = %+v, want fixture ppid/thread/rss values", process)
	}
	if process.GetUptimeSeconds() < 10 || process.GetUptimeSeconds() > 30 {
		t.Fatalf("uptime = %d, want proc-derived uptime around 18s", process.GetUptimeSeconds())
	}
}

func TestCollectorLimitsThreadsAndChildren(t *testing.T) {
	root := t.TempDir()
	taskRoot := filepath.Join(root, "self", "task")
	if err := os.MkdirAll(taskRoot, 0700); err != nil {
		t.Fatal(err)
	}
	for _, tid := range []int{101, 102, 103} {
		dir := filepath.Join(taskRoot, strconv.Itoa(tid))
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(testProcStatLine(tid, "thread", "S", os.Getpid(), uint64(tid), 0, 1, 1)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, pid := range []int{201, 202, 203} {
		dir := filepath.Join(root, strconv.Itoa(pid))
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(testProcStatLine(pid, "child", "S", os.Getpid(), uint64(pid), 0, 1, 1)), 0600); err != nil {
			t.Fatal(err)
		}
	}

	diagnostics := NewCollector(
		WithProcRoot(root),
		WithClockTicksPerSecond(100),
		WithProcessEnabled(false),
		WithGoRuntimeEnabled(false),
		WithGoroutinesEnabled(false),
		WithDefaultThreadLimit(2),
		WithMaxThreadLimit(2),
		WithDefaultChildProcessLimit(1),
		WithMaxChildProcessLimit(1),
	).Collect(&runtimepb.GetRuntimeDiagnosticsRequest{ThreadLimit: 10, ChildProcessLimit: 10})
	if got := len(diagnostics.GetData().GetThreads()); got != 2 {
		t.Fatalf("thread rows = %d, want 2", got)
	}
	if got := len(diagnostics.GetData().GetChildProcesses()); got != 1 {
		t.Fatalf("child rows = %d, want 1", got)
	}
	if diagnostics.GetConfig().GetEffectiveThreadLimit() != 2 || diagnostics.GetConfig().GetEffectiveChildProcessLimit() != 1 {
		t.Fatalf("config = %+v, want clamped effective limits", diagnostics.GetConfig())
	}
	warnings := strings.Join(diagnostics.GetWarnings(), "\n")
	if !strings.Contains(warnings, "thread rows truncated") || !strings.Contains(warnings, "child process rows truncated") {
		t.Fatalf("warnings = %v, want thread and child truncation warnings", diagnostics.GetWarnings())
	}
}

func TestCollectorWarnsWhenGoroutineGroupsAreTruncated(t *testing.T) {
	blocked := make(chan struct{})
	defer close(blocked)
	started := make(chan struct{}, 2)

	go func() {
		started <- struct{}{}
		<-blocked
	}()
	go func() {
		started <- struct{}{}
		time.Sleep(5 * time.Second)
	}()
	<-started
	<-started

	diagnostics := NewCollector().Collect(&runtimepb.GetRuntimeDiagnosticsRequest{GoroutineGroupLimit: 1})
	if got := len(diagnostics.GetData().GetGoroutineGroups()); got != 1 {
		t.Fatalf("goroutine groups returned = %d, want 1", got)
	}
	found := false
	for _, warning := range diagnostics.GetWarnings() {
		if strings.Contains(warning, "goroutine rows truncated") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("warnings = %v, want goroutine truncation warning", diagnostics.GetWarnings())
	}
}

func TestCollectorHonorsCustomGoroutineGroupingModes(t *testing.T) {
	diagnostics := NewCollector(
		WithProcessEnabled(false),
		WithGoRuntimeEnabled(false),
		WithThreadsEnabled(false),
		WithChildProcessesEnabled(false),
		WithAllowedGoroutineGroupingModes(runtimepb.RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_STACK),
		WithDefaultGoroutineGroupingMode(runtimepb.RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_STACK),
	).Collect(&runtimepb.GetRuntimeDiagnosticsRequest{})

	config := diagnostics.GetConfig()
	if config.GetEffectiveGoroutineGroupingMode() != runtimepb.RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_STACK {
		t.Fatalf("effective grouping = %s, want stack", config.GetEffectiveGoroutineGroupingMode())
	}
	allowed := config.GetAllowedGoroutineGroupingModes()
	if len(allowed) != 1 || allowed[0] != runtimepb.RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_STACK {
		t.Fatalf("allowed grouping modes = %v, want stack only", allowed)
	}
}

func TestCollectorFallsBackWhenRequestedGroupingModeIsNotAllowed(t *testing.T) {
	diagnostics := NewCollector(
		WithProcessEnabled(false),
		WithGoRuntimeEnabled(false),
		WithThreadsEnabled(false),
		WithChildProcessesEnabled(false),
		WithAllowedGoroutineGroupingModes(runtimepb.RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_STACK),
		WithDefaultGoroutineGroupingMode(runtimepb.RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_STACK),
	).Collect(&runtimepb.GetRuntimeDiagnosticsRequest{
		GoroutineGroupingMode: runtimepb.RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_NONE,
	})

	if got := diagnostics.GetConfig().GetEffectiveGoroutineGroupingMode(); got != runtimepb.RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_STACK {
		t.Fatalf("effective grouping = %s, want default stack fallback", got)
	}
}

func testProcStatLine(pid int, name string, state string, ppid int, utime uint64, stime uint64, threads int, starttime uint64) string {
	fields := make([]string, 20)
	for i := range fields {
		fields[i] = "0"
	}
	fields[0] = state
	fields[1] = strconv.Itoa(ppid)
	fields[11] = strconv.FormatUint(utime, 10)
	fields[12] = strconv.FormatUint(stime, 10)
	fields[17] = strconv.Itoa(threads)
	fields[19] = strconv.FormatUint(starttime, 10)
	return strconv.Itoa(pid) + " (" + name + ") " + strings.Join(fields, " ") + "\n"
}

func TestCollectRuntimeGoroutineRowsTopFunctionGrouping(t *testing.T) {
	rows := groupRuntimeGoroutineEntries(NewCollector().parseRuntimeGoroutineEntries(sampleGoroutineDump), func(entry runtimeGoroutineEntry) string {
		return entry.state + "\x00" + entry.topFunction
	})
	if got := len(rows); got != 2 {
		t.Fatalf("row count = %d, want 2", got)
	}
	if rows[0].topFunction != "net/http.(*persistConn).roundTrip" || rows[0].count != 3 {
		t.Fatalf("top row = %+v, want roundTrip count 3", rows[0])
	}
	if rows[1].topFunction != "google.golang.org/grpc/internal/transport.(*loopyWriter).run" || rows[1].count != 1 {
		t.Fatalf("second row = %+v, want loopyWriter count 1", rows[1])
	}
}

func TestCollectRuntimeGoroutineRowsStackGrouping(t *testing.T) {
	rows := groupRuntimeGoroutineEntries(NewCollector().parseRuntimeGoroutineEntries(sampleGoroutineDump), func(entry runtimeGoroutineEntry) string {
		return entry.state + "\x00" + entry.canonicalStack
	})
	if got := len(rows); got != 3 {
		t.Fatalf("row count = %d, want 3", got)
	}
	if rows[0].topFunction != "net/http.(*persistConn).roundTrip" || rows[0].count != 2 {
		t.Fatalf("top row = %+v, want first stack count 2", rows[0])
	}
}

func TestCollectRuntimeGoroutineRowsNoGrouping(t *testing.T) {
	rows := collectRuntimeGoroutineRowsForEntries(NewCollector().parseRuntimeGoroutineEntries(sampleGoroutineDump), runtimepb.RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_NONE)
	if got := len(rows); got != 4 {
		t.Fatalf("row count = %d, want 4", got)
	}
	for _, row := range rows {
		if row.count != 1 {
			t.Fatalf("row count = %d, want 1 for no-grouping mode", row.count)
		}
	}
}

func TestFilterAndLimitRuntimeGoroutineRows(t *testing.T) {
	rows := collectRuntimeGoroutineRowsForEntries(NewCollector().parseRuntimeGoroutineEntries(sampleGoroutineDump), runtimepb.RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_TOP_FUNCTION)
	filtered, warning := filterAndLimitRuntimeGoroutineRows(rows, "grpc", 10)
	if len(filtered) != 1 || filtered[0].GetTopFunction() != "google.golang.org/grpc/internal/transport.(*loopyWriter).run" {
		t.Fatalf("filtered rows = %+v, want grpc-only row", filtered)
	}
	if warning != "" {
		t.Fatalf("warning = %q, want empty", warning)
	}

	filtered, warning = filterAndLimitRuntimeGoroutineRows(rows, "", 1)
	if len(filtered) != 1 {
		t.Fatalf("limited rows = %d, want 1", len(filtered))
	}
	if !strings.Contains(warning, "goroutine rows truncated") {
		t.Fatalf("warning = %q, want truncation warning", warning)
	}
}

func TestLimitRuntimeGoroutineGroupsHonorsExplicitLimit(t *testing.T) {
	rows := make([]runtimeGoroutineRow, 300)
	for i := range rows {
		rows[i] = newRuntimeGoroutineRow("select", "fn", 1, sampleGoroutineDump)
		rows[i].topFunction = rows[i].topFunction + string(rune('a'+(i%26)))
	}
	limited, warning := filterAndLimitRuntimeGoroutineRows(rows, "", 250)
	if got := len(limited); got != 250 {
		t.Fatalf("limited row count = %d, want 250", got)
	}
	if !strings.Contains(warning, "showing 250 matching rows") {
		t.Fatalf("warning = %q, want explicit 250-row truncation", warning)
	}

	full, warning := filterAndLimitRuntimeGoroutineRows(rows, "", 500)
	if got := len(full); got != 300 {
		t.Fatalf("full row count = %d, want 300", got)
	}
	if warning != "" {
		t.Fatalf("warning = %q, want empty when limit exceeds total", warning)
	}
}

func collectRuntimeGoroutineRowsForEntries(entries []runtimeGoroutineEntry, mode runtimepb.RuntimeGoroutineGroupingMode) []runtimeGoroutineRow {
	switch mode {
	case runtimepb.RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_NONE:
		rows := make([]runtimeGoroutineRow, 0, len(entries))
		for _, entry := range entries {
			rows = append(rows, newRuntimeGoroutineRow(entry.state, entry.topFunction, 1, entry.sampleStack))
		}
		return sortRuntimeGoroutineRows(rows)
	case runtimepb.RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_STACK:
		return groupRuntimeGoroutineEntries(entries, func(entry runtimeGoroutineEntry) string {
			return entry.state + "\x00" + entry.canonicalStack
		})
	default:
		return groupRuntimeGoroutineEntries(entries, func(entry runtimeGoroutineEntry) string {
			return entry.state + "\x00" + entry.topFunction
		})
	}
}
