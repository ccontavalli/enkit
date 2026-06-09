package buildinfocli

import (
	"bytes"
	"strings"
	"testing"

	buildinfopb "github.com/ccontavalli/enkit/lib/uiblocks/buildinfo/proto"
)

func TestBuildinfoCommandRegistersFlags(t *testing.T) {
	cmd := NewCommand(&Flags{})
	if cmd.PersistentFlags().Lookup("server") == nil {
		t.Fatalf("buildinfo command did not register --server")
	}
}

func TestBuildinfoSubcommandUsesSharedFlags(t *testing.T) {
	cmd := NewSubcommand(&Flags{})
	if cmd.PersistentFlags().Lookup("server") != nil {
		t.Fatalf("buildinfo subcommand unexpectedly registered --server")
	}
	found, _, err := cmd.Find([]string{"status"})
	if err != nil {
		t.Fatalf("Find(status) error = %v", err)
	}
	if found.Name() != "status" {
		t.Fatalf("Find(status) = %q, want status", found.Name())
	}
}

func TestPrintStatusIncludesDirtyFiles(t *testing.T) {
	var out bytes.Buffer
	printStatus(&out, &buildinfopb.BuildInfo{
		GitCommit:  "abc123",
		GitBranch:  "main",
		DirtyFiles: []string{"server/main.go"},
	})
	got := out.String()
	if !strings.Contains(got, "git_commit: abc123") || !strings.Contains(got, "server/main.go") {
		t.Fatalf("printStatus() output = %q, want commit and dirty files", got)
	}
}
