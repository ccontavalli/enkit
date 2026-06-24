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
  Textarea,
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

type MuxDraft = Record<string, unknown> & {
  mapping?: RouteDraft[];
};

type ListenerTLSDraft = Record<string, unknown> & {
  mode?: string;
  certdata?: string;
  certkey?: string;
};

type ListenerRedirectDraft = Record<string, unknown> & {
  mode?: string;
  url?: string;
};

type ListenerServerDraft = Record<string, unknown> & {
  readtimeout?: string;
  readheadertimeout?: string;
  writetimeout?: string;
  idletimeout?: string;
  maxheaderbytes?: number;
};

type ListenerAutocertDraft = Record<string, unknown> & {
  cache?: string;
  domains?: string[];
};

type ListenerDraft = Record<string, unknown> & {
  name?: string;
  bind?: string;
  muxes?: string[];
  tls?: ListenerTLSDraft;
  redirect?: ListenerRedirectDraft;
  server?: ListenerServerDraft;
  autocert?: ListenerAutocertDraft;
};

type ConfigDraft = {
  proxymodules?: Record<string, ProxyDraft>;
  nasshmodules?: Record<string, NasshDraft>;
  metricsmodules?: Record<string, Record<string, never>>;
  controlmodules?: Record<string, Record<string, never>>;
  listeners?: ListenerDraft[];
  mapping?: RouteDraft[];
  muxes?: Record<string, MuxDraft>;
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
type ListenerEditorMode = "create" | "edit";
type ListenerTLSMode = "disabled" | "cert" | "autocert";
type ListenerRedirectMode = "disabled" | "https" | "url";
type RouteEditorMode = "create" | "edit" | "copy";

const implicitInstanceValue = "__default__";
const defaultModuleName = "default";
const defaultMuxName = "default";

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

const listenerTLSOptions: Array<{ value: ListenerTLSMode; label: string }> = [
  { value: "disabled", label: "Disabled" },
  { value: "cert", label: "Certificate" },
  { value: "autocert", label: "Autocert" },
];

const listenerRedirectOptions: Array<{ value: ListenerRedirectMode; label: string }> = [
  { value: "disabled", label: "Disabled" },
  { value: "https", label: "HTTPS" },
  { value: "url", label: "URL" },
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

function cloneListener(listener: ListenerDraft): ListenerDraft {
  return JSON.parse(JSON.stringify(listener)) as ListenerDraft;
}

function cloneMux(mux: MuxDraft): MuxDraft {
  return JSON.parse(JSON.stringify(mux)) as MuxDraft;
}

function defaultRoute(): RouteDraft {
  return {
    from: { path: "/" },
    target: { proxy: {} },
  };
}

function defaultListener(): ListenerDraft {
  return {
    name: "",
    bind: "127.0.0.1:0",
    tls: { mode: "disabled" },
    redirect: { mode: "disabled" },
  };
}

function muxNames(config: ConfigDraft): string[] {
  const names = new Set<string>([defaultMuxName]);
  for (const name of Object.keys(config.muxes ?? {})) {
    if (name.trim() !== "") {
      names.add(name);
    }
  }
  return [...names].sort((a, b) => {
    if (a === defaultMuxName) {
      return -1;
    }
    if (b === defaultMuxName) {
      return 1;
    }
    return a.localeCompare(b);
  });
}

function muxRouteMapping(config: ConfigDraft, muxName: string): RouteDraft[] {
  if (muxName === defaultMuxName && (config.mapping != null || config.muxes?.[defaultMuxName] == null)) {
    return config.mapping ?? [];
  }
  return config.muxes?.[muxName]?.mapping ?? [];
}

function setMuxRouteMapping(config: ConfigDraft, muxName: string, mapping: RouteDraft[]): ConfigDraft {
  const next = cloneConfig(config);
  if (muxName === defaultMuxName && (next.mapping != null || next.muxes?.[defaultMuxName] == null)) {
    next.mapping = mapping;
    return next;
  }
  const muxes = { ...(next.muxes ?? {}) };
  const mux = cloneMux(muxes[muxName] ?? {});
  mux.mapping = mapping;
  muxes[muxName] = mux;
  next.muxes = muxes;
  return next;
}

function uniqueMuxName(config: ConfigDraft, base: string): string {
  const names = new Set(muxNames(config));
  let candidate = base.trim() || "mux";
  if (!names.has(candidate)) {
    return candidate;
  }
  for (let ix = 2; ; ix += 1) {
    candidate = `${base}-${ix}`;
    if (!names.has(candidate)) {
      return candidate;
    }
  }
}

function addMux(config: ConfigDraft, name: string): ConfigDraft {
  const muxName = name.trim();
  if (muxName === "" || muxName === defaultMuxName) {
    return config;
  }
  const next = cloneConfig(config);
  const muxes = { ...(next.muxes ?? {}) };
  muxes[muxName] = muxes[muxName] ?? { mapping: [] };
  next.muxes = muxes;
  return next;
}

function duplicateMux(config: ConfigDraft, source: string, name: string): ConfigDraft {
  const muxName = name.trim();
  if (muxName === "" || muxName === defaultMuxName) {
    return config;
  }
  const next = cloneConfig(config);
  const muxes = { ...(next.muxes ?? {}) };
  const sourceMux = source === defaultMuxName && next.muxes?.[defaultMuxName] == null
    ? { mapping: cloneConfig({ mapping: next.mapping ?? [] }).mapping ?? [] }
    : cloneMux(next.muxes?.[source] ?? { mapping: muxRouteMapping(next, source) });
  muxes[muxName] = sourceMux;
  next.muxes = muxes;
  return next;
}

function renameMux(config: ConfigDraft, from: string, to: string): ConfigDraft {
  const target = to.trim();
  if (from === defaultMuxName || target === "" || target === defaultMuxName || muxNames(config).includes(target)) {
    return config;
  }
  const next = cloneConfig(config);
  const muxes = { ...(next.muxes ?? {}) };
  muxes[target] = cloneMux(muxes[from] ?? { mapping: [] });
  delete muxes[from];
  next.muxes = muxes;
  next.listeners = (next.listeners ?? []).map((listener) => {
    if ((listener.muxes ?? []).length === 0) {
      return listener;
    }
    return {
      ...listener,
      muxes: (listener.muxes ?? []).map((mux) => mux === from ? target : mux),
    };
  });
  return next;
}

function removeMux(config: ConfigDraft, name: string): ConfigDraft {
  if (name === defaultMuxName) {
    return config;
  }
  const next = cloneConfig(config);
  const muxes = { ...(next.muxes ?? {}) };
  delete muxes[name];
  next.muxes = muxes;
  return next;
}

function replaceListener(config: ConfigDraft, index: number, listener: ListenerDraft): ConfigDraft {
  const next = cloneConfig(config);
  const listeners = [...(next.listeners ?? [])];
  listeners[index] = listener;
  next.listeners = listeners;
  return next;
}

function appendListener(config: ConfigDraft, listener: ListenerDraft): ConfigDraft {
  const next = cloneConfig(config);
  next.listeners = [...(next.listeners ?? []), listener];
  return next;
}

function removeListener(config: ConfigDraft, index: number): ConfigDraft {
  const next = cloneConfig(config);
  next.listeners = (next.listeners ?? []).filter((_, ix) => ix !== index);
  return next;
}

function replaceRoute(config: ConfigDraft, muxName: string, index: number, route: RouteDraft): ConfigDraft {
  const mapping = [...muxRouteMapping(config, muxName)];
  mapping[index] = route;
  return setMuxRouteMapping(config, muxName, mapping);
}

function appendRoute(config: ConfigDraft, muxName: string, route: RouteDraft): ConfigDraft {
  return setMuxRouteMapping(config, muxName, [...muxRouteMapping(config, muxName), route]);
}

function removeRoute(config: ConfigDraft, muxName: string, index: number): ConfigDraft {
  return setMuxRouteMapping(config, muxName, muxRouteMapping(config, muxName).filter((_, ix) => ix !== index));
}

function moveRoute(config: ConfigDraft, fromMux: string, index: number, toMux: string, route: RouteDraft): ConfigDraft {
  const without = removeRoute(config, fromMux, index);
  return appendRoute(without, toMux, route);
}

export function countConfigDraftRoutes(config: ConfigDraft | null | undefined): number {
  if (config == null) {
    return 0;
  }
  let count = config.mapping?.length ?? 0;
  for (const mux of Object.values(config.muxes ?? {})) {
    count += mux.mapping?.length ?? 0;
  }
  return count;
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

function setNestedOptionalString(
  listener: ListenerDraft,
  section: "tls" | "redirect" | "server" | "autocert",
  field: string,
  value: string,
): ListenerDraft {
  const next = cloneListener(listener);
  const nested = setOptionalString({ ...((next[section] as Record<string, unknown> | undefined) ?? {}) }, field, value);
  if (Object.keys(nested).length === 0) {
    delete next[section];
  } else {
    next[section] = nested as never;
  }
  return next;
}

function setListenerString(listener: ListenerDraft, field: "name" | "bind", value: string): ListenerDraft {
  const next = cloneListener(listener);
  setOptionalString(next, field, value);
  return next;
}

function listenerTLSMode(listener: ListenerDraft): ListenerTLSMode {
  const mode = String(listener.tls?.mode ?? "").trim().toLowerCase();
  return mode === "cert" || mode === "autocert" ? mode : "disabled";
}

function setListenerTLSMode(listener: ListenerDraft, mode: ListenerTLSMode): ListenerDraft {
  const next = cloneListener(listener);
  const tls = { ...(next.tls ?? {}), mode };
  if (mode !== "cert") {
    delete tls.certdata;
    delete tls.certkey;
  }
  next.tls = tls;
  if (mode !== "autocert") {
    delete next.autocert;
  } else {
    next.autocert = next.autocert ?? {};
  }
  return next;
}

function listenerRedirectMode(listener: ListenerDraft): ListenerRedirectMode {
  const mode = String(listener.redirect?.mode ?? "").trim().toLowerCase();
  return mode === "https" || mode === "url" ? mode : "disabled";
}

function setListenerRedirectMode(listener: ListenerDraft, mode: ListenerRedirectMode): ListenerDraft {
  const next = cloneListener(listener);
  const redirect = { ...(next.redirect ?? {}), mode };
  if (mode !== "url") {
    delete redirect.url;
  }
  next.redirect = redirect;
  return next;
}

function listenerAutocertDomains(listener: ListenerDraft): string {
  return (listener.autocert?.domains ?? []).join(", ");
}

function setListenerAutocertDomains(listener: ListenerDraft, value: string): ListenerDraft {
  const next = cloneListener(listener);
  const autocert = { ...(next.autocert ?? {}) };
  const domains = value.split(",").map((domain) => domain.trim()).filter((domain) => domain !== "");
  if (domains.length === 0) {
    delete autocert.domains;
  } else {
    autocert.domains = domains;
  }
  next.autocert = autocert;
  return next;
}

function setListenerServerMaxHeaderBytes(listener: ListenerDraft, value: string): ListenerDraft {
  const next = cloneListener(listener);
  const server = { ...(next.server ?? {}) };
  const trimmed = value.trim();
  if (trimmed === "") {
    delete server.maxheaderbytes;
  } else {
    const parsed = Number.parseInt(trimmed, 10);
    server.maxheaderbytes = Number.isFinite(parsed) ? parsed : (trimmed as unknown as number);
  }
  if (Object.keys(server).length === 0) {
    delete next.server;
  } else {
    next.server = server;
  }
  return next;
}

function listenerTitle(listener: ListenerDraft, index: number): string {
  return listener.name?.trim() || `Listener ${index + 1}`;
}

function listenerTLSLabel(listener: ListenerDraft): string {
  switch (listenerTLSMode(listener)) {
    case "cert":
      return "cert";
    case "autocert":
      return "autocert";
    default:
      return "disabled";
  }
}

function listenerRedirectLabel(listener: ListenerDraft): string {
  switch (listenerRedirectMode(listener)) {
    case "https":
      return "https";
    case "url":
      return listener.redirect?.url ? `url: ${listener.redirect.url}` : "url";
    default:
      return "disabled";
  }
}

function listenerRuntimeMeaning(listener: ListenerDraft): string {
  const tls = listenerTLSMode(listener);
  const redirect = listenerRedirectMode(listener);
  if (redirect === "https") {
    return "HTTP redirect to matching HTTPS URL";
  }
  if (redirect === "url") {
    return `HTTP redirect to ${listener.redirect?.url || "configured URL"}`;
  }
  if (tls === "autocert") {
    return "HTTPS with ACME-managed certificates";
  }
  if (tls === "cert") {
    return "HTTPS with configured certificate data";
  }
  return "Plain HTTP listener";
}

function listenerMuxLabel(listener: ListenerDraft): string {
  const muxes = listener.muxes?.filter((mux) => mux.trim() !== "") ?? [];
  return muxes.length === 0 ? defaultMuxName : muxes.join(", ");
}

function listenerMuxInput(listener: ListenerDraft): string {
  return listener.muxes?.join(", ") ?? "";
}

function setListenerMuxes(listener: ListenerDraft, value: string): ListenerDraft {
  const muxes = value.split(",").map((mux) => mux.trim()).filter((mux) => mux !== "");
  const next = cloneListener(listener);
  if (muxes.length === 0) {
    delete next.muxes;
  } else {
    next.muxes = muxes;
  }
  return next;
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

function routeEditorDraft(config: ConfigDraft, muxName: string, mode: RouteEditorMode, index: number | null): RouteDraft {
  if (mode === "create" || index == null) {
    return defaultRoute();
  }
  return forceNasshRootPath(cloneRoute(muxRouteMapping(config, muxName)[index] ?? defaultRoute()));
}

function listenerEditorDraft(config: ConfigDraft, mode: ListenerEditorMode, index: number | null): ListenerDraft {
  if (mode === "create" || index == null) {
    return defaultListener();
  }
  return cloneListener(config.listeners?.[index] ?? defaultListener());
}

function ListenerEditorDrawer(props: {
  config: ConfigDraft;
  mode: ListenerEditorMode;
  index: number | null;
  onCancel: () => void;
  onSave: (config: ConfigDraft) => void;
}) {
  const [listener, setListener] = React.useState<ListenerDraft>(() => listenerEditorDraft(props.config, props.mode, props.index));
  const tlsMode = listenerTLSMode(listener);
  const redirectMode = listenerRedirectMode(listener);

  React.useEffect(() => {
    setListener(listenerEditorDraft(props.config, props.mode, props.index));
  }, [props.config, props.index, props.mode]);

  const saveListener = () => {
    const nextConfig = props.mode === "create"
      ? appendListener(props.config, listener)
      : replaceListener(props.config, props.index ?? 0, listener);
    props.onSave(nextConfig);
  };

  return (
    <Drawer
      opened
      onClose={props.onCancel}
      title={props.mode === "create" ? "Add listener" : `Edit listener ${(props.index ?? 0) + 1}`}
      position="right"
      size="lg"
    >
      <Stack gap="md">
        <SimpleGrid cols={{ base: 1, sm: 2 }}>
          <TextInput
            label="Name"
            placeholder="public-http"
            value={listener.name ?? ""}
            onChange={(event) => setListener(setListenerString(listener, "name", event.currentTarget.value))}
          />
          <TextInput
            label="Bind address"
            placeholder="127.0.0.1:8080"
            value={listener.bind ?? ""}
            onChange={(event) => setListener(setListenerString(listener, "bind", event.currentTarget.value))}
          />
        </SimpleGrid>
        <TextInput
          label="Muxes"
          placeholder={defaultMuxName}
          value={listenerMuxInput(listener)}
          onChange={(event) => setListener(setListenerMuxes(listener, event.currentTarget.value))}
        />

        <Divider label="TLS" />
        <Select
          label="TLS mode"
          allowDeselect={false}
          value={tlsMode}
          data={listenerTLSOptions}
          onChange={(value) => setListener(setListenerTLSMode(listener, (value as ListenerTLSMode | null) ?? "disabled"))}
        />
        {tlsMode === "cert" ? (
          <Stack gap="sm">
            <Textarea
              label="Certificate data"
              autosize
              minRows={4}
              value={listener.tls?.certdata ?? ""}
              onChange={(event) => setListener(setNestedOptionalString(listener, "tls", "certdata", event.currentTarget.value))}
            />
            <Textarea
              label="Certificate key"
              autosize
              minRows={4}
              value={listener.tls?.certkey ?? ""}
              onChange={(event) => setListener(setNestedOptionalString(listener, "tls", "certkey", event.currentTarget.value))}
            />
          </Stack>
        ) : null}
        {tlsMode === "autocert" ? (
          <SimpleGrid cols={{ base: 1, sm: 2 }}>
            <TextInput
              label="Autocert cache"
              placeholder="/var/cache/enproxy/acme"
              value={listener.autocert?.cache ?? ""}
              onChange={(event) => setListener(setNestedOptionalString(listener, "autocert", "cache", event.currentTarget.value))}
            />
            <TextInput
              label="Autocert domains"
              placeholder="example.com, app.example.com"
              value={listenerAutocertDomains(listener)}
              onChange={(event) => setListener(setListenerAutocertDomains(listener, event.currentTarget.value))}
            />
          </SimpleGrid>
        ) : null}

        <Divider label="Redirect" />
        <Select
          label="Redirect mode"
          allowDeselect={false}
          value={redirectMode}
          data={listenerRedirectOptions}
          onChange={(value) => setListener(setListenerRedirectMode(listener, (value as ListenerRedirectMode | null) ?? "disabled"))}
        />
        {redirectMode === "url" ? (
          <TextInput
            label="Redirect URL"
            placeholder="https://example.com"
            value={listener.redirect?.url ?? ""}
            onChange={(event) => setListener(setNestedOptionalString(listener, "redirect", "url", event.currentTarget.value))}
          />
        ) : null}

        <Divider label="Advanced server settings" />
        <SimpleGrid cols={{ base: 1, sm: 2 }}>
          <TextInput
            label="Read timeout"
            placeholder="30s"
            value={listener.server?.readtimeout ?? ""}
            onChange={(event) => setListener(setNestedOptionalString(listener, "server", "readtimeout", event.currentTarget.value))}
          />
          <TextInput
            label="Read header timeout"
            placeholder="10s"
            value={listener.server?.readheadertimeout ?? ""}
            onChange={(event) => setListener(setNestedOptionalString(listener, "server", "readheadertimeout", event.currentTarget.value))}
          />
          <TextInput
            label="Write timeout"
            placeholder="30s"
            value={listener.server?.writetimeout ?? ""}
            onChange={(event) => setListener(setNestedOptionalString(listener, "server", "writetimeout", event.currentTarget.value))}
          />
          <TextInput
            label="Idle timeout"
            placeholder="2m"
            value={listener.server?.idletimeout ?? ""}
            onChange={(event) => setListener(setNestedOptionalString(listener, "server", "idletimeout", event.currentTarget.value))}
          />
          <TextInput
            label="Max header bytes"
            placeholder="1048576"
            value={listener.server?.maxheaderbytes == null ? "" : String(listener.server.maxheaderbytes)}
            onChange={(event) => setListener(setListenerServerMaxHeaderBytes(listener, event.currentTarget.value))}
          />
        </SimpleGrid>

        <Group justify="flex-end">
          <Button variant="subtle" onClick={props.onCancel}>
            Cancel
          </Button>
          <Button onClick={saveListener}>
            Save listener
          </Button>
        </Group>
      </Stack>
    </Drawer>
  );
}

function RouteEditorDrawer(props: {
  config: ConfigDraft;
  muxName: string;
  muxNames: string[];
  mode: RouteEditorMode;
  index: number | null;
  onCancel: () => void;
  onSave: (config: ConfigDraft) => void;
}) {
  const [newModuleName, setNewModuleName] = React.useState("");
  const [creatingModule, setCreatingModule] = React.useState(false);
  const [workingConfig, setWorkingConfig] = React.useState<ConfigDraft>(props.config);
  const [routeMux, setRouteMux] = React.useState(props.muxName);
  const [route, setRoute] = React.useState<RouteDraft>(() => routeEditorDraft(props.config, props.muxName, props.mode, props.index));
  const kind = targetKind(route);
  const selectedModule = route.module?.trim() || "";
  const selectedInstanceName = selectedModule || defaultModuleName;

  React.useEffect(() => {
    setWorkingConfig(cloneConfig(props.config));
    setRouteMux(props.muxName);
    setRoute(routeEditorDraft(props.config, props.muxName, props.mode, props.index));
    setNewModuleName("");
    setCreatingModule(false);
  }, [props.config, props.index, props.mode, props.muxName]);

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
    let nextConfig: ConfigDraft;
    if (props.mode === "create" || props.mode === "copy") {
      nextConfig = appendRoute(workingConfig, routeMux, route);
    } else if (routeMux === props.muxName) {
      nextConfig = replaceRoute(workingConfig, props.muxName, props.index ?? 0, route);
    } else {
      nextConfig = moveRoute(workingConfig, props.muxName, props.index ?? 0, routeMux, route);
    }
    props.onSave(nextConfig);
  };

  return (
    <Drawer
      opened
      onClose={props.onCancel}
      title={props.mode === "create" ? "Add route" : props.mode === "copy" ? "Copy route" : `Edit route ${(props.index ?? 0) + 1}`}
      position="right"
      size="lg"
    >
      <Stack gap="md">
        <Alert color="blue" variant="light" title="What this route does">
          A route says: when an incoming HTTP request matches this host and path, handle it with the
          selected handler below. Saving here updates the config draft; use "apply to runtime" when
          you want the running proxy to use the draft.
        </Alert>

        <Select
          label="Mux"
          allowDeselect={false}
          value={routeMux}
          data={props.muxNames.map((name) => ({ value: name, label: name }))}
          onChange={(value) => setRouteMux(value ?? props.muxName)}
        />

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
  const [listenerEditor, setListenerEditor] = React.useState<{ mode: ListenerEditorMode; index: number | null } | null>(null);
  const [selectedMux, setSelectedMux] = React.useState(defaultMuxName);
  const [newMuxName, setNewMuxName] = React.useState("");

  if (props.config == null) {
    return (
      <Alert color="yellow" title="Graphical editor unavailable">
        {props.error || "The current text draft is not valid JSON. Validate or refresh the config before using the graphical editor."}
      </Alert>
    );
  }

  const config = props.config;
  const listeners = config.listeners ?? [];
  const names = muxNames(config);
  const activeMux = names.includes(selectedMux) ? selectedMux : defaultMuxName;
  const mapping = muxRouteMapping(config, activeMux);

  return (
    <Stack gap="md">
      <Group justify="space-between" align="flex-start">
        <Stack gap={2}>
          <Title order={4}>Muxes</Title>
          <Text c="dimmed" size="sm">
            Editing {names.length} mux{names.length === 1 ? "" : "es"}.
          </Text>
        </Stack>
      </Group>

      <Table.ScrollContainer minWidth={760}>
        <Table verticalSpacing="sm">
          <Table.Thead>
            <Table.Tr>
              <Table.Th>Name</Table.Th>
              <Table.Th>Routes</Table.Th>
              <Table.Th>Actions</Table.Th>
            </Table.Tr>
          </Table.Thead>
          <Table.Tbody>
            {names.map((name) => (
              <Table.Tr key={name}>
                <Table.Td>
                  <Group gap="xs">
                    <Badge variant={name === activeMux ? "filled" : "light"}>{name}</Badge>
                    {name === defaultMuxName && config.mapping != null ? <Text size="xs" c="dimmed">legacy mapping</Text> : null}
                  </Group>
                </Table.Td>
                <Table.Td>{muxRouteMapping(config, name).length}</Table.Td>
                <Table.Td>
                  <Group gap="xs">
                    <Button variant="light" size="xs" onClick={() => setSelectedMux(name)}>
                      Select
                    </Button>
                    <Button
                      variant="subtle"
                      size="xs"
                      onClick={() => {
                        const copyName = uniqueMuxName(config, `${name}-copy`);
                        props.onChange(duplicateMux(config, name, copyName));
                        setSelectedMux(copyName);
                      }}
                    >
                      Duplicate
                    </Button>
                    {name !== defaultMuxName ? (
                      <>
                        <Button
                          variant="subtle"
                          size="xs"
                          onClick={() => {
                            const renamed = window.prompt("Rename mux", name)?.trim() ?? "";
                            if (renamed !== "") {
                              props.onChange(renameMux(config, name, renamed));
                              setSelectedMux(renamed);
                            }
                          }}
                        >
                          Rename
                        </Button>
                        <Button
                          color="red"
                          variant="subtle"
                          size="xs"
                          onClick={() => {
                            props.onChange(removeMux(config, name));
                            if (activeMux === name) {
                              setSelectedMux(defaultMuxName);
                            }
                          }}
                        >
                          Delete
                        </Button>
                      </>
                    ) : null}
                  </Group>
                </Table.Td>
              </Table.Tr>
            ))}
          </Table.Tbody>
        </Table>
      </Table.ScrollContainer>

      <Group align="end">
        <TextInput
          label="New mux"
          placeholder="public"
          value={newMuxName}
          onChange={(event) => setNewMuxName(event.currentTarget.value)}
        />
        <Button
          variant="light"
          onClick={() => {
            const muxName = newMuxName.trim();
            if (muxName === "") {
              return;
            }
            props.onChange(addMux(config, muxName));
            setSelectedMux(muxName);
            setNewMuxName("");
          }}
        >
          Add mux
        </Button>
      </Group>

      <Group justify="space-between" align="flex-start">
        <Stack gap={2}>
          <Title order={4}>Listeners</Title>
          <Text c="dimmed" size="sm">
            Editing {listeners.length} draft listener{listeners.length === 1 ? "" : "s"}.
          </Text>
        </Stack>
      </Group>

      {listeners.length === 0 ? (
        <Paper p="lg" withBorder radius="lg">
          <Text c="dimmed">No listeners in this draft.</Text>
        </Paper>
      ) : (
        <Table.ScrollContainer minWidth={980}>
          <Table verticalSpacing="sm">
            <Table.Thead>
              <Table.Tr>
                <Table.Th>Name</Table.Th>
                <Table.Th>Bind</Table.Th>
                <Table.Th>Muxes</Table.Th>
                <Table.Th>TLS mode</Table.Th>
                <Table.Th>Redirect mode</Table.Th>
                <Table.Th>Runtime meaning</Table.Th>
                <Table.Th>Actions</Table.Th>
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {listeners.map((listener, index) => (
                <Table.Tr key={`${String(index)}:${listener.name ?? ""}:${listener.bind ?? ""}`}>
                  <Table.Td>
                    <Stack gap={2}>
                      <Text fw={600}>{listenerTitle(listener, index)}</Text>
                      <Text size="xs" c="dimmed">Listener {index + 1}</Text>
                    </Stack>
                  </Table.Td>
                  <Table.Td><Code>{listener.bind || "not set"}</Code></Table.Td>
                  <Table.Td><Code>{listenerMuxLabel(listener)}</Code></Table.Td>
                  <Table.Td><Badge variant="light">{listenerTLSLabel(listener)}</Badge></Table.Td>
                  <Table.Td><Badge color={listenerRedirectMode(listener) === "disabled" ? "gray" : "teal"} variant="light">{listenerRedirectLabel(listener)}</Badge></Table.Td>
                  <Table.Td>{listenerRuntimeMeaning(listener)}</Table.Td>
                  <Table.Td>
                    <Group gap="xs">
                      <Button variant="light" size="xs" onClick={() => setListenerEditor({ mode: "edit", index })}>
                        Edit
                      </Button>
                      <Button
                        color="red"
                        variant="subtle"
                        size="xs"
                        onClick={() => {
                          props.onChange(removeListener(config, index));
                          if (listenerEditor?.mode === "edit" && listenerEditor.index === index) {
                            setListenerEditor(null);
                          }
                        }}
                      >
                        Delete
                      </Button>
                    </Group>
                  </Table.Td>
                </Table.Tr>
              ))}
            </Table.Tbody>
          </Table>
        </Table.ScrollContainer>
      )}

      <Group justify="flex-end">
        <Button
          onClick={() => {
            setListenerEditor({ mode: "create", index: null });
          }}
        >
          Add listener
        </Button>
      </Group>

      <Group justify="space-between" align="flex-start">
        <Stack gap={2}>
          <Title order={4}>Routes</Title>
          <Text c="dimmed" size="sm">
            Editing {mapping.length} draft route{mapping.length === 1 ? "" : "s"} in <Code>{activeMux}</Code>.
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
                        <Button variant="subtle" size="xs" onClick={() => setEditor({ mode: "copy", index })}>
                          Copy
                        </Button>
                        <Button
                          color="red"
                          variant="subtle"
                          size="xs"
                          onClick={() => {
                            props.onChange(removeRoute(config, activeMux, index));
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
          muxName={activeMux}
          muxNames={names}
          mode={editor.mode}
          index={editor.index}
          onCancel={() => setEditor(null)}
          onSave={(nextConfig) => {
            props.onChange(nextConfig);
            setEditor(null);
          }}
        />
      ) : null}

      {listenerEditor != null ? (
        <ListenerEditorDrawer
          config={config}
          mode={listenerEditor.mode}
          index={listenerEditor.index}
          onCancel={() => setListenerEditor(null)}
          onSave={(nextConfig) => {
            props.onChange(nextConfig);
            setListenerEditor(null);
          }}
        />
      ) : null}
    </Stack>
  );
}
