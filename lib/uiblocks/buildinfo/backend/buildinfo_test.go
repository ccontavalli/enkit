package buildinfobackend

import (
	"context"
	"testing"

	buildinfopb "github.com/ccontavalli/enkit/lib/uiblocks/buildinfo/proto"
)

func TestFromStampValues(t *testing.T) {
	info := fromStampValues(stampValues{
		gitCommit:          "abc123",
		gitBranch:          "main",
		dirtyFiles:         []string{"server/main.go", "new file.go"},
		builder:            "builder@example.com",
		gitBaseSHA:         "def456",
		gitBaseDistance:    "3",
		buildTimestampUnix: 1234,
	})

	if got, want := info.GetDirtyFiles(), []string{"server/main.go", "new file.go"}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("DirtyFiles = %#v, want %#v", got, want)
	}
	if info.GetGitBaseDistance() != 3 {
		t.Fatalf("GitBaseDistance = %d, want 3", info.GetGitBaseDistance())
	}
	if info.GetBuildTimestampUnix() != 1234 {
		t.Fatalf("BuildTimestampUnix = %d, want 1234", info.GetBuildTimestampUnix())
	}
}

func TestFromStampValuesTreatsUnknownAsEmpty(t *testing.T) {
	info := fromStampValues(stampValues{
		gitCommit:       "<unknown>",
		gitBaseDistance: "not-a-number",
	})
	if info.GetGitCommit() != "" || len(info.GetDirtyFiles()) != 0 || info.GetGitBaseDistance() != 0 {
		t.Fatalf("fromStampValues() = %#v, want empty clean info", info)
	}
}

func TestServerReturnsBuildInfo(t *testing.T) {
	server := &Server{build: &buildinfopb.BuildInfo{GitCommit: "abc123", GitBranch: "main"}}
	resp, err := server.GetBuildInfo(context.Background(), &buildinfopb.GetBuildInfoRequest{})
	if err != nil {
		t.Fatalf("GetBuildInfo() error = %v", err)
	}
	if resp.GetGitCommit() != "abc123" || resp.GetGitBranch() != "main" {
		t.Fatalf("GetBuildInfo() = %#v, want commit and branch", resp)
	}
}
