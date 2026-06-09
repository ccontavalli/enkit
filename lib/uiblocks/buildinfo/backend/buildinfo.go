package buildinfobackend

import (
	"strconv"
	"strings"

	"github.com/ccontavalli/enkit/lib/stamp"
	buildinfopb "github.com/ccontavalli/enkit/lib/uiblocks/buildinfo/proto"
)

type stampValues struct {
	gitCommit          string
	gitBranch          string
	dirtyFiles         []string
	builder            string
	gitBaseSHA         string
	gitBaseDistance    string
	buildTimestampUnix int64
}

func Current() *buildinfopb.BuildInfo {
	return fromStampValues(stampValues{
		gitCommit:          stamp.GitSha,
		gitBranch:          stamp.GitBranch,
		dirtyFiles:         stamp.DirtyFiles(),
		builder:            stamp.BuildUser,
		gitBaseSHA:         stamp.GitMasterSha,
		gitBaseDistance:    stamp.GitMasterDistance,
		buildTimestampUnix: stamp.BuildTimestampUnix(),
	})
}

func fromStampValues(values stampValues) *buildinfopb.BuildInfo {
	return &buildinfopb.BuildInfo{
		GitCommit:          cleanUnknown(values.gitCommit),
		GitBranch:          cleanUnknown(values.gitBranch),
		DirtyFiles:         append([]string{}, values.dirtyFiles...),
		Builder:            cleanUnknown(values.builder),
		GitBaseSha:         cleanUnknown(values.gitBaseSHA),
		GitBaseDistance:    parseInt32(values.gitBaseDistance),
		BuildTimestampUnix: values.buildTimestampUnix,
	}
}

func cleanUnknown(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || value == "<unknown>" {
		return ""
	}
	return value
}

func parseInt32(value string) int32 {
	value = cleanUnknown(value)
	if value == "" {
		return 0
	}
	parsed, err := strconv.ParseInt(value, 10, 32)
	if err != nil {
		return 0
	}
	return int32(parsed)
}
