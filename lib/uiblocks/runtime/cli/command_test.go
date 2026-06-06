package runtimecli

import (
	"bytes"
	"strings"
	"testing"

	runtimepb "github.com/ccontavalli/enkit/lib/uiblocks/runtime/proto"
)

func TestParseCookie(t *testing.T) {
	cookie, err := ParseCookie("session=abc=123")
	if err != nil {
		t.Fatalf("ParseCookie() error = %v", err)
	}
	if cookie.Name != "session" || cookie.Value != "abc=123" {
		t.Fatalf("cookie = %#v, want session=abc=123", cookie)
	}
}

func TestParseCookieRejectsMissingName(t *testing.T) {
	if _, err := ParseCookie("=abc"); err == nil {
		t.Fatalf("ParseCookie() error = nil, want error")
	}
}

func TestDiagnosticsCommandRegistersFlags(t *testing.T) {
	cmd := NewDiagnosticsCommand(&Flags{})
	if cmd.PersistentFlags().Lookup("server") == nil {
		t.Fatalf("diagnostics command did not register --server")
	}
}

func TestDiagnosticsSubcommandUsesSharedFlags(t *testing.T) {
	cmd := NewDiagnosticsSubcommand(&Flags{})
	if cmd.PersistentFlags().Lookup("server") != nil {
		t.Fatalf("diagnostics subcommand unexpectedly registered --server")
	}
	found, _, err := cmd.Find([]string{"status"})
	if err != nil {
		t.Fatalf("Find(status) error = %v", err)
	}
	if found.Name() != "status" {
		t.Fatalf("Find(status) = %q, want status", found.Name())
	}
}

func TestParseGroupingModeRejectsInvalidValue(t *testing.T) {
	if _, err := parseGroupingMode("bogus"); err == nil {
		t.Fatalf("parseGroupingMode() error = nil, want error")
	}
}

func TestDefaultRuntimeDiagnosticsRequestLeavesGroupingUnspecified(t *testing.T) {
	if got := defaultRuntimeDiagnosticsRequest().GetGoroutineGroupingMode(); got != runtimepb.RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_UNSPECIFIED {
		t.Fatalf("default grouping = %s, want unspecified", got)
	}
}

func TestGoroutinesCommandDoesNotDefaultGroupingFlag(t *testing.T) {
	cmd := NewGoroutinesCommand(&Flags{})
	flag := cmd.Flags().Lookup("grouping")
	if flag == nil {
		t.Fatalf("goroutines command did not register --grouping")
	}
	if flag.DefValue != "" {
		t.Fatalf("--grouping default = %q, want empty", flag.DefValue)
	}
}

func TestPrintWarnings(t *testing.T) {
	var out bytes.Buffer
	printWarnings(&out, []string{"first warning", "second warning"})
	got := out.String()
	if !strings.Contains(got, "warning: first warning") || !strings.Contains(got, "warning: second warning") {
		t.Fatalf("printWarnings() output = %q, want both warnings", got)
	}
}

func TestPrintStatusIncludesWarnings(t *testing.T) {
	var out bytes.Buffer
	printStatus(&out, &runtimepb.RuntimeDiagnosticsResponse{
		Data: &runtimepb.RuntimeDiagnosticsData{
			Process:   &runtimepb.RuntimeProcessDiagnostics{Pid: 1, ThreadCount: 2},
			GoRuntime: &runtimepb.RuntimeGoDiagnostics{Goroutines: 3, Gomaxprocs: 4},
		},
		Warnings: []string{"truncated"},
	})
	if !strings.Contains(out.String(), "warning: truncated") {
		t.Fatalf("printStatus() output = %q, want warning line", out.String())
	}
}

func TestPrintChildren(t *testing.T) {
	var out bytes.Buffer
	printChildren(&out, []*runtimepb.RuntimeChildProcess{{Pid: 7, Name: "worker", State: "S", CpuSeconds: 1.5, Command: "worker --run"}})
	if !strings.Contains(out.String(), "worker --run") {
		t.Fatalf("printChildren() output = %q, want command", out.String())
	}
}
