import * as React from "react";
import { createRoot } from "react-dom/client";
import {
  Alert,
  Badge,
  Box,
  Button,
  Card,
  Code,
  Container,
  Divider,
  Group,
  MantineProvider,
  Paper,
  ScrollArea,
  SegmentedControl,
  SimpleGrid,
  Stack,
  Table,
  Tabs,
  Text,
  Textarea,
  Title,
  createTheme,
} from "@mantine/core";
import "@mantine/core/styles.css";
import { ConnectError, createPromiseClient } from "@connectrpc/connect";
import {
  createRuntimeDiagnosticsClient,
  defaultRuntimeDiagnosticsRequest,
  type RuntimeDiagnosticsRequestOptions,
  type RuntimeDiagnosticsResponse,
} from "lib/uiblocks/runtime/frontend/runtime_client";
import { formatUnix } from "lib/uiblocks/runtime/frontend/runtime_format";
import { RuntimeDiagnosticsPanel } from "lib/uiblocks/runtime/frontend/RuntimeDiagnosticsPanel.mantine";
import { createBrowserTransport } from "lib/uiblocks/frontend/browser_transport";
import { EnproxyControl } from "proxy/enproxy/proto/control_connect";
import type { GetActiveConfigResponse, ListenerPlan } from "proxy/enproxy/proto/control_pb";
import {
  ConfigEditor,
  countConfigDraftRoutes,
  parseConfigDraft,
  stringifyConfigDraft,
  type ConfigDraft,
} from "./config_editor";

type Bootstrap = {
  basePath?: string;
  grpcBasePath?: string;
};

declare global {
  interface Window {
    __ENPROXY_CONTROL__?: Bootstrap;
  }
}

type LoadState = {
  activeConfig: GetActiveConfigResponse | null;
  runtime: RuntimeDiagnosticsResponse | null;
  configText: string;
  draftConfig: ConfigDraft | null;
  draftError: string;
  draftValidated: boolean;
  effectiveConfigText: string;
  effectiveConfig: ConfigDraft | null;
  effectiveError: string;
  effectiveFormat: TextConfigFormat;
  warnings: readonly string[];
  listenerPlan: ListenerPlan | null;
  error: string;
  runtimeError: string;
  validating: boolean;
  validationMessage: string;
};

type TextConfigFormat = "yaml" | "json" | "toml";
type ConfigView = "graphical" | TextConfigFormat;
type ConfigMode = "draft" | "effective";
type ConfigDraftParse = ReturnType<typeof parseConfigDraft>;
type EffectiveConfigLoad = {
  response: GetActiveConfigResponse;
  draft: ConfigDraftParse;
  effective: ConfigDraftParse;
};

const bootstrap = window.__ENPROXY_CONTROL__ ?? {};
const client = createPromiseClient(
  EnproxyControl,
  createBrowserTransport(bootstrap.grpcBasePath ?? "./grpc"),
);
const runtimeClient = createRuntimeDiagnosticsClient(
  createBrowserTransport(bootstrap.grpcBasePath ?? "./grpc"),
);

const theme = createTheme({
  components: {
    InputWrapper: {
      defaultProps: {
        inputWrapperOrder: ["label", "input", "description", "error"],
      },
    },
  },
  fontFamily: "Verdana, Geneva, sans-serif",
  headings: { fontFamily: "Georgia, Times, serif" },
  primaryColor: "teal",
});

function errorMessage(error: unknown): string {
  if (error instanceof ConnectError) {
    return error.rawMessage;
  }
  if (error instanceof Error) {
    return error.message;
  }
  return String(error);
}

function ActiveConfigCards({
  activeConfig,
  routeCount,
}: {
  activeConfig: GetActiveConfigResponse | null;
  routeCount: number;
}) {
  const configStore = activeConfig?.configStore.trim() ?? "";
  return (
    <SimpleGrid cols={{ base: 1, sm: 2, md: 4 }}>
      <Card withBorder radius="lg">
        <Text size="xs" c="dimmed" tt="uppercase">Generation</Text>
        <Title order={2}>{String(activeConfig?.appliedGeneration ?? 0)}</Title>
      </Card>
      <Card withBorder radius="lg">
        <Text size="xs" c="dimmed" tt="uppercase">Applied</Text>
        <Text fw={700}>{formatUnix(activeConfig?.appliedAtUnixSeconds, "not applied")}</Text>
      </Card>
      <Card withBorder radius="lg">
        <Text size="xs" c="dimmed" tt="uppercase">Routes</Text>
        <Title order={2}>{routeCount}</Title>
      </Card>
      <Card withBorder radius="lg">
        <Text size="xs" c="dimmed" tt="uppercase">Config Store</Text>
        <Badge color={configStore !== "" ? "teal" : "gray"} variant="light">
          {configStore === "" ? "not configured" : configStore}
        </Badge>
      </Card>
    </SimpleGrid>
  );
}

function Warnings({ warnings }: { warnings: readonly string[] }) {
  if (warnings.length === 0) {
    return null;
  }
  return (
    <Alert color="yellow" title="Configuration warnings">
      <Stack gap={4}>
        {warnings.map((warning) => (
          <Text key={warning} size="sm">{warning}</Text>
        ))}
      </Stack>
    </Alert>
  );
}

function listenerActionColor(action: string): string {
  switch (action) {
    case "keep":
      return "gray";
    case "reload":
      return "teal";
    case "open":
      return "blue";
    case "close":
      return "orange";
    default:
      return "gray";
  }
}

function listenerActionFallback(action: string): string {
  switch (action) {
    case "keep":
      return "No listener socket change.";
    case "reload":
      return "Normally hitless; the existing socket is reused.";
    case "open":
      return "A new listener will be opened during apply.";
    case "close":
      return "The existing listener will be closed and drained.";
    default:
      return "Listener impact will be handled during apply.";
  }
}

function muxList(muxes: readonly string[] | undefined): string {
  return muxes == null || muxes.length === 0 ? "default" : muxes.join(", ");
}

function ListenerPlanPreview({ plan }: { plan: ListenerPlan | null }) {
  const entries = plan?.entries ?? [];
  if (entries.length === 0) {
    return null;
  }
  return (
    <Paper p="lg" radius="lg" withBorder>
      <Stack gap="sm">
        <Group justify="space-between" align="flex-start">
          <Stack gap={2}>
            <Title order={4}>Listener preview</Title>
            <Text c="dimmed" size="sm">Best-effort reload impact; apply can still fail if the OS rejects a bind.</Text>
          </Stack>
        </Group>
        <Table.ScrollContainer minWidth={820}>
          <Table verticalSpacing="sm">
            <Table.Thead>
              <Table.Tr>
                <Table.Th>Action</Table.Th>
                <Table.Th>Listener</Table.Th>
                <Table.Th>Bind</Table.Th>
                <Table.Th>Muxes</Table.Th>
                <Table.Th>Impact</Table.Th>
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {entries.map((entry, index) => {
                const current = entry.current;
                const desired = entry.desired;
                const action = entry.changeOperation;
                const name = desired?.name || current?.name || "unnamed";
                const bind = desired?.bindConfig || current?.bindConfig || desired?.key || current?.key || "";
                const muxes = desired?.muxes?.length ? desired.muxes : current?.muxes;
                return (
                  <Table.Tr key={`${String(index)}:${action}:${current?.key ?? ""}:${desired?.key ?? ""}`}>
                    <Table.Td><Badge color={listenerActionColor(action)} variant="light">{action}</Badge></Table.Td>
                    <Table.Td>
                      <Stack gap={2}>
                        <Text fw={600}>{name}</Text>
                        {current?.name && desired?.name && current.name !== desired.name ? (
                          <Text size="xs" c="dimmed">from {current.name}</Text>
                        ) : null}
                      </Stack>
                    </Table.Td>
                    <Table.Td><Code>{bind}</Code></Table.Td>
                    <Table.Td><Code>{muxList(muxes)}</Code></Table.Td>
                    <Table.Td>{entry.message || listenerActionFallback(action)}</Table.Td>
                  </Table.Tr>
                );
              })}
            </Table.Tbody>
          </Table>
        </Table.ScrollContainer>
      </Stack>
    </Paper>
  );
}

function ListenerErrors({ activeConfig }: { activeConfig: GetActiveConfigResponse | null }) {
  const errors = activeConfig?.listenerErrors ?? [];
  if (errors.length === 0) {
    return null;
  }
  return (
    <Alert color="red" title="Listener errors">
      <Stack gap={6}>
        {errors.map((error, index) => (
          <Text key={`${String(index)}:${error.listener?.key ?? ""}:${error.operation}`} size="sm">
            {error.message || `${error.listener?.name || "listener"} ${error.operation || "failed"}`}
          </Text>
        ))}
      </Stack>
    </Alert>
  );
}

function ListenerRuntimeStatus({ activeConfig }: { activeConfig: GetActiveConfigResponse | null }) {
  const statuses = activeConfig?.listenerStatus ?? [];
  if (statuses.length === 0) {
    return null;
  }
  return (
    <Paper p="lg" radius="lg" withBorder>
      <Stack gap="sm">
        <Title order={4}>Listener runtime</Title>
        <Table.ScrollContainer minWidth={900}>
          <Table verticalSpacing="sm">
            <Table.Thead>
              <Table.Tr>
                <Table.Th>Name</Table.Th>
                <Table.Th>Configured bind</Table.Th>
                <Table.Th>Bound address</Table.Th>
                <Table.Th>Muxes</Table.Th>
                <Table.Th>TLS</Table.Th>
                <Table.Th>Redirect</Table.Th>
                <Table.Th>Status</Table.Th>
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {statuses.map((status) => {
                const current = status.current;
                return (
                  <Table.Tr key={`${current?.name ?? ""}:${current?.key ?? ""}`}>
                    <Table.Td>{current?.name}</Table.Td>
                    <Table.Td><Code>{current?.bindConfig}</Code></Table.Td>
                    <Table.Td><Code>{current?.bindAssigned || "not bound"}</Code></Table.Td>
                    <Table.Td><Code>{muxList(current?.muxes)}</Code></Table.Td>
                    <Table.Td><Badge variant="light">{status.tlsMode || "disabled"}</Badge></Table.Td>
                    <Table.Td><Badge color={status.redirectMode === "disabled" ? "gray" : "teal"} variant="light">{status.redirectMode || "disabled"}</Badge></Table.Td>
                    <Table.Td>{status.message}</Table.Td>
                  </Table.Tr>
                );
              })}
            </Table.Tbody>
          </Table>
        </Table.ScrollContainer>
      </Stack>
    </Paper>
  );
}

function App() {
  const [view, setView] = React.useState<ConfigView>("graphical");
  const [configMode, setConfigMode] = React.useState<ConfigMode>("draft");
  const [textFormat, setTextFormat] = React.useState<TextConfigFormat>("yaml");
  const [loading, setLoading] = React.useState(true);
  const [runtimeLoading, setRuntimeLoading] = React.useState(true);
  const [reloading, setReloading] = React.useState(false);
  const [applying, setApplying] = React.useState(false);
  const [saving, setSaving] = React.useState(false);
  const [runtimeRequest, setRuntimeRequest] = React.useState<RuntimeDiagnosticsRequestOptions>(defaultRuntimeDiagnosticsRequest());
  const [state, setState] = React.useState<LoadState>({
    activeConfig: null,
    runtime: null,
    configText: "",
    draftConfig: null,
    draftError: "",
    draftValidated: false,
    effectiveConfigText: "",
    effectiveConfig: null,
    effectiveError: "",
    effectiveFormat: "yaml",
    warnings: [],
    listenerPlan: null,
    error: "",
    runtimeError: "",
    validating: false,
    validationMessage: "",
  });
  const configTextRef = React.useRef(state.configText);

  React.useEffect(() => {
    configTextRef.current = state.configText;
  }, [state.configText]);

  function effectiveConfigLoad(response: GetActiveConfigResponse): EffectiveConfigLoad {
    return {
      response,
      draft: parseConfigDraft(response.jsonConfigText || response.configText),
      effective: parseConfigDraft(response.effectiveJsonConfigText),
    };
  }

  async function readEffectiveConfig(nextFormat: TextConfigFormat): Promise<EffectiveConfigLoad> {
    return effectiveConfigLoad(await client.getActiveConfig({ format: nextFormat }));
  }

  function stateWithEffectiveConfig(
    current: LoadState,
    loaded: EffectiveConfigLoad,
    validationMessage: string,
  ): LoadState {
    return {
      activeConfig: loaded.response,
      runtime: current.runtime,
      configText: loaded.response.configText,
      draftConfig: loaded.draft.config,
      draftError: loaded.draft.error,
      draftValidated: loaded.draft.config != null,
      effectiveConfigText: loaded.response.effectiveConfigText,
      effectiveConfig: loaded.effective.config,
      effectiveError: loaded.effective.error,
      effectiveFormat: loaded.response.format as TextConfigFormat,
      warnings: loaded.response.warnings,
      listenerPlan: null,
      error: "",
      runtimeError: current.runtimeError,
      validating: false,
      validationMessage,
    };
  }

  function draftFromNormalizedJson(
    normalizedJsonConfigText: string,
    fallback: ConfigDraftParse,
  ): ConfigDraftParse {
    return normalizedJsonConfigText
      ? parseConfigDraft(normalizedJsonConfigText)
      : fallback;
  }

  async function load(nextFormat: TextConfigFormat = textFormat) {
    setLoading(true);
    try {
      const loaded = await readEffectiveConfig(nextFormat);
      setTextFormat(nextFormat);
      setConfigMode("draft");
      setState((current) => stateWithEffectiveConfig(current, loaded, ""));
    } catch (error) {
      setState((current) => ({ ...current, error: errorMessage(error) }));
    } finally {
      setLoading(false);
    }
  }

  async function loadRuntimeDiagnostics(request: RuntimeDiagnosticsRequestOptions = runtimeRequest) {
    setRuntimeLoading(true);
    try {
      const response = await runtimeClient.getRuntimeDiagnostics(request);
      setState((current) => ({
        ...current,
        runtime: response,
        runtimeError: "",
      }));
    } catch (error) {
      setState((current) => ({ ...current, runtimeError: errorMessage(error) }));
    } finally {
      setRuntimeLoading(false);
    }
  }

  async function reloadConfig() {
    setReloading(true);
    try {
      const response = await client.readAndApplyConfig({ format: textFormat });
      setConfigMode("draft");
      setState((current) => stateWithEffectiveConfig(
        current,
        effectiveConfigLoad(response),
        "Reloaded configuration from the configured store.",
      ));
    } catch (error) {
      setState((current) => ({ ...current, error: errorMessage(error) }));
    } finally {
      setReloading(false);
    }
  }

  async function validateConfig() {
    const requestedText = state.configText;
    setState((current) => ({ ...current, validating: true, validationMessage: "" }));
    try {
      const response = await client.validateConfig({
        format: textFormat,
        configText: requestedText,
        outputFormat: view === "graphical" ? textFormat : view,
      });
      const draft = response.valid && response.normalizedJsonConfigText
        ? parseConfigDraft(response.normalizedJsonConfigText)
        : { config: null, error: "" };
      const effective = response.valid && response.effectiveJsonConfigText
        ? parseConfigDraft(response.effectiveJsonConfigText)
        : { config: null, error: "" };
      if (!response.valid) {
        setConfigMode("draft");
      } else if (configTextRef.current === requestedText) {
        setConfigMode("effective");
      }
      setState((current) => {
        const stale = current.configText !== requestedText;
        return {
          ...current,
          validating: false,
          draftConfig: !stale && response.valid ? draft.config : current.draftConfig,
          draftError: !stale && response.valid ? draft.error : current.draftError,
          draftValidated: !stale && response.valid && draft.config != null,
          effectiveConfigText: !stale
            ? (response.valid ? response.effectiveConfigText : "")
            : current.effectiveConfigText,
          effectiveConfig: !stale
            ? (response.valid ? effective.config : null)
            : current.effectiveConfig,
          effectiveError: !stale
            ? (response.valid ? effective.error : "")
            : current.effectiveError,
          effectiveFormat: !stale && response.valid
            ? (view === "graphical" ? textFormat : view)
            : current.effectiveFormat,
          warnings: !stale && response.valid ? response.warnings : current.warnings,
          listenerPlan: !stale ? (response.valid ? response.listenerPlan ?? null : null) : current.listenerPlan,
          validationMessage: stale
            ? "Validation result ignored because the draft changed while validation was running."
            : response.valid ? "Config validates successfully." : `Invalid config: ${response.error}`,
        };
      });
    } catch (error) {
      setState((current) => ({
        ...current,
        validating: false,
        validationMessage: errorMessage(error),
      }));
    }
  }

  async function applyConfig() {
    setApplying(true);
    try {
      const response = await client.applyConfig({
        format: textFormat,
        configText: state.configText,
        outputFormat: textFormat,
      });
      setConfigMode("draft");
      setState((current) => stateWithEffectiveConfig(
        current,
        effectiveConfigLoad(response),
        "Applied draft to the running proxy.",
      ));
    } catch (error) {
      const message = errorMessage(error);
      setState((current) => ({ ...current, error: message }));
      try {
        const active = await client.getActiveConfig({ format: textFormat });
        setState((current) => ({
          ...current,
          activeConfig: active,
          warnings: active.warnings,
        }));
      } catch {
        // Keep the original apply error visible.
      }
    } finally {
      setApplying(false);
    }
  }

  async function saveConfig() {
    setSaving(true);
    try {
      const response = await client.validateAndWriteConfig({
        format: textFormat,
        configText: state.configText,
        outputFormat: textFormat,
      });
      if (!response.valid) {
        setConfigMode("draft");
        setState((current) => ({
          ...current,
          draftValidated: false,
          effectiveConfigText: "",
          effectiveConfig: null,
          effectiveError: "",
          listenerPlan: null,
          validationMessage: `Invalid config: ${response.error}`,
        }));
        return;
      }
      setState((current) => {
        const draft = draftFromNormalizedJson(response.normalizedJsonConfigText, {
          config: current.draftConfig,
          error: current.draftError,
        });
        const effective = response.effectiveJsonConfigText
          ? parseConfigDraft(response.effectiveJsonConfigText)
          : { config: null, error: "" };
        return {
          ...current,
          configText: response.normalizedConfigText || current.configText,
          draftConfig: draft.config,
          draftError: draft.error,
          draftValidated: true,
          effectiveConfigText: response.effectiveConfigText,
          effectiveConfig: effective.config,
          effectiveError: effective.error,
          effectiveFormat: textFormat,
          warnings: response.warnings,
          listenerPlan: response.listenerPlan ?? null,
          validationMessage: "Saved validated draft to the configured store.",
        };
      });
    } catch (error) {
      setState((current) => ({ ...current, error: errorMessage(error) }));
    } finally {
      setSaving(false);
    }
  }

  async function renderDraftAs(nextFormat: TextConfigFormat) {
    if (nextFormat === textFormat) {
      setView(nextFormat);
      return;
    }

    setLoading(true);
    try {
      const response = await client.validateConfig({
        format: textFormat,
        configText: state.configText,
        outputFormat: nextFormat,
      });
      if (!response.valid) {
        setConfigMode("draft");
        setState((current) => ({
          ...current,
          draftValidated: false,
          effectiveConfigText: "",
          effectiveConfig: null,
          effectiveError: "",
          validationMessage: `Cannot render as ${nextFormat.toUpperCase()}: ${response.error}`,
        }));
        return;
      }

      setTextFormat(nextFormat);
      setView(nextFormat);
      setState((current) => {
        const draft = draftFromNormalizedJson(response.normalizedJsonConfigText, {
          config: current.draftConfig,
          error: current.draftError,
        });
        const effective = response.effectiveJsonConfigText
          ? parseConfigDraft(response.effectiveJsonConfigText)
          : { config: null, error: "" };
        return {
          ...current,
          configText: response.normalizedConfigText || current.configText,
          draftConfig: draft.config,
          draftError: draft.error,
          draftValidated: draft.config != null,
          effectiveConfigText: response.effectiveConfigText,
          effectiveConfig: effective.config,
          effectiveError: effective.error,
          effectiveFormat: nextFormat,
          warnings: response.warnings,
          listenerPlan: response.listenerPlan ?? null,
          validationMessage: "",
        };
      });
    } catch (error) {
      setState((current) => ({ ...current, error: errorMessage(error) }));
    } finally {
      setLoading(false);
    }
  }

  async function renderEffectiveAs(nextFormat: TextConfigFormat) {
    setLoading(true);
    try {
      const response = await client.validateConfig({
        format: textFormat,
        configText: state.configText,
        outputFormat: nextFormat,
      });
      if (!response.valid) {
        setConfigMode("draft");
        setState((current) => ({
          ...current,
          draftValidated: false,
          validationMessage: `Cannot preview effective config: ${response.error}`,
        }));
        return;
      }
      const effective = parseConfigDraft(response.effectiveJsonConfigText);
      setView(nextFormat);
      setState((current) => ({
        ...current,
        effectiveConfigText: response.effectiveConfigText,
        effectiveConfig: effective.config,
        effectiveError: effective.error,
        effectiveFormat: nextFormat,
        warnings: response.warnings,
        listenerPlan: response.listenerPlan ?? null,
        validationMessage: "",
      }));
    } catch (error) {
      setState((current) => ({ ...current, error: errorMessage(error) }));
    } finally {
      setLoading(false);
    }
  }

  function selectView(nextView: string) {
    if (configMode === "effective") {
      if (nextView === "graphical") {
        setView("graphical");
        return;
      }
      void renderEffectiveAs(nextView as TextConfigFormat);
      return;
    }
    if (nextView === "graphical") {
      setView("graphical");
      return;
    }
    void renderDraftAs(nextView as TextConfigFormat);
  }

  function updateConfigText(nextText: string) {
    setConfigMode("draft");
    setState((current) => ({
      ...current,
      configText: nextText,
      draftConfig: null,
      draftError: "Text draft changed outside the graphical editor.",
      draftValidated: false,
      effectiveConfigText: "",
      effectiveConfig: null,
      effectiveError: "",
      listenerPlan: null,
      validationMessage: "",
    }));
  }

  function updateGraphicalConfig(nextConfig: ConfigDraft) {
    setConfigMode("draft");
    setView("graphical");
    setTextFormat("json");
    setState((current) => ({
      ...current,
      configText: stringifyConfigDraft(nextConfig),
      draftConfig: nextConfig,
      draftError: "",
      draftValidated: false,
      effectiveConfigText: "",
      effectiveConfig: null,
      effectiveError: "",
      listenerPlan: null,
      validationMessage: "",
    }));
  }

  React.useEffect(() => {
    void load(textFormat);
  }, []);

  React.useEffect(() => {
    void loadRuntimeDiagnostics();
  }, []);

  return (
    <MantineProvider theme={theme}>
      <Box
        mih="100vh"
        style={{
          background:
            "radial-gradient(circle at top left, rgba(13,148,136,0.18), transparent 32rem), linear-gradient(135deg, #f8faf7 0%, #eef5f1 55%, #e8f0ed 100%)",
        }}
      >
        <Container size="xl" py="xl">
          <Stack gap="lg">
            <Paper p="xl" radius="xl" shadow="sm" withBorder>
              <Stack gap={4}>
                <Text tt="uppercase" size="xs" fw={700} c="teal">enproxy control</Text>
                <Title>Runtime proxy management</Title>
                <Text c="dimmed">
                  Mounted at <Code>{bootstrap.basePath ?? "/"}</Code>, controlling gRPC-Web at{" "}
                  <Code>{bootstrap.grpcBasePath ?? "./grpc"}</Code>.
                </Text>
              </Stack>
            </Paper>

            {state.error ? <Alert color="red" title="Request failed">{state.error}</Alert> : null}
            {state.validationMessage ? (
              <Alert color={state.validationMessage.startsWith("Invalid") || state.validationMessage.startsWith("Cannot") ? "red" : "teal"}>
                {state.validationMessage}
              </Alert>
            ) : null}
            <Warnings warnings={state.warnings} />
            <ActiveConfigCards activeConfig={state.activeConfig} routeCount={countConfigDraftRoutes(state.draftConfig)} />
            <ListenerErrors activeConfig={state.activeConfig} />
            <ListenerPlanPreview plan={state.listenerPlan} />
            <ListenerRuntimeStatus activeConfig={state.activeConfig} />

            <Tabs defaultValue="proxy" keepMounted={false}>
              <Tabs.List>
                <Tabs.Tab value="proxy">Proxy config</Tabs.Tab>
                <Tabs.Tab value="runtime">Runtime</Tabs.Tab>
              </Tabs.List>

              <Tabs.Panel value="proxy" pt="lg">
                <Stack gap="lg">
                  <Paper p="lg" radius="xl" shadow="sm" withBorder>
                    <Stack>
                      <Paper
                        aria-label="Configuration actions"
                        bg="gray.0"
                        p="sm"
                        radius="md"
                        role="toolbar"
                        withBorder
                      >
                        <Group justify="space-between" align="center" gap="sm" wrap="wrap">
                          <Group gap="xs">
                            <Button size="xs" variant="light" onClick={() => void load(textFormat)} loading={loading}>
                              Read from runtime
                            </Button>
                            <Button
                              size="xs"
                              onClick={() => void applyConfig()}
                              loading={applying}
                              disabled={configMode === "effective" || !state.draftValidated}
                              title={configMode === "effective"
                                ? "Return to Edit draft before applying changes."
                                : !state.draftValidated ? "Validate the draft before applying it." : undefined}
                            >
                              Apply to runtime
                            </Button>
                            <Divider orientation="vertical" h={24} />
                            <Button size="xs" variant="outline" onClick={() => void validateConfig()} loading={state.validating}>
                              Validate and preview
                            </Button>
                            <Divider orientation="vertical" h={24} />
                            <Button
                              size="xs"
                              variant="light"
                              onClick={() => void reloadConfig()}
                              loading={reloading}
                              disabled={state.activeConfig == null || state.activeConfig.configStore.trim() === ""}
                              title={state.activeConfig != null && state.activeConfig.configStore.trim() === ""
                                ? "No configuration store is configured."
                                : undefined}
                            >
                              Read from store
                            </Button>
                            <Button
                              size="xs"
                              onClick={() => void saveConfig()}
                              loading={saving}
                              disabled={configMode === "effective" || !state.draftValidated || state.activeConfig == null || state.activeConfig.configStore.trim() === ""}
                              title={configMode === "effective"
                                ? "Return to Edit draft before saving changes."
                                : !state.draftValidated
                                  ? "Validate the draft before saving it."
                                  : state.activeConfig != null && state.activeConfig.configStore.trim() === ""
                                    ? "No configuration store is configured."
                                    : undefined}
                            >
                              Save to store
                            </Button>
                          </Group>

                          <Group gap="xs" wrap="nowrap">
                            <SegmentedControl
                              size="xs"
                              value={configMode}
                              onChange={(value) => setConfigMode(value as ConfigMode)}
                              data={[
                                { label: "Edit draft", value: "draft" },
                                {
                                  label: "Effective preview",
                                  value: "effective",
                                  disabled: state.effectiveConfig == null,
                                },
                              ]}
                            />
                            <SegmentedControl
                              size="xs"
                              value={view}
                              onChange={selectView}
                              data={[
                                { label: "Graphical", value: "graphical" },
                                { label: "YAML", value: "yaml" },
                                { label: "JSON", value: "json" },
                                { label: "TOML", value: "toml" },
                              ]}
                            />
                          </Group>
                        </Group>
                      </Paper>

                      {configMode === "effective" ? (
                        <Alert color="blue" variant="light" title="Read-only effective configuration">
                          This preview includes normalized defaults and declarative elements synthesized from command-line flags.
                          Return to Edit draft to make changes; effective configuration cannot be applied or saved directly.
                        </Alert>
                      ) : null}

                      {view === "graphical" ? (
                        <ConfigEditor
                          config={configMode === "effective" ? state.effectiveConfig : state.draftConfig}
                          error={configMode === "effective" ? state.effectiveError : state.draftError}
                          onChange={updateGraphicalConfig}
                          readOnly={configMode === "effective"}
                        />
                      ) : (
                        <ScrollArea.Autosize mah={520}>
                          <Textarea
                            autosize
                            minRows={18}
                            value={configMode === "effective" ? state.effectiveConfigText : state.configText}
                            readOnly={configMode === "effective"}
                            onChange={(event) => updateConfigText(event.currentTarget.value)}
                            styles={{ input: { fontFamily: "ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace" } }}
                          />
                        </ScrollArea.Autosize>
                      )}
                    </Stack>
                  </Paper>
                </Stack>
              </Tabs.Panel>

              <Tabs.Panel value="runtime" pt="lg">
                <RuntimeDiagnosticsPanel
                  diagnostics={state.runtime}
                  loading={runtimeLoading}
                  error={state.runtimeError}
                  request={runtimeRequest}
                  onChangeRequest={setRuntimeRequest}
                  onRefresh={(request) => void loadRuntimeDiagnostics(request)}
                />
              </Tabs.Panel>
            </Tabs>
          </Stack>
        </Container>
      </Box>
    </MantineProvider>
  );
}

const root = document.getElementById("root");
if (root == null) {
  throw new Error("missing root element");
}
createRoot(root).render(<App />);
