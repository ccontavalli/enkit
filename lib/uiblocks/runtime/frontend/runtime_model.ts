import type { RuntimeDiagnosticsConfig } from "./runtime_client";
import { RuntimeGoroutineGroupingMode } from "./runtime_client";

export type RuntimeSectionVisibility = {
  process: boolean;
  goRuntime: boolean;
  goroutines: boolean;
  threads: boolean;
  children: boolean;
};

export type RuntimeGroupingOption = {
  label: string;
  value: string;
};

const fallbackGroupingModes = [
  RuntimeGoroutineGroupingMode.TOP_FUNCTION,
  RuntimeGoroutineGroupingMode.STACK,
  RuntimeGoroutineGroupingMode.NONE,
];

export function runtimeGroupingValue(mode: RuntimeGoroutineGroupingMode): string {
  switch (mode) {
    case RuntimeGoroutineGroupingMode.STACK:
      return "stack";
    case RuntimeGoroutineGroupingMode.NONE:
      return "none";
    default:
      return "top-function";
  }
}

export function runtimeGroupingMode(value: string): RuntimeGoroutineGroupingMode {
  switch (value) {
    case "stack":
      return RuntimeGoroutineGroupingMode.STACK;
    case "none":
      return RuntimeGoroutineGroupingMode.NONE;
    default:
      return RuntimeGoroutineGroupingMode.TOP_FUNCTION;
  }
}

export function runtimeGroupingLabel(mode: RuntimeGoroutineGroupingMode): string {
  switch (mode) {
    case RuntimeGoroutineGroupingMode.STACK:
      return "stack";
    case RuntimeGoroutineGroupingMode.NONE:
      return "none";
    default:
      return "top function";
  }
}

export function effectiveRuntimeGroupingMode(
  config: RuntimeDiagnosticsConfig | undefined,
  requested: RuntimeGoroutineGroupingMode,
): RuntimeGoroutineGroupingMode {
  if (requested !== RuntimeGoroutineGroupingMode.UNSPECIFIED) {
    return requested;
  }
  return config?.effectiveGoroutineGroupingMode ?? RuntimeGoroutineGroupingMode.TOP_FUNCTION;
}

function hasSection(config: RuntimeDiagnosticsConfig | undefined, enabled: keyof RuntimeDiagnosticsConfig, available: keyof RuntimeDiagnosticsConfig): boolean {
  if (config == null) {
    return true;
  }
  return Boolean(config[enabled]) && Boolean(config[available]);
}

export function runtimeSections(config: RuntimeDiagnosticsConfig | undefined): RuntimeSectionVisibility {
  return {
    process: hasSection(config, "processEnabled", "processAvailable"),
    goRuntime: hasSection(config, "goRuntimeEnabled", "goRuntimeAvailable"),
    goroutines: hasSection(config, "goroutinesEnabled", "goroutinesAvailable"),
    threads: hasSection(config, "threadsEnabled", "threadsAvailable"),
    children: hasSection(config, "childProcessesEnabled", "childProcessesAvailable"),
  };
}

export function allowedRuntimeGroupingOptions(config: RuntimeDiagnosticsConfig | undefined): RuntimeGroupingOption[] {
  const modes = config?.allowedGoroutineGroupingModes.length
    ? config.allowedGoroutineGroupingModes
    : fallbackGroupingModes;
  return modes.map((mode) => ({
    label: runtimeGroupingLabel(mode),
    value: runtimeGroupingValue(mode),
  }));
}

export function clampRuntimeLimit(value: number, max: number | undefined): number {
  if (!Number.isFinite(value) || value <= 0) {
    return 0;
  }
  if (max != null && max > 0 && value > max) {
    return max;
  }
  return value;
}

export function firstRuntimeDetailTab(sections: RuntimeSectionVisibility): string {
  if (sections.goroutines) {
    return "goroutines";
  }
  if (sections.threads) {
    return "threads";
  }
  if (sections.children) {
    return "children";
  }
  return "";
}
