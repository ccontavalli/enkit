package runtimepb

import "strings"

var defaultGoroutineGroupingModes = []RuntimeGoroutineGroupingMode{
	RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_TOP_FUNCTION,
	RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_STACK,
	RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_NONE,
}

func DefaultGoroutineGroupingMode() RuntimeGoroutineGroupingMode {
	return RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_TOP_FUNCTION
}

func DefaultGoroutineGroupingModes() []RuntimeGoroutineGroupingMode {
	return append([]RuntimeGoroutineGroupingMode{}, defaultGoroutineGroupingModes...)
}

func IsKnownGoroutineGroupingMode(mode RuntimeGoroutineGroupingMode) bool {
	switch mode {
	case RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_TOP_FUNCTION,
		RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_STACK,
		RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_NONE:
		return true
	default:
		return false
	}
}

func ParseGoroutineGroupingMode(value string) (RuntimeGoroutineGroupingMode, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "top-function", "top_function", "function":
		return RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_TOP_FUNCTION, true
	case "stack":
		return RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_STACK, true
	case "none", "raw":
		return RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_NONE, true
	default:
		return RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_UNSPECIFIED, false
	}
}

func GoroutineGroupingModeLabel(mode RuntimeGoroutineGroupingMode) string {
	switch mode {
	case RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_STACK:
		return "stack"
	case RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_NONE:
		return "none"
	default:
		return "top-function"
	}
}
