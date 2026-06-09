package stamp

import (
	"strconv"
	"strings"
	"time"
)

var (
	BuildUser         = "<unknown>"
	GitBranch         = "<unknown>"
	GitSha            = "<unknown>"
	GitMasterDistance = "<unknown>"
	GitMasterSha      = "<unknown>"

	changedFiles   = "<unknown>"
	dirtyFiles     = "<unknown>"
	buildTimestamp = "<unknown>"
)

func IsClean() bool {
	return strings.TrimSpace(changedFiles) == ""
}

func IsOfficial() bool {
	return strings.TrimSpace(changedFiles) == "" && GitBranch == "master"
}

func BuildTimestamp() time.Time {
	ts, err := strconv.ParseInt(buildTimestamp, 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(ts, 0)
}

func BuildTimestampUnix() int64 {
	ts, err := strconv.ParseInt(buildTimestamp, 10, 64)
	if err != nil {
		return 0
	}
	return ts
}

func ChangedFiles() string {
	return changedFiles
}

func DirtyFiles() []string {
	return splitList(dirtyFiles)
}

func splitList(value string) []string {
	value = strings.TrimSpace(value)
	if value == "" || value == "<unknown>" {
		return nil
	}
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}
