import * as React from "react";
import {
  Alert,
  Badge,
  Button,
  Group,
  Paper,
  Stack,
  Tabs,
  Text,
  Title,
} from "@mantine/core";
import type {
  RuntimeDiagnosticsRequestOptions,
  RuntimeDiagnosticsResponse,
} from "./runtime_client";
import { RuntimeGoroutineControls } from "./RuntimeDiagnosticsControls.mantine";
import { RuntimeSummaryCards } from "./RuntimeDiagnosticsSummary.mantine";
import {
  RuntimeChildrenTable,
  RuntimeGoroutineTable,
  RuntimeThreadsTable,
} from "./RuntimeDiagnosticsTables.mantine";
import {
  effectiveRuntimeGroupingMode,
  firstRuntimeDetailTab,
  runtimeGroupingLabel,
  runtimeSections,
} from "./runtime_model";
import { formatUnix } from "./runtime_format";

export type RuntimeDiagnosticsPanelProps = {
  diagnostics: RuntimeDiagnosticsResponse | null;
  loading: boolean;
  error: string;
  request: RuntimeDiagnosticsRequestOptions;
  onChangeRequest: (request: RuntimeDiagnosticsRequestOptions) => void;
  onRefresh: (request: RuntimeDiagnosticsRequestOptions) => void;
};

export function RuntimeDiagnosticsPanel(props: RuntimeDiagnosticsPanelProps) {
  const diagnostics = props.diagnostics;
  const config = diagnostics?.config;
  const data = diagnostics?.data;
  const sections = runtimeSections(config);
  const defaultTab = firstRuntimeDetailTab(sections);
  const availableTabs = [
    sections.goroutines ? "goroutines" : "",
    sections.threads ? "threads" : "",
    sections.children ? "children" : "",
  ].filter((value) => value !== "");
  const [activeTab, setActiveTab] = React.useState<string | null>(null);
  const selectedTab = activeTab != null && availableTabs.includes(activeTab)
    ? activeTab
    : defaultTab || null;
  React.useEffect(() => {
    if (activeTab != null && !availableTabs.includes(activeTab)) {
      setActiveTab(defaultTab || null);
    }
  }, [activeTab, defaultTab, sections.goroutines, sections.threads, sections.children]);
  return (
    <Stack gap="lg">
      <Paper p="lg" radius="xl" shadow="sm" withBorder>
        <Stack gap="md">
          <Group justify="space-between" align="flex-start">
            <Stack gap={2}>
              <Title order={3}>Go process runtime</Title>
              <Text c="dimmed">
                Collected {formatUnix(data?.collectedAtUnix)}.
              </Text>
            </Stack>
            <Button variant="light" onClick={() => props.onRefresh(props.request)} loading={props.loading}>
              Refresh runtime
            </Button>
          </Group>
          {sections.goroutines ? (
            <RuntimeGoroutineControls
              config={config}
              request={props.request}
              onChangeRequest={props.onChangeRequest}
            />
          ) : null}
        </Stack>
      </Paper>

      {props.error ? <Alert color="red" title="Runtime request failed">{props.error}</Alert> : null}
      {(diagnostics?.warnings ?? []).length > 0 ? (
        <Alert color="yellow" title="Runtime warnings">
          <Stack gap={4}>
            {(diagnostics?.warnings ?? []).map((warning) => (
              <Text key={warning} size="sm">{warning}</Text>
            ))}
          </Stack>
        </Alert>
      ) : null}

      <RuntimeSummaryCards diagnostics={diagnostics} sections={sections} />

      {defaultTab !== "" ? (
        <Tabs value={selectedTab} onChange={setActiveTab} keepMounted={false}>
          <Tabs.List>
            {sections.goroutines ? <Tabs.Tab value="goroutines">Goroutines</Tabs.Tab> : null}
            {sections.threads ? <Tabs.Tab value="threads">Threads</Tabs.Tab> : null}
            {sections.children ? <Tabs.Tab value="children">Child processes</Tabs.Tab> : null}
          </Tabs.List>

          {sections.goroutines ? (
            <Tabs.Panel value="goroutines" pt="md">
              <Paper p="lg" radius="xl" shadow="sm" withBorder>
                <Stack>
                  <Group justify="space-between">
                    <Title order={4}>Goroutine rows</Title>
                    <Badge color="teal" variant="light">
                      {data?.goroutineGroups.length ?? 0} rows · grouped by {runtimeGroupingLabel(effectiveRuntimeGroupingMode(config, props.request.goroutineGroupingMode))}
                    </Badge>
                  </Group>
                  <RuntimeGoroutineTable groups={data?.goroutineGroups ?? []} />
                </Stack>
              </Paper>
            </Tabs.Panel>
          ) : null}

          {sections.threads ? (
            <Tabs.Panel value="threads" pt="md">
              <Paper p="lg" radius="xl" shadow="sm" withBorder>
                <Stack>
                  <Group justify="space-between">
                    <Title order={4}>OS threads</Title>
                    <Badge color="gray" variant="light">{data?.threads.length ?? 0} shown</Badge>
                  </Group>
                  <RuntimeThreadsTable threads={data?.threads ?? []} />
                </Stack>
              </Paper>
            </Tabs.Panel>
          ) : null}

          {sections.children ? (
            <Tabs.Panel value="children" pt="md">
              <Paper p="lg" radius="xl" shadow="sm" withBorder>
                <Stack>
                  <Group justify="space-between">
                    <Title order={4}>Child processes</Title>
                    <Badge color="gray" variant="light">{data?.childProcesses.length ?? 0}</Badge>
                  </Group>
                  <RuntimeChildrenTable children={data?.childProcesses ?? []} />
                </Stack>
              </Paper>
            </Tabs.Panel>
          ) : null}
        </Tabs>
      ) : (
        <Alert color="gray" title="No detailed runtime sections enabled">
          The runtime diagnostics backend did not enable goroutine, thread, or child process collection.
        </Alert>
      )}
    </Stack>
  );
}
