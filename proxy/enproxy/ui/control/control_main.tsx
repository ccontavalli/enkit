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
  Group,
  MantineProvider,
  Paper,
  ScrollArea,
  SegmentedControl,
  SimpleGrid,
  Stack,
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
import { EnproxyControl } from "proxy/enproxy/proto/control_connect";
import type { GetActiveConfigResponse } from "proxy/enproxy/proto/control_pb";
import { createTransport } from "./client";
import {
  ConfigEditor,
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
  warnings: readonly string[];
  error: string;
  runtimeError: string;
  validating: boolean;
  validationMessage: string;
};

type TextConfigFormat = "yaml" | "json" | "toml";
type ConfigView = "graphical" | TextConfigFormat;
type ConfigDraftParse = ReturnType<typeof parseConfigDraft>;
type EffectiveConfigLoad = {
  response: GetActiveConfigResponse;
  draft: ConfigDraftParse;
};

const bootstrap = window.__ENPROXY_CONTROL__ ?? {};
const client = createPromiseClient(
  EnproxyControl,
  createTransport(bootstrap.grpcBasePath ?? "./grpc"),
);
const runtimeClient = createRuntimeDiagnosticsClient(
  createTransport(bootstrap.grpcBasePath ?? "./grpc"),
);

const theme = createTheme({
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

function App() {
  const [view, setView] = React.useState<ConfigView>("graphical");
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
    warnings: [],
    error: "",
    runtimeError: "",
    validating: false,
    validationMessage: "",
  });

  function effectiveConfigLoad(response: GetActiveConfigResponse): EffectiveConfigLoad {
    return {
      response,
      draft: parseConfigDraft(response.jsonConfigText || response.configText),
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
      warnings: loaded.response.warnings,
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
        outputFormat: textFormat,
      });
      const draft = response.valid && response.normalizedJsonConfigText
        ? parseConfigDraft(response.normalizedJsonConfigText)
        : { config: null, error: "" };
      setState((current) => {
        const stale = current.configText !== requestedText;
        return {
          ...current,
          validating: false,
          draftConfig: !stale && response.valid ? draft.config : current.draftConfig,
          draftError: !stale && response.valid ? draft.error : current.draftError,
          draftValidated: !stale && response.valid && draft.config != null,
          warnings: !stale && response.valid ? response.warnings : current.warnings,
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
      setState((current) => stateWithEffectiveConfig(
        current,
        effectiveConfigLoad(response),
        "Applied draft to the running proxy.",
      ));
    } catch (error) {
      setState((current) => ({ ...current, error: errorMessage(error) }));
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
        setState((current) => ({
          ...current,
          draftValidated: false,
          validationMessage: `Invalid config: ${response.error}`,
        }));
        return;
      }
      setState((current) => {
        const draft = draftFromNormalizedJson(response.normalizedJsonConfigText, {
          config: current.draftConfig,
          error: current.draftError,
        });
        return {
          ...current,
          configText: response.normalizedConfigText || current.configText,
          draftConfig: draft.config,
          draftError: draft.error,
          draftValidated: true,
          warnings: response.warnings,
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
        setState((current) => ({
          ...current,
          draftValidated: false,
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
        return {
          ...current,
          configText: response.normalizedConfigText || current.configText,
          draftConfig: draft.config,
          draftError: draft.error,
          draftValidated: draft.config != null,
          warnings: response.warnings,
          validationMessage: "",
        };
      });
    } catch (error) {
      setState((current) => ({ ...current, error: errorMessage(error) }));
    } finally {
      setLoading(false);
    }
  }

  function selectView(nextView: string) {
    if (nextView === "graphical") {
      setView("graphical");
      return;
    }
    void renderDraftAs(nextView as TextConfigFormat);
  }

  function updateConfigText(nextText: string) {
    setState((current) => ({
      ...current,
      configText: nextText,
      draftConfig: null,
      draftError: "Text draft changed outside the graphical editor.",
      draftValidated: false,
      validationMessage: "",
    }));
  }

  function updateGraphicalConfig(nextConfig: ConfigDraft) {
    setView("graphical");
    setTextFormat("json");
    setState((current) => ({
      ...current,
      configText: stringifyConfigDraft(nextConfig),
      draftConfig: nextConfig,
      draftError: "",
      draftValidated: false,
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
            <ActiveConfigCards activeConfig={state.activeConfig} routeCount={state.draftConfig?.mapping?.length ?? 0} />

            <Tabs defaultValue="proxy" keepMounted={false}>
              <Tabs.List>
                <Tabs.Tab value="proxy">Proxy config</Tabs.Tab>
                <Tabs.Tab value="runtime">Runtime</Tabs.Tab>
              </Tabs.List>

              <Tabs.Panel value="proxy" pt="lg">
                <Stack gap="lg">
                  <Paper p="lg" radius="xl" shadow="sm" withBorder>
                    <Stack>
                      <Group justify="space-between" align="flex-start">
                        <Stack gap={2}>
                          <Title order={3}>Config draft</Title>
                          <Text c="dimmed" size="sm">
                            Read from runtime loads the active config. Read from store reloads the configured store into runtime.
                          </Text>
                        </Stack>
                        <SegmentedControl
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

                      <Group justify="space-between" align="center">
                        <Group>
                          <Button variant="light" onClick={() => void load(textFormat)} loading={loading}>
                            Read from runtime
                          </Button>
                          <Button
                            onClick={() => void applyConfig()}
                            loading={applying}
                            disabled={!state.draftValidated}
                          >
                            Apply to runtime
                          </Button>
                        </Group>

                        <Button variant="outline" onClick={() => void validateConfig()} loading={state.validating}>
                          Validate without loading
                        </Button>

                        <Group>
                          <Button
                            variant="light"
                            onClick={() => void reloadConfig()}
                            loading={reloading}
                            disabled={state.activeConfig != null && state.activeConfig.configStore.trim() === ""}
                          >
                            Read from store
                          </Button>
                          <Button
                            onClick={() => void saveConfig()}
                            loading={saving}
                            disabled={!state.draftValidated || state.activeConfig == null || state.activeConfig.configStore.trim() === ""}
                          >
                            Save to store
                          </Button>
                        </Group>
                      </Group>

                      {view === "graphical" ? (
                        <ConfigEditor
                          config={state.draftConfig}
                          error={state.draftError}
                          onChange={updateGraphicalConfig}
                        />
                      ) : (
                        <ScrollArea.Autosize mah={520}>
                          <Textarea
                            autosize
                            minRows={18}
                            value={state.configText}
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
