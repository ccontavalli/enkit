import {
  Group,
  SegmentedControl,
  TextInput,
} from "@mantine/core";
import type {
  RuntimeDiagnosticsConfig,
  RuntimeDiagnosticsRequestOptions,
} from "./runtime_client";
import {
  allowedRuntimeGroupingOptions,
  clampRuntimeLimit,
  effectiveRuntimeGroupingMode,
  runtimeGroupingMode,
  runtimeGroupingValue,
} from "./runtime_model";

export function RuntimeGoroutineControls(props: {
  config: RuntimeDiagnosticsConfig | undefined;
  request: RuntimeDiagnosticsRequestOptions;
  onChangeRequest: (request: RuntimeDiagnosticsRequestOptions) => void;
}) {
  const displayedLimit = props.request.goroutineGroupLimit > 0
    ? props.request.goroutineGroupLimit
    : props.config?.effectiveGoroutineGroupLimit ?? "";
  const displayedGroupingMode = effectiveRuntimeGroupingMode(props.config, props.request.goroutineGroupingMode);
  return (
    <Group align="flex-end" grow>
      <SegmentedControl
        fullWidth
        value={runtimeGroupingValue(displayedGroupingMode)}
        onChange={(value) => props.onChangeRequest({
          ...props.request,
          goroutineGroupingMode: runtimeGroupingMode(value),
        })}
        data={allowedRuntimeGroupingOptions(props.config)}
      />
      <TextInput
        label="Filter rows"
        placeholder="substring"
        value={props.request.goroutineRowFilter}
        onChange={(event) => props.onChangeRequest({
          ...props.request,
          goroutineRowFilter: event.currentTarget.value,
        })}
      />
      <TextInput
        label="Row limit"
        type="number"
        inputMode="numeric"
        min={1}
        max={props.config?.maxGoroutineGroupLimit || undefined}
        value={String(displayedLimit)}
        onChange={(event) => {
          const parsed = Number.parseInt(event.currentTarget.value, 10);
          props.onChangeRequest({
            ...props.request,
            goroutineGroupLimit: clampRuntimeLimit(parsed, props.config?.maxGoroutineGroupLimit),
          });
        }}
      />
    </Group>
  );
}
