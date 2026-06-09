import * as React from "react";
import {
  Alert,
  Badge,
  Button,
  Code,
  Divider,
  Drawer,
  Group,
  Paper,
  Radio,
  Select,
  SimpleGrid,
  Stack,
  Switch,
  Table,
  Text,
  TextInput,
  Title,
} from "@mantine/core";

type TargetKind = "proxy" | "nassh" | "metrics" | "control";

type HostPathDraft = {
  host?: string;
  path?: string;
};

type ProxyDraft = {
  [key: string]: unknown;
  to?: string;
};

type NasshDraft = {
  relayhost?: string;
};

type ControlDraft = {
  webui?: boolean;
};

type TargetDraft = {
  proxy?: ProxyDraft;
  nassh?: NasshDraft;
  metrics?: Record<string, never>;
  control?: ControlDraft;
};

type RouteDraft = {
  name?: string;
  from?: HostPathDraft;
  auth?: string;
  module?: string;
  target?: TargetDraft;
};

type ConfigDraft = {
  proxymodules?: Record<string, ProxyDraft>;
  nasshmodules?: Record<string, NasshDraft>;
  metricsmodules?: Record<string, Record<string, never>>;
  controlmodules?: Record<string, Record<string, never>>;
  mapping?: RouteDraft[];
  domains?: string[];
  tunnels?: string[];
};

type ParseConfigResult = {
  config: ConfigDraft | null;
  error: string;
};

type ConfigEditorProps = {
  config: ConfigDraft | null;
  error: string;
  onChange: (config: ConfigDraft) => void;
};

type ModuleMapField = "proxymodules" | "nasshmodules" | "metricsmodules" | "controlmodules";
type ModuleMapDraft = Record<string, Record<string, unknown>>;
type ConfigModuleMaps = Record<ModuleMapField, ModuleMapDraft | undefined>;

const implicitInstanceValue = "__default__";
const defaultModuleName = "default";

const moduleFieldByKind: Record<TargetKind, ModuleMapField> = {
  proxy: "proxymodules",
  nassh: "nasshmodules",
  metrics: "metricsmodules",
  control: "controlmodules",
};

const kindOptions: Array<{ value: TargetKind; label: string }> = [
  { value: "proxy", label: "Reverse proxy" },
  { value: "nassh", label: "NASSH relay" },
  { value: "metrics", label: "Metrics" },
  { value: "control", label: "Control UI/API" },
];

const handlerOptions: Array<{ value: TargetKind; label: string; description: string }> = [
  {
    value: "proxy",
    label: "Reverse proxy",
    description: "Send matching HTTP requests to another web server or app.",
  },
  {
    value: "nassh",
    label: "NASSH relay",
    description: "Serve Chrome Secure Shell / NASSH relay endpoints. This always uses path /.",
  },
  {
    value: "metrics",
    label: "Metrics",
    description: "Expose Prometheus metrics for this enproxy process.",
  },
  {
    value: "control",
    label: "Control UI/API",
    description: "Expose this web UI and/or the gRPC-Web control API.",
  },
];

export type { ConfigDraft };

export function parseConfigDraft(text: string): ParseConfigResult {
  try {
    const parsed = JSON.parse(text) as unknown;
    if (parsed == null || typeof parsed !== "object" || Array.isArray(parsed)) {
      return { config: null, error: "Config JSON must be an object." };
    }
    return { config: parsed as ConfigDraft, error: "" };
  } catch (error) {
    return { config: null, error: error instanceof Error ? error.message : String(error) };
  }
}

export function stringifyConfigDraft(config: ConfigDraft): string {
  return `${JSON.stringify(config, null, 2)}\n`;
}

function targetKind(route: Pick<RouteDraft, "target">): TargetKind {
  if (route.target?.nassh != null) {
    return "nassh";
  }
  if (route.target?.metrics != null) {
    return "metrics";
  }
  if (route.target?.control != null) {
    return "control";
  }
  return "proxy";
}

function targetLabel(kind: TargetKind): string {
  return kindOptions.find((option) => option.value === kind)?.label ?? kind;
}

function routeTitle(route: RouteDraft): string {
  const host = route.from?.host?.trim() || "*";
  const path = route.from?.path?.trim() || "/";
  return `${host}${path}`;
}

function routeAuthLabel(route: RouteDraft): string {
  return route.auth === "public" ? "public" : "authenticated";
}

function routeTargetSummary(route: RouteDraft): string {
  const kind = targetKind(route);
  switch (kind) {
    case "proxy":
      return route.target?.proxy?.to || "proxy target not set";
    case "nassh":
      return route.target?.nassh?.relayhost || "handler instance relay host";
    case "metrics":
      return "Prometheus metrics";
    case "control": {
      const control = route.target?.control ?? {};
      return control.webui === false ? "gRPC-Web API" : "web UI + gRPC-Web";
    }
    default:
      return "";
  }
}

function cloneConfig(config: ConfigDraft): ConfigDraft {
  return JSON.parse(JSON.stringify(config)) as ConfigDraft;
}

function cloneRoute(route: RouteDraft): RouteDraft {
  return JSON.parse(JSON.stringify(route)) as RouteDraft;
}

function defaultRoute(): RouteDraft {
  return {
    from: { path: "/" },
    target: { proxy: {} },
  };
}

function replaceRoute(config: ConfigDraft, index: number, route: RouteDraft): ConfigDraft {
  const next = cloneConfig(config);
  const mapping = [...(next.mapping ?? [])];
  mapping[index] = route;
  next.mapping = mapping;
  return next;
}

function appendRoute(config: ConfigDraft, route: RouteDraft): ConfigDraft {
  const next = cloneConfig(config);
  next.mapping = [...(next.mapping ?? []), route];
  return next;
}

function removeRoute(config: ConfigDraft, index: number): ConfigDraft {
  const next = cloneConfig(config);
  next.mapping = (next.mapping ?? []).filter((_, ix) => ix !== index);
  return next;
}

function sortedModuleNames(config: ConfigDraft, kind: TargetKind, current: string | undefined): string[] {
  const names = new Set<string>();
  const modules = moduleMap(config, kind);
  for (const name of Object.keys(modules)) {
    if (name.trim() !== "") {
      names.add(name);
    }
  }
  if (current != null && current.trim() !== "") {
    names.add(current.trim());
  }
  return [...names].sort((a, b) => a.localeCompare(b));
}

function moduleMap(config: ConfigDraft, kind: TargetKind): ModuleMapDraft {
  return moduleMaps(config)[moduleFieldByKind[kind]] ?? {};
}

function setModule(config: ConfigDraft, kind: TargetKind, name: string): ConfigDraft {
  const next = cloneConfig(config);
  const maps = moduleMaps(next);
  const field = moduleFieldByKind[kind];
  const modules = { ...(maps[field] ?? {}) };
  modules[name] = modules[name] ?? {};
  maps[field] = modules;
  return next;
}

function moduleMaps(config: ConfigDraft): ConfigModuleMaps {
  return config as unknown as ConfigModuleMaps;
}

function setOptionalString(object: Record<string, unknown>, field: string, value: string): Record<string, unknown> {
  if (value.trim() === "") {
    delete object[field];
  } else {
    object[field] = value;
  }
  return object;
}

function updateInstanceField(
  config: ConfigDraft,
  moduleField: "proxymodules" | "nasshmodules",
  name: string,
  field: "to" | "relayhost",
  value: string,
): ConfigDraft {
  const next = cloneConfig(config);
  const maps = moduleMaps(next);
  const modules = { ...(maps[moduleField] ?? {}) };
  modules[name] = setOptionalString({ ...(modules[name] ?? {}) }, field, value);
  maps[moduleField] = modules;
  return next;
}

function setRouteString(route: RouteDraft, field: "name" | "module" | "auth", value: string): RouteDraft {
  const next = { ...route };
  if (value.trim() === "") {
    delete next[field];
  } else {
    next[field] = value;
  }
  return next;
}

function setRouteAuth(route: RouteDraft, value: string): RouteDraft {
  const next = { ...route };
  if (value === "public") {
    next.auth = "public";
  } else {
    delete next.auth;
  }
  return next;
}

function setRouteHostPath(route: RouteDraft, field: "host" | "path", value: string): RouteDraft {
  const next = { ...route, from: { ...(route.from ?? {}) } };
  if (value.trim() === "") {
    delete next.from[field];
  } else {
    next.from[field] = value;
  }
  return next;
}

function forceNasshRootPath(route: RouteDraft): RouteDraft {
  if (targetKind(route) !== "nassh") {
    return route;
  }
  return { ...route, from: { ...(route.from ?? {}), path: "/" } };
}

function setRouteKind(route: RouteDraft, kind: TargetKind): RouteDraft {
  const next = { ...route };
  delete next.module;
  switch (kind) {
    case "proxy":
      next.target = { proxy: {} };
      break;
    case "nassh":
      next.target = { nassh: {} };
      next.from = { ...(next.from ?? {}), path: "/" };
      break;
    case "metrics":
      next.target = { metrics: {} };
      break;
    case "control":
      next.target = { control: {} };
      break;
    default:
      next.target = { proxy: {} };
      break;
  }
  return next;
}

function setRouteTargetString(route: RouteDraft, kind: "proxy" | "nassh", field: "to" | "relayhost", value: string): RouteDraft {
  const target = setOptionalString({ ...((route.target?.[kind] as Record<string, unknown> | undefined) ?? {}) }, field, value);
  return { ...route, target: { [kind]: target } as TargetDraft };
}

function setRouteTargetBoolean(route: RouteDraft, kind: "control", field: "webui", value: boolean): RouteDraft {
  const target = { ...((route.target?.[kind] as Record<string, unknown> | undefined) ?? {}), [field]: value };
  return { ...route, target: { [kind]: target } as TargetDraft };
}

function instanceValue(route: RouteDraft): string {
  return route.module?.trim() || implicitInstanceValue;
}

function instanceSelectData(config: ConfigDraft, kind: TargetKind, route: RouteDraft) {
  return [
    { value: implicitInstanceValue, label: "Default" },
    ...sortedModuleNames(config, kind, route.module).map((name) => ({ value: name, label: name })),
  ];
}

function routeEditorDraft(config: ConfigDraft, mode: RouteEditorMode, index: number | null): RouteDraft {
  if (mode === "create" || index == null) {
    return defaultRoute();
  }
  return forceNasshRootPath(cloneRoute(config.mapping?.[index] ?? defaultRoute()));
}

type RouteEditorMode = "create" | "edit";

function RouteEditorDrawer(props: {
  config: ConfigDraft;
  mode: RouteEditorMode;
  index: number | null;
  onCancel: () => void;
  onSave: (config: ConfigDraft) => void;
}) {
  const [newModuleName, setNewModuleName] = React.useState("");
  const [creatingModule, setCreatingModule] = React.useState(false);
  const [workingConfig, setWorkingConfig] = React.useState<ConfigDraft>(props.config);
  const [route, setRoute] = React.useState<RouteDraft>(() => routeEditorDraft(props.config, props.mode, props.index));
  const kind = targetKind(route);
  const selectedModule = route.module?.trim() || "";
  const selectedInstanceName = selectedModule || defaultModuleName;

  React.useEffect(() => {
    setWorkingConfig(cloneConfig(props.config));
    setRoute(routeEditorDraft(props.config, props.mode, props.index));
    setNewModuleName("");
    setCreatingModule(false);
  }, [props.config, props.index, props.mode]);

  const updateRoute = (nextRoute: RouteDraft) => {
    setRoute(forceNasshRootPath(nextRoute));
  };
  const createModule = () => {
    const name = newModuleName.trim();
    if (name === "") {
      return;
    }
    setWorkingConfig((current) => setModule(current, kind, name));
    setRoute(setRouteString(route, "module", name));
    setNewModuleName("");
    setCreatingModule(false);
  };
  const saveRoute = () => {
    const nextConfig = props.mode === "create"
      ? appendRoute(workingConfig, route)
      : replaceRoute(workingConfig, props.index ?? 0, route);
    props.onSave(nextConfig);
  };

  return (
    <Drawer
      opened
      onClose={props.onCancel}
      title={props.mode === "create" ? "Add route" : `Edit route ${(props.index ?? 0) + 1}`}
      position="right"
      size="lg"
    >
      <Stack gap="md">
        <Alert color="blue" variant="light" title="What this route does">
          A route says: when an incoming HTTP request matches this host and path, handle it with the
          selected handler below. Saving here updates the config draft; use "apply to runtime" when
          you want the running proxy to use the draft.
        </Alert>

        <Divider label="Route label" />
        <Stack gap="sm">
          <TextInput
            label="Route name (optional)"
            description="A human name for what this route is for. It is not used to match requests. If set, it must be unique and helps enproxy recognize the same route after edits or reloads."
            placeholder="api, photos, ssh-relay"
            value={route.name ?? ""}
            onChange={(event) => updateRoute(setRouteString(route, "name", event.currentTarget.value))}
          />
          <Radio.Group
            label="Who can use this route?"
            description="Public allows anyone who can reach enproxy. Authenticated requires the configured enproxy login."
            value={route.auth === "public" ? "public" : "required"}
            onChange={(value) => updateRoute(setRouteAuth(route, value ?? "required"))}
          >
            <SimpleGrid cols={{ base: 1, sm: 2 }} mt="xs">
              <Radio
                value="public"
                label="Public"
                description="No enproxy login required."
              />
              <Radio
                value="required"
                label="Authenticated"
                description="Require the configured enproxy login."
              />
            </SimpleGrid>
          </Radio.Group>
        </Stack>

        <Divider label="Requests to match" />
        <Text c="dimmed" size="sm">
          Enproxy chooses a route by matching the incoming request host and URL path.
        </Text>
        <SimpleGrid cols={{ base: 1, sm: 2 }}>
          <TextInput
            label="Host to match"
            description={
              <>
                If enproxy receives traffic for multiple names or IPs, use this to match the requested host.
                Examples: <Code>example.com</Code> for the root domain, <Code>app.example.com</Code> for
                one subdomain, <Code>.example.com</Code> for all subdomains, or <Code>*</Code> / blank for any host.
              </>
            }
            placeholder="any host"
            value={route.from?.host ?? ""}
            onChange={(event) => updateRoute(setRouteHostPath(route, "host", event.currentTarget.value))}
          />
          <TextInput
            label="Path to match"
            description={
              kind === "nassh"
                ? "NASSH creates its own relay paths, so this is fixed to /."
                : (
                  <>
                    Examples: <Code>/</Code> for the whole site, <Code>/app</Code> for exactly{" "}
                    <Code>/app</Code>, or <Code>/app/</Code> for everything under <Code>/app/</Code>.
                  </>
                )
            }
            placeholder="/"
            disabled={kind === "nassh"}
            value={route.from?.path ?? ""}
            onChange={(event) => updateRoute(setRouteHostPath(route, "path", event.currentTarget.value))}
          />
        </SimpleGrid>

        <Divider label="Handler" />
        <Radio.Group
          label="What should serve matching requests?"
          description="Pick the kind of built-in enproxy handler this route should use."
          value={kind}
          onChange={(value) => updateRoute(setRouteKind(route, value as TargetKind))}
        >
          <SimpleGrid cols={{ base: 1, sm: 2 }} mt="xs">
            {handlerOptions.map((option) => (
              <Radio
                key={option.value}
                value={option.value}
                label={option.label}
                description={option.description}
              />
            ))}
          </SimpleGrid>
        </Radio.Group>

        <Divider label="Settings for this route" />
        {kind === "proxy" ? (
          <TextInput
            label="Send matching requests to"
            description="Backend URL for this route. If this is empty, the route uses the selected handler instance backend."
            placeholder="https://backend.example or http://127.0.0.1:3000"
            value={route.target?.proxy?.to ?? ""}
            onChange={(event) => updateRoute(setRouteTargetString(route, "proxy", "to", event.currentTarget.value))}
          />
        ) : null}
        {kind === "nassh" ? (
          <TextInput
            label="Relay host for this route"
            description="Hostname clients use for the NASSH relay. If this is empty, the route uses the selected handler instance relay host."
            placeholder="relay.example.com:443"
            value={route.target?.nassh?.relayhost ?? ""}
            onChange={(event) => updateRoute(setRouteTargetString(route, "nassh", "relayhost", event.currentTarget.value))}
          />
        ) : null}
        {kind === "metrics" ? (
          <Alert color="teal" variant="light">
            This route will serve Prometheus metrics for the running enproxy process at the matched host and path.
            It does not need any extra fields.
          </Alert>
        ) : null}
        {kind === "control" ? (
          <Stack gap="sm">
            <Alert color="teal" variant="light">
              This route will serve enproxy management tools at the matched host and path. The gRPC-Web API
              is always available; the browser UI is optional.
            </Alert>
            <Group>
              <Switch
                label="Browser web UI"
                description="Serves the page you are using now."
                checked={route.target?.control?.webui !== false}
                onChange={(event) => updateRoute(setRouteTargetBoolean(route, "control", "webui", event.currentTarget.checked))}
              />
            </Group>
            <Text size="sm" c="dimmed">
              The gRPC-Web API is always served for control routes. Disable the browser UI to mount an API-only control route.
            </Text>
          </Stack>
        ) : null}

        <Divider label="Handler instance" />
        <Text c="dimmed" size="sm">
          Handler instances are named runtime handlers that routes can share. They do not match
          traffic by themselves; host and path matching still comes from this route.
        </Text>
        <Group align="flex-start">
          <Select
            label="Instance to use"
            description="Routes using the same instance share runtime state, metrics, caches, and future counters."
            allowDeselect={false}
            value={instanceValue(route)}
            data={instanceSelectData(workingConfig, kind, route)}
            style={{ flex: 1 }}
            onChange={(value) => {
              if (value == null || value === implicitInstanceValue) {
                updateRoute(setRouteString(route, "module", ""));
                return;
              }
              updateRoute(setRouteString(route, "module", value));
            }}
          />
          {creatingModule ? null : (
            <Button variant="light" mt={25} onClick={() => setCreatingModule(true)}>
              Create instance
            </Button>
          )}
        </Group>

        {creatingModule ? (
          <Group align="end" grow>
            <TextInput
              label="New handler instance name"
              placeholder={`${kind}-instance`}
              value={newModuleName}
              onChange={(event) => setNewModuleName(event.currentTarget.value)}
            />
            <Button variant="light" onClick={createModule}>
              Create instance
            </Button>
            <Button
              variant="subtle"
              onClick={() => {
                setCreatingModule(false);
                setNewModuleName("");
              }}
            >
              Cancel
            </Button>
          </Group>
        ) : null}

        {kind === "proxy" ? (
          <TextInput
            label={`Backend URL in ${selectedInstanceName} handler instance`}
            description="Routes using this handler instance send traffic here unless the route sets its own backend above."
            placeholder="https://backend.example or http://127.0.0.1:3000"
            value={workingConfig.proxymodules?.[selectedInstanceName]?.to ?? ""}
            onChange={(event) => setWorkingConfig((current) => updateInstanceField(current, "proxymodules", selectedInstanceName, "to", event.currentTarget.value))}
          />
        ) : null}
        {kind === "nassh" ? (
          <TextInput
            label={`Relay host in ${selectedInstanceName} handler instance`}
            description="Routes using this handler instance use this relay host unless the route sets its own relay host above."
            placeholder="relay.example.com:443"
            value={workingConfig.nasshmodules?.[selectedInstanceName]?.relayhost ?? ""}
            onChange={(event) => setWorkingConfig((current) => updateInstanceField(current, "nasshmodules", selectedInstanceName, "relayhost", event.currentTarget.value))}
          />
        ) : null}
        {kind === "metrics" || kind === "control" ? (
          <Alert color="gray" variant="light">
            {targetLabel(kind)} routes do not currently expose editable handler instance settings here.
          </Alert>
        ) : null}
        <Group justify="flex-end">
          <Button variant="subtle" onClick={props.onCancel}>
            Cancel
          </Button>
          <Button onClick={saveRoute}>
            Save route
          </Button>
        </Group>
      </Stack>
    </Drawer>
  );
}

export function ConfigEditor(props: ConfigEditorProps) {
  const [editor, setEditor] = React.useState<{ mode: RouteEditorMode; index: number | null } | null>(null);

  if (props.config == null) {
    return (
      <Alert color="yellow" title="Graphical editor unavailable">
        {props.error || "The current text draft is not valid JSON. Validate or refresh the config before using the graphical editor."}
      </Alert>
    );
  }

  const config = props.config;
  const mapping = config.mapping ?? [];

  return (
    <Stack gap="md">
      <Group justify="space-between" align="flex-start">
        <Stack gap={2}>
          <Title order={4}>Routes</Title>
          <Text c="dimmed" size="sm">
            Editing {mapping.length} draft route{mapping.length === 1 ? "" : "s"}.
          </Text>
        </Stack>
      </Group>

      {mapping.length === 0 ? (
        <Paper p="lg" withBorder radius="lg">
          <Text c="dimmed">No routes in this draft.</Text>
        </Paper>
      ) : (
        <Table.ScrollContainer minWidth={860}>
          <Table verticalSpacing="sm">
            <Table.Thead>
              <Table.Tr>
                <Table.Th>#</Table.Th>
                <Table.Th>Handler</Table.Th>
                <Table.Th>Mount</Table.Th>
                <Table.Th>Instance</Table.Th>
                <Table.Th>Auth</Table.Th>
                <Table.Th>Target</Table.Th>
                <Table.Th>Actions</Table.Th>
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {mapping.map((route, index) => {
                const kind = targetKind(route);
                return (
                  <Table.Tr key={`${String(index)}:${routeTitle(route)}:${kind}`}>
                    <Table.Td>{String(index)}</Table.Td>
                    <Table.Td><Badge variant="light">{targetLabel(kind)}</Badge></Table.Td>
                    <Table.Td>
                      <Stack gap={2}>
                        <Code>{routeTitle(route)}</Code>
                        <Text size="xs" c="dimmed">{route.name || `Route ${index + 1}`}</Text>
                      </Stack>
                    </Table.Td>
                    <Table.Td>{route.module || "Default"}</Table.Td>
                    <Table.Td>
                      <Badge color={route.auth === "public" ? "teal" : "gray"} variant="light">
                        {routeAuthLabel(route)}
                      </Badge>
                    </Table.Td>
                    <Table.Td>{routeTargetSummary(route)}</Table.Td>
                    <Table.Td>
                      <Group gap="xs">
                        <Button variant="light" size="xs" onClick={() => setEditor({ mode: "edit", index })}>
                          Edit
                        </Button>
                        <Button
                          color="red"
                          variant="subtle"
                          size="xs"
                          onClick={() => {
                            props.onChange(removeRoute(config, index));
                            if (editor?.mode === "edit" && editor.index === index) {
                              setEditor(null);
                            }
                          }}
                        >
                          Delete
                        </Button>
                      </Group>
                    </Table.Td>
                  </Table.Tr>
                );
              })}
            </Table.Tbody>
          </Table>
        </Table.ScrollContainer>
      )}

      <Group justify="flex-end">
        <Button
          onClick={() => {
            setEditor({ mode: "create", index: null });
          }}
        >
          Add route
        </Button>
      </Group>

      {editor != null ? (
        <RouteEditorDrawer
          config={config}
          mode={editor.mode}
          index={editor.index}
          onCancel={() => setEditor(null)}
          onSave={(nextConfig) => {
            props.onChange(nextConfig);
            setEditor(null);
          }}
        />
      ) : null}
    </Stack>
  );
}
