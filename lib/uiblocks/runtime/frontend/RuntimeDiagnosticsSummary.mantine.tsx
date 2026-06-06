import * as React from "react";
import {
  Card,
  SimpleGrid,
  Stack,
  Text,
} from "@mantine/core";
import type { RuntimeDiagnosticsResponse } from "./runtime_client";
import type { RuntimeSectionVisibility } from "./runtime_model";
import {
  formatBytes,
  formatDurationSeconds,
  formatPercent,
  formatUnix,
  numberValue,
} from "./runtime_format";

function MetricTile(props: { label: string; value: React.ReactNode; detail?: React.ReactNode; tone?: string }) {
  return (
    <Card withBorder radius="lg">
      <Stack gap={4}>
        <Text size="xs" c="dimmed" tt="uppercase">{props.label}</Text>
        <Text fw={800} size="xl" {...(props.tone ? { c: props.tone } : {})}>
          {props.value}
        </Text>
        {props.detail ? <Text size="sm" c="dimmed">{props.detail}</Text> : null}
      </Stack>
    </Card>
  );
}

export function RuntimeSummaryCards(props: {
  diagnostics: RuntimeDiagnosticsResponse | null;
  sections: RuntimeSectionVisibility;
}) {
  const data = props.diagnostics?.data;
  const goRuntime = data?.goRuntime;
  const process = data?.process;
  const collectedThreadCount = data?.threads.length ?? 0;
  const processThreadCount = numberValue(process?.threadCount);
  const displayedThreadCount = processThreadCount > 0 ? processThreadCount : collectedThreadCount;
  return (
    <SimpleGrid cols={{ base: 1, sm: 2, lg: 4 }}>
      {props.sections.process ? (
        <MetricTile
          label="Recent CPU"
          value={formatPercent(process?.recentCpuPercent)}
          detail={`avg ${formatPercent(process?.averageCpuPercent)} · ${numberValue(process?.threadCount)} threads`}
          {...((process?.recentCpuPercent || 0) > 300 ? { tone: "red" } : {})}
        />
      ) : null}
      {props.sections.goRuntime ? (
        <MetricTile
          label="Goroutines"
          value={numberValue(goRuntime?.goroutines)}
          detail={`${numberValue(goRuntime?.gomaxprocs)} GOMAXPROCS · ${numberValue(goRuntime?.numCpu)} CPUs`}
        />
      ) : null}
      {props.sections.process || props.sections.goRuntime ? (
        <MetricTile
          label="Resident memory"
          value={formatBytes(process?.rssBytes ?? goRuntime?.heapAllocBytes)}
          detail={`Go heap ${formatBytes(goRuntime?.heapAllocBytes)} · sys ${formatBytes(goRuntime?.sysBytes)}`}
        />
      ) : null}
      {props.sections.process ? (
        <MetricTile
          label="File descriptors"
          value={numberValue(process?.openFdCount)}
          detail={`PID ${numberValue(process?.pid)} · uptime ${formatDurationSeconds(process?.uptimeSeconds)}`}
        />
      ) : null}
      {props.sections.goRuntime ? (
        <MetricTile
          label="Heap objects"
          value={numberValue(goRuntime?.heapObjects).toLocaleString()}
          detail={`alloc ${formatBytes(goRuntime?.allocBytes)} · total ${formatBytes(goRuntime?.totalAllocBytes)}`}
        />
      ) : null}
      {props.sections.goRuntime ? (
        <MetricTile
          label="Garbage collector"
          value={numberValue(goRuntime?.gcCount)}
          detail={`last GC ${formatUnix(goRuntime?.lastGcUnix)}`}
        />
      ) : null}
      {props.sections.threads ? (
        <MetricTile
          label="OS threads"
          value={displayedThreadCount}
          detail={`${collectedThreadCount} collected`}
        />
      ) : null}
      {props.sections.children ? (
        <MetricTile
          label="Children"
          value={data?.childProcesses.length ?? 0}
          detail={`${numberValue(goRuntime?.cgoCalls)} cgo calls`}
        />
      ) : null}
    </SimpleGrid>
  );
}
