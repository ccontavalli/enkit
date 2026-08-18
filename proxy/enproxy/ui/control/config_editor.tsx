import * as React from "react";
import {
  Accordion,
  Alert,
  Badge,
  Box,
  Button,
  Code,
  Divider,
  Drawer,
  Group,
  NavLink,
  Paper,
  Radio,
  Select,
  SimpleGrid,
  Stack,
  Switch,
  Table,
  Tabs,
  Text,
  Textarea,
  TextInput,
  Title,
} from "@mantine/core";

type TargetKind = "proxy" | "nassh" | "metrics" | "control" | "authentication";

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

type AuthenticationTargetDraft = {
  productname?: string;
  badge?: string;
  logourl?: string;
  brandheading?: string;
  branddescription?: string;
  formheading?: string;
  formdescription?: string;
};

type TargetDraft = {
  proxy?: ProxyDraft;
  nassh?: NasshDraft;
  metrics?: Record<string, never>;
  control?: ControlDraft;
  authentication?: AuthenticationTargetDraft;
};

type RouteDraft = {
  name?: string;
  from?: HostPathDraft;
  auth?: string;
  policy?: string;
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

type PolicyDraft = {
  rules?: string[];
};

type AuthenticationModuleDraft = Record<string, unknown> & {
  hosted?: Record<string, unknown>;
  external?: Record<string, unknown>;
  policy?: string;
  authorized?: string[];
};

type ConfigDraft = {
  proxymodules?: Record<string, ProxyDraft>;
  nasshmodules?: Record<string, NasshDraft>;
  metricsmodules?: Record<string, Record<string, never>>;
  controlmodules?: Record<string, Record<string, never>>;
  authenticationmodules?: Record<string, AuthenticationModuleDraft>;
  policies?: Record<string, PolicyDraft>;
  listeners?: ListenerDraft[];
  mapping?: RouteDraft[];
  muxes?: Record<string, MuxDraft>;
  domains?: string[];
};

type ParseConfigResult = {
  config: ConfigDraft | null;
  error: string;
};

type ConfigEditorProps = {
  config: ConfigDraft | null;
  error: string;
  onChange: (config: ConfigDraft) => void;
  readOnly?: boolean;
};

type ModuleMapField =
  | "proxymodules"
  | "nasshmodules"
  | "metricsmodules"
  | "controlmodules"
  | "authenticationmodules";
type ModuleMapDraft = Record<string, Record<string, unknown>>;
type ConfigModuleMaps = Record<ModuleMapField, ModuleMapDraft | undefined>;
type ListenerEditorMode = "create" | "edit";
type ListenerTLSMode = "disabled" | "cert" | "autocert";
type ListenerRedirectMode = "disabled" | "https" | "url";
type RouteEditorMode = "create" | "edit" | "copy";
type ConfigEditorSection =
  | "overview"
  | "authentication"
  | "policies"
  | "handlers"
  | "muxes"
  | "listeners"
  | "routes"
  | "domains";

const implicitInstanceValue = "__default__";
const defaultModuleName = "default";
const defaultMuxName = "default";

type ConfigEditorDrawerProps = {
  children: React.ReactNode;
  onClose: () => void;
  opened: boolean;
  size: NonNullable<React.ComponentProps<typeof Drawer>["size"]>;
  title: React.ReactNode;
};

function ConfigEditorDrawer({ children, onClose, opened, size, title }: ConfigEditorDrawerProps) {
  return (
    <Drawer
      opened={opened}
      onClose={onClose}
      position="right"
      size={size}
      title={title}
      transitionProps={{ duration: 220, timingFunction: "ease-out", transition: "slide-left" }}
    >
      {children}
    </Drawer>
  );
}

const moduleFieldByKind: Record<TargetKind, ModuleMapField> = {
  proxy: "proxymodules",
  nassh: "nasshmodules",
  metrics: "metricsmodules",
  control: "controlmodules",
  authentication: "authenticationmodules",
};

const kindOptions: Array<{ value: TargetKind; label: string }> = [
  { value: "proxy", label: "Reverse proxy" },
  { value: "nassh", label: "NASSH relay" },
  { value: "metrics", label: "Metrics" },
  { value: "control", label: "Control UI/API" },
  { value: "authentication", label: "Authentication UI" },
];

const editorSectionOptions: Array<{ value: ConfigEditorSection; label: string }> = [
  { value: "overview", label: "Overview" },
  { value: "authentication", label: "Authentication modules" },
  { value: "policies", label: "Policies" },
  { value: "handlers", label: "Handler instances" },
  { value: "muxes", label: "Muxes" },
  { value: "listeners", label: "Listeners" },
  { value: "routes", label: "Routes" },
  { value: "domains", label: "Domains" },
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
  {
    value: "authentication",
    label: "Authentication UI",
    description: "Serve a hosted sign-in page and its authentication API.",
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
  if (route.target?.authentication != null) {
    return "authentication";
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
  if (route.auth === "public") {
    return "public";
  }
  return route.auth?.trim() || "default";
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
    case "authentication":
      return route.target?.authentication?.productname || "Hosted sign-in";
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

function cloneAuthenticationModule(module: AuthenticationModuleDraft): AuthenticationModuleDraft {
  return JSON.parse(JSON.stringify(module)) as AuthenticationModuleDraft;
}

function mapEveryRoute(config: ConfigDraft, update: (route: RouteDraft) => RouteDraft): ConfigDraft {
  const next = cloneConfig(config);
  if (next.mapping != null) {
    next.mapping = next.mapping.map(update);
  }
  if (next.muxes != null) {
    for (const mux of Object.values(next.muxes)) {
      if (mux.mapping != null) {
        mux.mapping = mux.mapping.map(update);
      }
    }
  }
  return next;
}

export function renameAuthenticationModule(config: ConfigDraft, from: string, to: string): ConfigDraft {
  const target = to.trim();
  if (target === "" || target === from || config.authenticationmodules?.[target] != null) {
    return config;
  }
  let next = mapEveryRoute(config, (route) => {
    const updated = { ...route };
    const kind = targetKind(route);
    const auth = route.auth?.trim() ?? "";
    const module = route.module?.trim() ?? "";
    if (
      auth === from ||
      (from === defaultModuleName && kind !== "authentication" && (auth === "" || auth === "required"))
    ) {
      updated.auth = target;
    }
    if (
      kind === "authentication" &&
      (module === from || (from === defaultModuleName && module === ""))
    ) {
      updated.module = target;
    }
    return updated;
  });
  const modules = { ...(next.authenticationmodules ?? {}) };
  modules[target] = cloneAuthenticationModule(modules[from] ?? {});
  delete modules[from];
  next = { ...next, authenticationmodules: modules };
  return next;
}

export function authenticationModuleReferences(config: ConfigDraft, name: string): string[] {
  const references: string[] = [];
  const inspect = (route: RouteDraft, label: string) => {
    const kind = targetKind(route);
    const auth = route.auth?.trim() ?? "";
    const module = route.module?.trim() ?? "";
    const protectsRoute = auth === name || (
      name === defaultModuleName &&
      kind !== "authentication" &&
      (auth === "" || auth === "required")
    );
    const mountsAuthentication = kind === "authentication" && (
      module === name || (name === defaultModuleName && module === "")
    );
    if (protectsRoute || mountsAuthentication) {
      references.push(label);
    }
  };
  (config.mapping ?? []).forEach((route, index) => inspect(route, `default route ${index + 1}`));
  for (const [muxName, mux] of Object.entries(config.muxes ?? {})) {
    (mux.mapping ?? []).forEach((route, index) => inspect(route, `${muxName} route ${index + 1}`));
  }
  return references;
}

export function renamePolicy(config: ConfigDraft, from: string, to: string): ConfigDraft {
  const target = to.trim();
  if (target === "" || target === from || config.policies?.[target] != null) {
    return config;
  }
  let next = mapEveryRoute(config, (route) => {
    if (route.policy === from || (
      from === defaultModuleName &&
      targetKind(route) !== "authentication" &&
      (route.policy?.trim() ?? "") === "" &&
      (route.auth?.trim() ?? "") !== "public"
    )) {
      return { ...route, policy: target };
    }
    return route;
  });
  const policies = { ...(next.policies ?? {}) };
  policies[target] = { ...(policies[from] ?? {}) };
  delete policies[from];
  const authenticationmodules = { ...(next.authenticationmodules ?? {}) };
  for (const [name, module] of Object.entries(authenticationmodules)) {
    if (module.policy === from) {
      authenticationmodules[name] = { ...module, policy: target };
    }
  }
  next = { ...next, policies, authenticationmodules };
  return next;
}

export function policyReferences(config: ConfigDraft, name: string): string[] {
  const references: string[] = [];
  const inspect = (route: RouteDraft, label: string) => {
    if (route.policy === name || (
      name === defaultModuleName &&
      targetKind(route) !== "authentication" &&
      (route.policy?.trim() ?? "") === "" &&
      (route.auth?.trim() ?? "") !== "public"
    )) {
      references.push(label);
    }
  };
  (config.mapping ?? []).forEach((route, index) => inspect(route, `default route ${index + 1}`));
  for (const [muxName, mux] of Object.entries(config.muxes ?? {})) {
    (mux.mapping ?? []).forEach((route, index) => inspect(route, `${muxName} route ${index + 1}`));
  }
  for (const [moduleName, module] of Object.entries(config.authenticationmodules ?? {})) {
    if (module.policy === name) {
      references.push(`authentication module ${moduleName}`);
    }
  }
  return references;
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
  for (const [name, module] of Object.entries(modules)) {
    if (
      name.trim() !== "" &&
      (kind !== "authentication" || isHostedAuthenticationModule(module))
    ) {
      names.add(name);
    }
  }
  const currentName = current?.trim() ?? "";
  if (
    currentName !== "" &&
    (kind !== "authentication" || isHostedAuthenticationModule(modules[currentName]))
  ) {
    names.add(currentName);
  }
  return [...names].sort((a, b) => a.localeCompare(b));
}

function isHostedAuthenticationModule(module: Record<string, unknown> | undefined): boolean {
  const hosted = module?.["hosted"];
  return hosted != null && typeof hosted === "object" && !Array.isArray(hosted);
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

function setRouteString(
  route: RouteDraft,
  field: "name" | "module" | "auth" | "policy",
  value: string,
): RouteDraft {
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
    delete next.policy;
  } else if (value === implicitInstanceValue) {
    delete next.auth;
  } else {
    next.auth = value;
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
    case "authentication":
      next.target = { authentication: {} };
      next.auth = "public";
      delete next.policy;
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

function setAuthenticationTargetString(
  route: RouteDraft,
  field: keyof AuthenticationTargetDraft,
  value: string,
): RouteDraft {
  const target = setOptionalString(
    { ...(route.target?.authentication ?? {}) },
    field,
    value,
  );
  return { ...route, target: { authentication: target } as TargetDraft };
}

function instanceValue(route: RouteDraft): string {
  return route.module?.trim() || implicitInstanceValue;
}

function instanceSelectData(config: ConfigDraft, kind: TargetKind, route: RouteDraft) {
  return [
    { value: implicitInstanceValue, label: defaultModuleName },
    ...sortedModuleNames(config, kind, route.module).map((name) => ({ value: name, label: name })),
  ];
}

function authenticationSelectData(config: ConfigDraft, route: RouteDraft) {
  const names = new Set(Object.keys(config.authenticationmodules ?? {}));
  if (route.auth != null && route.auth !== "public") {
    names.add(route.auth);
  }
  names.delete(defaultModuleName);
  return [
    { value: "public", label: "Public" },
    { value: implicitInstanceValue, label: "Default authentication" },
    ...[...names].sort().map((name) => ({ value: name, label: name })),
  ];
}

function policySelectData(config: ConfigDraft, route: RouteDraft) {
  const names = new Set(Object.keys(config.policies ?? {}));
  if (route.policy != null) {
    names.add(route.policy);
  }
  const hasDefault = config.policies?.[defaultModuleName] != null;
  if (hasDefault) {
    names.delete(defaultModuleName);
  }
  return [
    {
      value: implicitInstanceValue,
      label: hasDefault
        ? policyOptionLabel(config, route, defaultModuleName, "Default policy")
        : "Any authenticated identity",
    },
    ...[...names].sort().map((name) => ({
      value: name,
      label: policyOptionLabel(config, route, name, name),
    })),
  ];
}

const destinationMatcherKinds = ["dest-ip", "dest-domain", "dest-port", "dest-protocol"];

function policyDestinationMatchers(policy: PolicyDraft | undefined): string[] {
  const used = new Set((policy?.rules ?? []).map((rule) => parseRuleParts(rule).kind));
  return destinationMatcherKinds.filter((kind) => used.has(kind));
}

function proxyBackend(config: ConfigDraft, route: RouteDraft): string {
  const routeBackend = route.target?.proxy?.to?.trim() ?? "";
  if (routeBackend !== "") {
    return routeBackend;
  }
  const moduleName = route.module?.trim() || defaultModuleName;
  return config.proxymodules?.[moduleName]?.to?.trim() ?? "";
}

function isIPLiteral(hostname: string): boolean {
  const unbracketed = hostname.replace(/^\[|\]$/g, "");
  if (unbracketed.includes(":")) {
    return true;
  }
  const octets = unbracketed.split(".");
  return octets.length === 4 && octets.every((octet) => {
    if (!/^\d{1,3}$/.test(octet)) {
      return false;
    }
    const value = Number(octet);
    return value >= 0 && value <= 255;
  });
}

function routeAuthorizationIssueForPolicy(
  config: ConfigDraft,
  route: RouteDraft,
  policyName: string,
): string {
  const matchers = policyDestinationMatchers(config.policies?.[policyName]);
  if (matchers.length === 0 || targetKind(route) === "nassh") {
    return "";
  }
  const kind = targetKind(route);
  if (kind !== "proxy") {
    return `${targetLabel(kind)} routes do not provide the destination required by ${matchers.join(", ")}.`;
  }
  const backend = proxyBackend(config, route);
  let destination: URL;
  try {
    destination = new URL(backend);
  } catch {
    return `Set a valid backend URL before using ${matchers.join(", ")}.`;
  }
  if (destination.hostname === "") {
    return `Set a backend URL with a hostname before using ${matchers.join(", ")}.`;
  }
  if (matchers.includes("dest-port") && destination.port === "" &&
      destination.protocol !== "http:" && destination.protocol !== "https:") {
    return "dest-port requires an explicit backend port, or an HTTP/HTTPS backend.";
  }
  if (matchers.includes("dest-ip") && !isIPLiteral(destination.hostname)) {
    return "dest-ip cannot be used with a hostname HTTP backend. Use dest-domain or configure an IP-literal backend.";
  }
  return "";
}

export function routeAuthorizationIssue(config: ConfigDraft, route: RouteDraft): string {
  if (route.auth === "public" || targetKind(route) === "authentication") {
    return "";
  }
  const policyName = route.policy?.trim() || defaultModuleName;
  if (config.policies?.[policyName] == null) {
    return "";
  }
  return routeAuthorizationIssueForPolicy(config, route, policyName);
}

function policyOptionLabel(
  config: ConfigDraft,
  route: RouteDraft,
  policyName: string,
  label: string,
): string {
  return routeAuthorizationIssueForPolicy(config, route, policyName) === ""
    ? label
    : `${label} (not supported by this target)`;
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

function ListenerEditorContent(props: {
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
  );
}

function RouteEditorContent(props: {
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
  const newModuleTargetName = newModuleName.trim();
  const newModuleNameCollision = newModuleTargetName !== "" &&
    moduleMap(workingConfig, kind)[newModuleTargetName] != null;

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
  const updateRouteKind = (nextKind: TargetKind) => {
    setCreatingModule(false);
    setNewModuleName("");
    updateRoute(setRouteKind(route, nextKind));
  };
  const createModule = () => {
    const name = newModuleTargetName;
    if (name === "" || newModuleNameCollision) {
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
  const selectedPolicy = route.policy?.trim() ?? "";
  const missingNasshPolicy = kind === "nassh" &&
    route.auth !== "public" &&
    workingConfig.policies?.[selectedPolicy || defaultModuleName] == null;
  const authorizationIssue = routeAuthorizationIssue(workingConfig, route);

  return (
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
          <SimpleGrid cols={{ base: 1, sm: 2 }}>
            <Select
              label="Authentication"
              description={
                kind === "authentication"
                  ? "Authentication UI routes are always public."
                  : "Select which credential issuer protects this route."
              }
              allowDeselect={false}
              disabled={kind === "authentication"}
              value={
                kind === "authentication" || route.auth === "public"
                  ? "public"
                  : route.auth?.trim() || implicitInstanceValue
              }
              data={authenticationSelectData(workingConfig, route)}
              onChange={(value) => updateRoute(setRouteAuth(route, value ?? implicitInstanceValue))}
            />
            <Select
              label="Policy"
              description={kind === "nassh"
                ? "NASSH requires a policy. An omitted selection uses the named default policy."
                : "Optionally restrict which authenticated identities may use this route. An omitted selection uses the named default policy when present."}
              allowDeselect={false}
              disabled={route.auth === "public" || kind === "authentication"}
              value={route.policy?.trim() === defaultModuleName ? implicitInstanceValue : route.policy?.trim() || implicitInstanceValue}
              data={policySelectData(workingConfig, route)}
              onChange={(value) => updateRoute(setRouteString(
                route,
                "policy",
                value === implicitInstanceValue ? "" : value ?? "",
              ))}
            />
          </SimpleGrid>
        </Stack>
        {missingNasshPolicy ? (
          <Alert color="red" variant="light">Create a default policy or select a named policy before saving this protected NASSH route.</Alert>
        ) : null}
        {authorizationIssue !== "" ? (
          <Alert color="red" variant="light" title="Policy is not compatible with this target">
            {authorizationIssue}
          </Alert>
        ) : null}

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
          onChange={(value) => updateRouteKind(value as TargetKind)}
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
            description="Hostname advertised to NASSH clients. This does not create a route; add a route with that hostname if enproxy serves the relay locally. If empty, the selected handler instance provides the value."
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
        {kind === "authentication" ? (
          <Stack gap="sm">
            <Alert color="teal" variant="light">
              This public route serves the reusable sign-in UI, gRPC-Web API, and OAuth callbacks
              for the selected hosted authentication instance.
            </Alert>
            <SimpleGrid cols={{ base: 1, sm: 2 }}>
              <TextInput
                label="Product name"
                value={route.target?.authentication?.productname ?? ""}
                onChange={(event) => updateRoute(setAuthenticationTargetString(
                  route,
                  "productname",
                  event.currentTarget.value,
                ))}
              />
              <TextInput
                label="Badge"
                value={route.target?.authentication?.badge ?? ""}
                onChange={(event) => updateRoute(setAuthenticationTargetString(
                  route,
                  "badge",
                  event.currentTarget.value,
                ))}
              />
              <TextInput
                label="Logo URL"
                value={route.target?.authentication?.logourl ?? ""}
                onChange={(event) => updateRoute(setAuthenticationTargetString(
                  route,
                  "logourl",
                  event.currentTarget.value,
                ))}
              />
              <TextInput
                label="Brand heading"
                value={route.target?.authentication?.brandheading ?? ""}
                onChange={(event) => updateRoute(setAuthenticationTargetString(
                  route,
                  "brandheading",
                  event.currentTarget.value,
                ))}
              />
              <TextInput
                label="Brand description"
                value={route.target?.authentication?.branddescription ?? ""}
                onChange={(event) => updateRoute(setAuthenticationTargetString(
                  route,
                  "branddescription",
                  event.currentTarget.value,
                ))}
              />
              <TextInput
                label="Form heading"
                value={route.target?.authentication?.formheading ?? ""}
                onChange={(event) => updateRoute(setAuthenticationTargetString(
                  route,
                  "formheading",
                  event.currentTarget.value,
                ))}
              />
            </SimpleGrid>
            <Textarea
              label="Form description"
              value={route.target?.authentication?.formdescription ?? ""}
              onChange={(event) => updateRoute(setAuthenticationTargetString(
                route,
                "formdescription",
                event.currentTarget.value,
              ))}
            />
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
          {creatingModule || kind === "authentication" ? null : (
            <Button variant="light" mt={25} onClick={() => setCreatingModule(true)}>
              Create instance
            </Button>
          )}
        </Group>

        {creatingModule && kind !== "authentication" ? (
          <Group align="end" grow>
            <TextInput
              label="New handler instance name"
              description="Required; it must be unique for this handler kind."
              required
              placeholder={`${kind}-instance`}
              value={newModuleName}
              error={newModuleNameCollision ? "A handler instance with this name already exists." : undefined}
              onChange={(event) => setNewModuleName(event.currentTarget.value)}
            />
            <Button
              variant="light"
              disabled={newModuleTargetName === "" || newModuleNameCollision}
              title={newModuleTargetName === "" ? "Enter an instance name first." : undefined}
              onClick={createModule}
            >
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
            description="Default hostname advertised to NASSH clients. It does not create a route; routes may override it above."
            placeholder="relay.example.com:443"
            value={workingConfig.nasshmodules?.[selectedInstanceName]?.relayhost ?? ""}
            onChange={(event) => setWorkingConfig((current) => updateInstanceField(current, "nasshmodules", selectedInstanceName, "relayhost", event.currentTarget.value))}
          />
        ) : null}
        {kind === "metrics" || kind === "control" || kind === "authentication" ? (
          <Alert color="gray" variant="light">
            {kind === "authentication"
              ? "Authentication UI routes can mount hosted modules configured in the Authentication modules section."
              : `${targetLabel(kind)} routes do not currently expose editable handler instance settings here.`}
          </Alert>
        ) : null}
        <Group justify="flex-end">
          <Button variant="subtle" onClick={props.onCancel}>
            Cancel
          </Button>
          <Button disabled={missingNasshPolicy || authorizationIssue !== ""} onClick={saveRoute}>
            Save route
          </Button>
        </Group>
    </Stack>
  );
}

type StructuredFieldKind =
  | "string"
  | "secret"
  | "number"
  | "boolean"
  | "list"
  | "multiline"
  | "byte-secret"
  | "byte-multiline";

type StructuredField = {
  path: string[];
  label: string;
  kind: StructuredFieldKind;
  description?: string;
  defaultValue?: boolean;
  required?: boolean;
};

const extractorFields: StructuredField[] = [
  { path: ["Version"], label: "Token version", kind: "number" },
  { path: ["BaseCookie"], label: "Base cookie", kind: "string" },
  { path: ["SymmetricKey"], label: "Token encryption key (base64)", kind: "secret" },
  { path: ["TokenVerifyingKey"], label: "Token verifying key (base64)", kind: "multiline" },
  { path: ["LoginTime"], label: "Login lifetime (nanoseconds)", kind: "number" },
  { path: ["MaxLoginTime"], label: "Maximum login age (nanoseconds)", kind: "number" },
];

const signingExtractorFields: StructuredField[] = [
  ...extractorFields,
  { path: ["TokenSigningKey"], label: "Token signing key (base64)", kind: "secret" },
];

const hostedPrimaryFields: StructuredField[] = [
  {
    path: ["publicurl"],
    label: "Public URL",
    kind: "string",
    required: true,
    description: "Browser-facing URL where this login UI is mounted, for example https://app.example/login/.",
  },
  {
    path: ["defaulttarget"],
    label: "Default target",
    kind: "string",
    description: "Where users go after a direct login when no target was requested. Defaults to /.",
  },
];

const hostedTargetFields: StructuredField[] = [
  {
    path: ["allowrelativetargets"],
    label: "Allow relative targets",
    kind: "boolean",
    defaultValue: true,
    description: "Allow return paths such as /dashboard on the same site.",
  },
  {
    path: ["allowedtargetregexps"],
    label: "Allowed absolute target expressions",
    kind: "list",
    description: "One regular expression per line. Use these only for approved absolute return URLs.",
  },
];

const hostedCookieFields: StructuredField[] = [
  {
    path: ["cookiedomain"],
    label: "Cookie domain",
    kind: "string",
    description: "Leave empty for a host-only session cookie.",
  },
  {
    path: ["cookiesecure"],
    label: "Secure cookies",
    kind: "boolean",
    defaultValue: true,
    description: "Require HTTPS when the browser sends authentication cookies.",
  },
];

const hostedEmailFields: StructuredField[] = [
  {
    path: ["emailcallbackurl"],
    label: "Email callback URL",
    kind: "string",
    description: "Optional override for the page that receives sign-in tokens; defaults to Public URL.",
  },
  {
    path: ["emailresendcooldown"],
    label: "Resend cooldown (nanoseconds)",
    kind: "number",
    description: "Minimum wait before sending another link to the same address; omit to use the server default.",
  },
];

const hostedOAuthFields: StructuredField[] = [
  {
    path: ["oauthbasepath"],
    label: "OAuth route base path",
    kind: "string",
    description: "Route prefix used for provider login and callback endpoints. Defaults to /login/oauth.",
  },
];

const googlePresentationFields: StructuredField[] = [
  { path: ["googledisplayname"], label: "Button label", kind: "string", description: "Defaults to Google." },
];

const githubPresentationFields: StructuredField[] = [
  { path: ["githubdisplayname"], label: "Button label", kind: "string", description: "Defaults to GitHub." },
];

const redirectPresentationFields: StructuredField[] = [
  { path: ["redirectdisplayname"], label: "Button label", kind: "string", description: "Defaults to Single Sign-On." },
  { path: ["redirectid"], label: "Method ID", kind: "string", description: "Stable API identifier; defaults to redirect." },
];

const emailConnectionFields: StructuredField[] = [
  { path: ["SmtpHost"], label: "SMTP host", kind: "string", description: "Mail server used to send sign-in links." },
  { path: ["SmtpPort"], label: "SMTP port", kind: "number", description: "Defaults to 587 when omitted." },
  { path: ["FromAddress"], label: "From address", kind: "string", description: "Sender address shown on sign-in messages." },
  { path: ["SmtpUser"], label: "SMTP user", kind: "string" },
  { path: ["SmtpPassword"], label: "SMTP password", kind: "secret" },
];

const emailAdvancedFields: StructuredField[] = [
  { path: ["SmtpPasswordFile"], label: "SMTP password file contents", kind: "byte-secret", description: "Alternative to SMTP password." },
  { path: ["LocalName"], label: "SMTP local name", kind: "string" },
  { path: ["TokenLifetime"], label: "Email token lifetime (nanoseconds)", kind: "number" },
  { path: ["SubjectTemplate"], label: "Subject template", kind: "byte-multiline" },
  { path: ["BodyHTMLTemplate"], label: "HTML body template", kind: "byte-multiline" },
  { path: ["BodyTextTemplate"], label: "Text body template", kind: "byte-multiline" },
  ...signingExtractorFields,
];

const providerCredentialFields: StructuredField[] = [
  { path: ["OauthSecretID"], label: "OAuth client ID", kind: "string" },
  { path: ["OauthSecretKey"], label: "OAuth client secret", kind: "secret" },
];

const providerAdvancedFields: StructuredField[] = [
  { path: ["OauthSecretJSON"], label: "OAuth secret JSON", kind: "byte-secret", description: "Alternative to entering the client ID and secret separately." },
  { path: ["OAuthFile"], label: "OAuth provider JSON", kind: "byte-multiline", description: "Optional custom OAuth endpoint configuration." },
  { path: ["AuthTime"], label: "OAuth attempt lifetime (nanoseconds)", kind: "number" },
  { path: ["GroupsKeep"], label: "Groups keep expression", kind: "string" },
  { path: ["GroupsRename"], label: "Groups rename expression", kind: "string" },
  ...signingExtractorFields,
];

const googleAdvancedFields: StructuredField[] = [
  { path: ["Google", "FetchMethod"], label: "Google identity fetch method", kind: "string" },
  { path: ["Google", "GroupsPolicy"], label: "Google groups policy", kind: "string" },
];

const googleProviderAdvancedFields: StructuredField[] = [...providerAdvancedFields, ...googleAdvancedFields];

const redirectPrimaryFields: StructuredField[] = [
  {
    path: ["AuthURL"],
    label: "Authentication service URL",
    kind: "string",
    required: true,
    description: "External service where unauthenticated users are sent.",
  },
];

const redirectAdvancedFields: StructuredField[] = [...extractorFields];

const hostedMethodOptions = [
  { value: "email", label: "Email link" },
  { value: "google", label: "Google" },
  { value: "github", label: "GitHub" },
  { value: "redirect", label: "External SSO" },
] as const;

type HostedMethod = typeof hostedMethodOptions[number]["value"];

function recordValue(record: Record<string, unknown>, path: string[]): unknown {
  let current: unknown = record;
  for (const part of path) {
    if (current == null || typeof current !== "object" || Array.isArray(current)) {
      return undefined;
    }
    current = (current as Record<string, unknown>)[part];
  }
  return current;
}

function setRecordValue(record: Record<string, unknown>, path: string[], value: unknown): Record<string, unknown> {
  const next = { ...record };
  const part = path[0];
  if (part == null) {
    return next;
  }
  if (path.length === 1) {
    if (value === undefined || value === "" || (Array.isArray(value) && value.length === 0)) {
      delete next[part];
    } else {
      next[part] = value;
    }
    return next;
  }
  const existing = next[part];
  const child = existing != null && typeof existing === "object" && !Array.isArray(existing)
    ? existing as Record<string, unknown>
    : {};
  const updated = setRecordValue(child, path.slice(1), value);
  if (Object.keys(updated).length === 0) {
    delete next[part];
  } else {
    next[part] = updated;
  }
  return next;
}

export function decodeByteField(value: unknown): string {
  if (typeof value !== "string" || value === "") {
    return "";
  }
  try {
    const binary = globalThis.atob(value);
    let escaped = "";
    for (let index = 0; index < binary.length; index++) {
      escaped += `%${binary.charCodeAt(index).toString(16).padStart(2, "0")}`;
    }
    return decodeURIComponent(escaped);
  } catch {
    return value;
  }
}

export function encodeByteField(value: string): string {
  if (value === "") {
    return "";
  }
  const binary = encodeURIComponent(value).replace(
    /%([0-9A-F]{2})/g,
    (_match, hex: string) => String.fromCharCode(Number.parseInt(hex, 16)),
  );
  return globalThis.btoa(binary);
}

function StructuredFieldsEditor(props: {
  value: Record<string, unknown>;
  fields: StructuredField[];
  onChange: (value: Record<string, unknown>) => void;
}) {
  return (
    <SimpleGrid cols={{ base: 1, md: 2 }}>
      {props.fields.map((field) => {
        const key = field.path.join(".");
        const current = recordValue(props.value, field.path);
        if (field.kind === "boolean") {
          return (
            <Switch
              key={key}
              label={field.label}
              description={field.description}
              checked={current == null ? field.defaultValue === true : current === true}
              onChange={(event) => props.onChange(setRecordValue(props.value, field.path, event.currentTarget.checked))}
            />
          );
        }
        if (field.kind === "list") {
          return (
            <Textarea
              key={key}
              label={field.label}
              description={field.description ?? "One value per line."}
              required={field.required === true}
              value={Array.isArray(current) ? current.map(String).join("\n") : ""}
              onChange={(event) => props.onChange(setRecordValue(
                props.value,
                field.path,
                event.currentTarget.value.split("\n").map((item) => item.trim()).filter(Boolean),
              ))}
            />
          );
        }
        if (field.kind === "multiline" || field.kind === "byte-multiline") {
          const value = field.kind === "byte-multiline"
            ? decodeByteField(current)
            : typeof current === "string" ? current : "";
          return (
            <Textarea
              key={key}
              label={field.label}
              description={field.description}
              required={field.required === true}
              value={value}
              minRows={3}
              onChange={(event) => props.onChange(setRecordValue(
                props.value,
                field.path,
                field.kind === "byte-multiline"
                  ? encodeByteField(event.currentTarget.value)
                  : event.currentTarget.value,
              ))}
            />
          );
        }
        const value = field.kind === "byte-secret"
          ? decodeByteField(current)
          : current == null ? "" : String(current);
        return (
          <TextInput
            key={key}
            type={field.kind === "secret" || field.kind === "byte-secret" ? "password" : field.kind === "number" ? "number" : "text"}
            label={field.label}
            description={field.description}
            required={field.required === true}
            value={value}
            onChange={(event) => {
              const raw = event.currentTarget.value;
              const updated = field.kind === "number" && raw !== ""
                ? Number(raw)
                : field.kind === "byte-secret" ? encodeByteField(raw) : raw;
              props.onChange(setRecordValue(props.value, field.path, updated));
            }}
          />
        );
      })}
    </SimpleGrid>
  );
}

function AuthenticationSettingsSection(props: {
  children: React.ReactNode;
  description?: string;
  title: string;
}) {
  return (
    <Paper withBorder radius="md" p="md">
      <Stack gap="sm">
        <Stack gap={2}>
          <Text fw={600}>{props.title}</Text>
          {props.description == null ? null : <Text c="dimmed" size="sm">{props.description}</Text>}
        </Stack>
        {props.children}
      </Stack>
    </Paper>
  );
}

function AdvancedSettings(props: { children: React.ReactNode; label: string }) {
  return (
    <Accordion variant="contained">
      <Accordion.Item value="advanced">
        <Accordion.Control>{props.label}</Accordion.Control>
        <Accordion.Panel>
          <Stack gap="sm">{props.children}</Stack>
        </Accordion.Panel>
      </Accordion.Item>
    </Accordion>
  );
}

const identityMatcherKinds = ["user", "email", "domain", "group"];
const routeMatcherKinds = [
  ...identityMatcherKinds,
  "dest-ip",
  "dest-domain",
  "dest-port",
  "dest-protocol",
];

type RuleParts = { effect: "+" | "-" | "&"; kind: string; value: string };

function parseRuleParts(rule: string): RuleParts {
  let remaining = rule.trim();
  let effect: RuleParts["effect"] = "+";
  if (remaining.startsWith("+") || remaining.startsWith("-") || remaining.startsWith("&")) {
    effect = remaining[0] as RuleParts["effect"];
    remaining = remaining.slice(1).trim();
  }
  const separator = remaining.indexOf(":");
  if (separator < 0) {
    return { effect, kind: "user", value: remaining };
  }
  const candidate = remaining.slice(0, separator).trim();
  const kind = candidate === "" ? "user" : candidate;
  return { effect, kind, value: remaining.slice(separator + 1).trim() };
}

function formatRule(parts: RuleParts): string {
  return `${parts.effect}${parts.kind}:${parts.value.trim()}`;
}

function supportsIssuerAuthorization(policy: PolicyDraft): boolean {
  return (policy.rules ?? []).every((rule) => !parseRuleParts(rule).kind.startsWith("dest-"));
}

function RuleListEditor(props: { value: string[]; onChange: (value: string[]) => void; matcherKinds?: string[] }) {
  const matcherKinds = props.matcherKinds ?? identityMatcherKinds;
  const update = (index: number, parts: RuleParts) => {
    const next = [...props.value];
    next[index] = formatRule(parts);
    props.onChange(next);
  };
  return (
    <Stack gap="xs">
      {props.value.map((rule, index) => {
        const parts = parseRuleParts(rule);
        return (
          <Group key={String(index)} align="end" wrap="nowrap">
            <Select
              label={index === 0 ? "Effect" : undefined}
              w={110}
              allowDeselect={false}
              value={parts.effect}
              data={[
                { value: "+", label: "Allow" },
                { value: "-", label: "Deny" },
                { value: "&", label: "Require" },
              ]}
              onChange={(value) => update(index, { ...parts, effect: (value ?? "+") as RuleParts["effect"] })}
            />
            <Select
              label={index === 0 ? "Match" : undefined}
              w={130}
              allowDeselect={false}
              value={parts.kind}
              data={matcherKinds.includes(parts.kind) ? matcherKinds : [...matcherKinds, parts.kind]}
              onChange={(value) => update(index, { ...parts, kind: value ?? "user" })}
            />
            <TextInput
              label={index === 0 ? "Value" : undefined}
              style={{ flex: 1 }}
              value={parts.value}
              onChange={(event) => update(index, { ...parts, value: event.currentTarget.value })}
            />
            <Button variant="subtle" disabled={index === 0} onClick={() => {
              const next = [...props.value];
              const previous = next[index - 1];
              const current = next[index];
              if (previous == null || current == null) return;
              next[index - 1] = current;
              next[index] = previous;
              props.onChange(next);
            }}>Up</Button>
            <Button variant="subtle" disabled={index === props.value.length - 1} onClick={() => {
              const next = [...props.value];
              const current = next[index];
              const following = next[index + 1];
              if (current == null || following == null) return;
              next[index] = following;
              next[index + 1] = current;
              props.onChange(next);
            }}>Down</Button>
            <Button color="red" variant="subtle" onClick={() => props.onChange(props.value.filter((_, ix) => ix !== index))}>
              Remove
            </Button>
          </Group>
        );
      })}
      <Button variant="light" onClick={() => props.onChange([...props.value, "+email:"])}>
        Add rule
      </Button>
    </Stack>
  );
}

function PolicyEditorContent(props: {
  originalName: string | null;
  config: ConfigDraft;
  onCancel: () => void;
  onSave: (config: ConfigDraft) => void;
}) {
  const creating = props.originalName == null;
  const [name, setName] = React.useState(props.originalName ?? "");
  const [policy, setPolicy] = React.useState<PolicyDraft>(() => ({
    ...(props.originalName == null ? { rules: [] } : props.config.policies?.[props.originalName] ?? { rules: [] }),
  }));
  const targetName = name.trim();
  const nameCollision = targetName !== props.originalName && props.config.policies?.[targetName] != null;
  return (
    <Stack>
        <TextInput label="Policy name" description="Required; it must be unique." required value={name} error={nameCollision ? "A policy with this name already exists." : undefined} onChange={(event) => setName(event.currentTarget.value)} />
        <Text c="dimmed" size="sm">
          Policies using only identity matchers can protect an issuer or a route. Destination matchers
          make this a route-only policy. NASSH supplies every destination field; reverse proxies supply
          URL protocol, domain, and port, while dest-ip additionally requires an IP-literal backend.
        </Text>
        <RuleListEditor matcherKinds={routeMatcherKinds} value={policy.rules ?? []} onChange={(rules) => setPolicy((current) => ({ ...current, rules }))} />
        <Group justify="flex-end">
          <Button variant="subtle" onClick={props.onCancel}>Cancel</Button>
          <Button disabled={targetName === "" || nameCollision || (policy.rules ?? []).length === 0 || !(policy.rules ?? []).every((rule) => parseRuleParts(rule).value.trim() !== "")} onClick={() => {
            let next = cloneConfig(props.config);
            if (!creating && props.originalName != null && props.originalName !== targetName) {
              next = renamePolicy(next, props.originalName, targetName);
            }
            next.policies = { ...(next.policies ?? {}), [targetName]: policy };
            props.onSave(next);
          }}>Save policy</Button>
        </Group>
    </Stack>
  );
}

function AuthenticationModuleEditorContent(props: {
  originalName: string | null;
  config: ConfigDraft;
  onCancel: () => void;
  onSave: (config: ConfigDraft) => void;
}) {
  const creating = props.originalName == null;
  const original = props.originalName == null ? undefined : props.config.authenticationmodules?.[props.originalName];
  const originalMethods = original?.hosted?.["methods"];
  const [name, setName] = React.useState(props.originalName ?? "");
  const [module, setModule] = React.useState<AuthenticationModuleDraft>(() => cloneAuthenticationModule(original ?? {
    hosted: { methods: [], allowrelativetargets: true, cookiesecure: true },
  }));
  const [selectedMethod, setSelectedMethod] = React.useState<HostedMethod | null>(() => {
    if (!Array.isArray(originalMethods)) {
      return null;
    }
    return hostedMethodOptions.find((option) => originalMethods.map(String).includes(option.value))?.value ?? null;
  });
  const mode = module.external != null ? "external" : "hosted";
  const policyMode = module.policy != null ? "policy" : module.authorized != null ? "authorized" : "any";
  const hosted = module.hosted ?? {};
  const methodsValue = hosted["methods"];
  const methods = Array.isArray(methodsValue) ? methodsValue.map(String) : [];
  const enabledMethods = hostedMethodOptions.filter((option) => methods.includes(option.value));
  const activeMethod = enabledMethods.some((option) => option.value === selectedMethod)
    ? selectedMethod
    : enabledMethods[0]?.value ?? null;
  const unknownMethods = methods.filter((method) => !hostedMethodOptions.some((option) => option.value === method));
  const targetName = name.trim();
  const nameCollision = targetName !== props.originalName && props.config.authenticationmodules?.[targetName] != null;
  const selectedIssuerPolicy = module.policy == null ? undefined : props.config.policies?.[module.policy];
  const invalidIssuerPolicy = selectedIssuerPolicy != null && !supportsIssuerAuthorization(selectedIssuerPolicy);
  const updateHosted = (value: Record<string, unknown>) => setModule((current) => ({ ...current, hosted: value }));
  const updateMethod = (method: HostedMethod, enabled: boolean) => {
    const nextMethods = enabled
      ? [...methods, method]
      : methods.filter((candidate) => candidate !== method);
    let next = setRecordValue(hosted, ["methods"], nextMethods);
    if (enabled && recordValue(next, [method]) == null) {
      next = setRecordValue(next, [method], {});
    }
    updateHosted(next);
    if (enabled) {
      setSelectedMethod(method);
    } else if (activeMethod === method) {
      setSelectedMethod(hostedMethodOptions.find((option) => nextMethods.includes(option.value))?.value ?? null);
    }
  };
  const invalidInlinePolicy = policyMode === "authorized" && (
    (module.authorized ?? []).length === 0 ||
    !(module.authorized ?? []).every((rule) => parseRuleParts(rule).value.trim() !== "")
  );
  const missingEndpoint = mode === "hosted"
    ? String(hosted["publicurl"] ?? "").trim() === ""
    : String(module.external?.["AuthURL"] ?? "").trim() === "";
  const saveDisabled = targetName === "" || nameCollision || invalidIssuerPolicy || missingEndpoint ||
    (policyMode === "policy" && (module.policy ?? "") === "") || invalidInlinePolicy ||
    (mode === "hosted" && methods.length === 0);

  return (
    <Stack gap="md">
      <SimpleGrid cols={{ base: 1, md: 2 }}>
        <TextInput
          label="Module name"
          description="Required; it must be unique."
          required
          value={name}
          error={nameCollision ? "An authentication module with this name already exists." : undefined}
          onChange={(event) => setName(event.currentTarget.value)}
        />
        <Select
          label="Issuer type"
          description="Host login here, or trust a compatible external login service."
          allowDeselect={false}
          value={mode}
          data={[{ value: "hosted", label: "Hosted login" }, { value: "external", label: "External redirect" }]}
          onChange={(value) => setModule((current) => {
            const next: AuthenticationModuleDraft = value === "external"
              ? { external: current.external ?? {} }
              : { hosted: current.hosted ?? { methods: [], allowrelativetargets: true, cookiesecure: true } };
            if (current.policy != null) next.policy = current.policy;
            if (current.authorized != null) next.authorized = current.authorized;
            return next;
          })}
        />
      </SimpleGrid>

      <AuthenticationSettingsSection
        title="Access policy"
        description="Choose which identities this issuer is allowed to turn into authenticated sessions."
      >
        <Select
          label="Who may authenticate"
          allowDeselect={false}
          value={policyMode}
          data={[
            { value: "any", label: "Any valid identity" },
            { value: "policy", label: "Named policy" },
            { value: "authorized", label: "Inline rules" },
          ]}
          onChange={(value) => setModule((current) => {
            const next = { ...current };
            delete next.policy;
            delete next.authorized;
            if (value === "policy") next.policy = "";
            if (value === "authorized") next.authorized = [];
            return next;
          })}
        />
        {policyMode === "policy" ? (
          <Select
            label="Policy"
            searchable
            value={module.policy ?? ""}
            data={Object.entries(props.config.policies ?? {})
              .filter(([name, policy]) => name === module.policy || supportsIssuerAuthorization(policy))
              .map(([name]) => name)
              .sort()}
            onChange={(value) => setModule((current) => ({ ...current, policy: value ?? "" }))}
          />
        ) : null}
        {invalidIssuerPolicy ? (
          <Alert color="red" variant="light">This policy uses destination matchers and can protect routes only.</Alert>
        ) : null}
        {policyMode === "authorized" ? (
          <Stack gap="xs">
            <Text c="dimmed" size="sm">Inline rules are private to this module and match identity fields only.</Text>
            <RuleListEditor value={module.authorized ?? []} onChange={(authorized) => setModule((current) => ({ ...current, authorized }))} />
          </Stack>
        ) : null}
      </AuthenticationSettingsSection>

      {mode === "hosted" ? (
        <AuthenticationSettingsSection
          title="Hosted login"
          description="Select the sign-in methods to offer. Only enabled methods show configuration fields."
        >
          <StructuredFieldsEditor value={hosted} fields={hostedPrimaryFields} onChange={updateHosted} />

          <Stack gap="xs">
            <Text fw={500} size="sm">Sign-in methods</Text>
            <Group gap="lg">
              {hostedMethodOptions.map((method) => (
                <Switch
                  key={method.value}
                  label={method.label}
                  checked={methods.includes(method.value)}
                  onChange={(event) => updateMethod(method.value, event.currentTarget.checked)}
                />
              ))}
            </Group>
          </Stack>

          {unknownMethods.length === 0 ? null : (
            <Alert color="yellow" variant="light">
              This draft also contains unsupported method IDs: {unknownMethods.join(", ")}.
            </Alert>
          )}

          {enabledMethods.length === 0 ? (
            <Alert color="gray" variant="light">Enable at least one sign-in method to continue.</Alert>
          ) : (
            <Tabs value={activeMethod} onChange={(value) => setSelectedMethod(value as HostedMethod | null)} keepMounted={false}>
              <Tabs.List>
                {enabledMethods.map((method) => <Tabs.Tab key={method.value} value={method.value}>{method.label}</Tabs.Tab>)}
              </Tabs.List>

              <Tabs.Panel value="email" pt="sm">
                <Stack gap="sm">
                  <Text c="dimmed" size="sm">Sends a one-time sign-in link through your SMTP server.</Text>
                  <StructuredFieldsEditor
                    value={(hosted["email"] as Record<string, unknown> | undefined) ?? {}}
                    fields={emailConnectionFields}
                    onChange={(email) => updateHosted({ ...hosted, email })}
                  />
                  <AdvancedSettings label="Advanced email settings">
                    <StructuredFieldsEditor
                      value={(hosted["email"] as Record<string, unknown> | undefined) ?? {}}
                      fields={emailAdvancedFields}
                      onChange={(email) => updateHosted({ ...hosted, email })}
                    />
                  </AdvancedSettings>
                </Stack>
              </Tabs.Panel>

              <Tabs.Panel value="google" pt="sm">
                <Stack gap="sm">
                  <Text c="dimmed" size="sm">Uses Google's built-in OAuth endpoints. The callback URL is derived from Public URL.</Text>
                  <StructuredFieldsEditor value={hosted} fields={googlePresentationFields} onChange={updateHosted} />
                  <StructuredFieldsEditor
                    value={(hosted["google"] as Record<string, unknown> | undefined) ?? {}}
                    fields={providerCredentialFields}
                    onChange={(google) => updateHosted({ ...hosted, google })}
                  />
                  <AdvancedSettings label="Advanced Google settings">
                    <StructuredFieldsEditor
                      value={(hosted["google"] as Record<string, unknown> | undefined) ?? {}}
                      fields={googleProviderAdvancedFields}
                      onChange={(google) => updateHosted({ ...hosted, google })}
                    />
                  </AdvancedSettings>
                </Stack>
              </Tabs.Panel>

              <Tabs.Panel value="github" pt="sm">
                <Stack gap="sm">
                  <Text c="dimmed" size="sm">Uses GitHub's built-in OAuth endpoints. The callback URL is derived from Public URL.</Text>
                  <StructuredFieldsEditor value={hosted} fields={githubPresentationFields} onChange={updateHosted} />
                  <StructuredFieldsEditor
                    value={(hosted["github"] as Record<string, unknown> | undefined) ?? {}}
                    fields={providerCredentialFields}
                    onChange={(github) => updateHosted({ ...hosted, github })}
                  />
                  <AdvancedSettings label="Advanced GitHub settings">
                    <StructuredFieldsEditor
                      value={(hosted["github"] as Record<string, unknown> | undefined) ?? {}}
                      fields={providerAdvancedFields}
                      onChange={(github) => updateHosted({ ...hosted, github })}
                    />
                  </AdvancedSettings>
                </Stack>
              </Tabs.Panel>

              <Tabs.Panel value="redirect" pt="sm">
                <Stack gap="sm">
                  <Text c="dimmed" size="sm">Sends users to an external service that returns an Enkit-compatible credential cookie.</Text>
                  <StructuredFieldsEditor value={hosted} fields={redirectPresentationFields} onChange={updateHosted} />
                  <StructuredFieldsEditor
                    value={(hosted["redirect"] as Record<string, unknown> | undefined) ?? {}}
                    fields={redirectPrimaryFields}
                    onChange={(redirect) => updateHosted({ ...hosted, redirect })}
                  />
                  <AdvancedSettings label="Advanced redirect settings">
                    <StructuredFieldsEditor
                      value={(hosted["redirect"] as Record<string, unknown> | undefined) ?? {}}
                      fields={redirectAdvancedFields}
                      onChange={(redirect) => updateHosted({ ...hosted, redirect })}
                    />
                  </AdvancedSettings>
                </Stack>
              </Tabs.Panel>
            </Tabs>
          )}

          <AdvancedSettings label="Advanced hosted routing and cookie settings">
            {methods.includes("email") ? (
              <><Divider label="Email flow" /><StructuredFieldsEditor value={hosted} fields={hostedEmailFields} onChange={updateHosted} /></>
            ) : null}
            {methods.includes("google") || methods.includes("github") ? (
              <><Divider label="OAuth routes" /><StructuredFieldsEditor value={hosted} fields={hostedOAuthFields} onChange={updateHosted} /></>
            ) : null}
            <Divider label="Return targets" />
            <StructuredFieldsEditor value={hosted} fields={hostedTargetFields} onChange={updateHosted} />
            <Divider label="Session cookie" />
            <StructuredFieldsEditor value={hosted} fields={hostedCookieFields} onChange={updateHosted} />
          </AdvancedSettings>
        </AuthenticationSettingsSection>
      ) : (
        <AuthenticationSettingsSection
          title="External authentication service"
          description="This module trusts credentials issued by another Enkit-compatible login service."
        >
          <StructuredFieldsEditor
            value={module.external ?? {}}
            fields={redirectPrimaryFields}
            onChange={(external) => setModule((current) => ({ ...current, external }))}
          />
          <AdvancedSettings label="Advanced credential validation settings">
            <StructuredFieldsEditor
              value={module.external ?? {}}
              fields={redirectAdvancedFields}
              onChange={(external) => setModule((current) => ({ ...current, external }))}
            />
          </AdvancedSettings>
        </AuthenticationSettingsSection>
      )}

      <Group justify="flex-end">
        <Button variant="subtle" onClick={props.onCancel}>Cancel</Button>
        <Button
          disabled={saveDisabled}
          title={missingEndpoint ? (mode === "hosted" ? "Enter the hosted Public URL." : "Enter the authentication service URL.") : undefined}
          onClick={() => {
            let next = cloneConfig(props.config);
            if (!creating && props.originalName != null && props.originalName !== targetName) {
              next = renameAuthenticationModule(next, props.originalName, targetName);
            }
            next.authenticationmodules = { ...(next.authenticationmodules ?? {}), [targetName]: module };
            props.onSave(next);
          }}
        >Save module</Button>
      </Group>
    </Stack>
  );
}

export function ConfigEditor(props: ConfigEditorProps) {
  const [section, setSection] = React.useState<ConfigEditorSection>("overview");
  const [editor, setEditor] = React.useState<{ mode: RouteEditorMode; index: number | null } | null>(null);
  const [listenerEditor, setListenerEditor] = React.useState<{ mode: ListenerEditorMode; index: number | null } | null>(null);
  const [authenticationEditor, setAuthenticationEditor] = React.useState<{ name: string | null } | null>(null);
  const [policyEditor, setPolicyEditor] = React.useState<{ name: string | null } | null>(null);
  const [selectedMux, setSelectedMux] = React.useState(defaultMuxName);
  const [newMuxName, setNewMuxName] = React.useState("");
  const [newHandlerKind, setNewHandlerKind] = React.useState<TargetKind>("proxy");
  const [newHandlerName, setNewHandlerName] = React.useState("");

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
  const readOnly = props.readOnly === true;
  const handlerCount = Object.keys(config.proxymodules ?? {}).length +
    Object.keys(config.nasshmodules ?? {}).length +
    Object.keys(config.metricsmodules ?? {}).length +
    Object.keys(config.controlmodules ?? {}).length;
  const newHandlerTargetName = newHandlerName.trim();
  const newHandlerNameCollision = newHandlerTargetName !== "" &&
    moduleMap(config, newHandlerKind)[newHandlerTargetName] != null;
  const newMuxTargetName = newMuxName.trim();
  const newMuxNameCollision = newMuxTargetName !== "" && names.includes(newMuxTargetName);
  const drawerOpened = !readOnly && (editor != null || listenerEditor != null || authenticationEditor != null || policyEditor != null);
  const drawerSize: NonNullable<React.ComponentProps<typeof Drawer>["size"]> = authenticationEditor != null || policyEditor != null
    ? "xl"
    : "lg";
  const drawerTitle = editor != null
    ? editor.mode === "create" ? "Add route" : editor.mode === "copy" ? "Copy route" : `Edit route ${(editor.index ?? 0) + 1}`
    : listenerEditor != null
      ? listenerEditor.mode === "create" ? "Add listener" : `Edit listener ${(listenerEditor.index ?? 0) + 1}`
      : authenticationEditor != null
        ? authenticationEditor.name == null ? "Create authentication module" : `Edit authentication module ${authenticationEditor.name}`
        : policyEditor != null
          ? policyEditor.name == null ? "Create policy" : `Edit policy ${policyEditor.name}`
          : "";

  const closeEditorDrawer = () => {
    setEditor(null);
    setListenerEditor(null);
    setAuthenticationEditor(null);
    setPolicyEditor(null);
  };

  const selectMuxRoutes = (name: string) => {
    setSelectedMux(name);
    setSection("routes");
  };

  return (
    <Stack gap="md">
      <Select
        hiddenFrom="sm"
        label="Editor section"
        allowDeselect={false}
        value={section}
        data={editorSectionOptions}
        onChange={(value) => setSection((value as ConfigEditorSection | null) ?? "overview")}
      />
      <Group align="flex-start" wrap="nowrap">
        <Paper visibleFrom="sm" withBorder radius="lg" p="xs" w={250} style={{ flex: "0 0 250px" }}>
          <Stack gap={2}>
            {editorSectionOptions.map((option) => (
              <NavLink
                component="button"
                key={option.value}
                active={section === option.value}
                label={option.label}
                onClick={() => setSection(option.value)}
              />
            ))}
          </Stack>
        </Paper>

        <Box style={{ flex: 1, minWidth: 0 }}>
          <fieldset
            disabled={readOnly}
            style={{ border: 0, margin: 0, minWidth: 0, padding: 0 }}
          >
            <Stack gap="md">
      {section === "overview" ? (
        <Stack gap="md">
          <Stack gap={2}>
            <Title order={4}>Configuration overview</Title>
            <Text c="dimmed" size="sm">Choose a section on the left to inspect or edit one part of the proxy configuration.</Text>
          </Stack>
          <SimpleGrid cols={{ base: 1, sm: 2, lg: 3 }}>
            <Paper withBorder radius="lg" p="lg"><Text size="xs" c="dimmed" tt="uppercase">Authentication modules</Text><Title order={2}>{Object.keys(config.authenticationmodules ?? {}).length}</Title></Paper>
            <Paper withBorder radius="lg" p="lg"><Text size="xs" c="dimmed" tt="uppercase">Policies</Text><Title order={2}>{Object.keys(config.policies ?? {}).length}</Title></Paper>
            <Paper withBorder radius="lg" p="lg"><Text size="xs" c="dimmed" tt="uppercase">Handler instances</Text><Title order={2}>{handlerCount}</Title></Paper>
            <Paper withBorder radius="lg" p="lg"><Text size="xs" c="dimmed" tt="uppercase">Muxes</Text><Title order={2}>{names.length}</Title></Paper>
            <Paper withBorder radius="lg" p="lg"><Text size="xs" c="dimmed" tt="uppercase">Routes</Text><Title order={2}>{countConfigDraftRoutes(config)}</Title></Paper>
            <Paper withBorder radius="lg" p="lg"><Text size="xs" c="dimmed" tt="uppercase">Listeners</Text><Title order={2}>{listeners.length}</Title></Paper>
          </SimpleGrid>
        </Stack>
      ) : null}

      {section === "authentication" ? (
        <>
      <Group justify="space-between" align="flex-start">
        <Stack gap={2}>
          <Title order={4}>Authentication modules</Title>
          <Text c="dimmed" size="sm">Configure credential issuers and issuer-wide identity policies.</Text>
        </Stack>
        <Button onClick={() => setAuthenticationEditor({ name: null })}>Add authentication module</Button>
      </Group>
      {Object.keys(config.authenticationmodules ?? {}).length === 0 ? (
        <Paper p="lg" withBorder radius="lg"><Text c="dimmed">No authentication modules in this draft.</Text></Paper>
      ) : (
        <Table.ScrollContainer minWidth={760}>
          <Table verticalSpacing="sm">
            <Table.Thead><Table.Tr><Table.Th>Name</Table.Th><Table.Th>Type</Table.Th><Table.Th>Issuer policy</Table.Th><Table.Th>References</Table.Th><Table.Th>Actions</Table.Th></Table.Tr></Table.Thead>
            <Table.Tbody>
              {Object.entries(config.authenticationmodules ?? {}).sort(([a], [b]) => a.localeCompare(b)).map(([name, module]) => {
                const references = authenticationModuleReferences(config, name);
                return (
                  <Table.Tr key={name}>
                    <Table.Td><Code>{name}</Code></Table.Td>
                    <Table.Td><Badge variant="light">{module.hosted != null ? "Hosted" : "External"}</Badge></Table.Td>
                    <Table.Td>{module.policy || ((module.authorized ?? []).length > 0 ? `${String(module.authorized?.length)} inline rules` : "Any valid identity")}</Table.Td>
                    <Table.Td>{references.length === 0 ? "None" : references.join(", ")}</Table.Td>
                    <Table.Td><Group gap="xs">
                      <Button size="xs" variant="light" onClick={() => setAuthenticationEditor({ name })}>Edit</Button>
                      <Button
                        size="xs"
                        variant="subtle"
                        color="red"
                        disabled={references.length > 0}
                        title={references.length > 0 ? `Referenced by ${references.join(", ")}` : "Delete module"}
                        onClick={() => {
                          const next = cloneConfig(config);
                          const modules = { ...(next.authenticationmodules ?? {}) };
                          delete modules[name];
                          next.authenticationmodules = modules;
                          props.onChange(next);
                        }}
                      >Delete</Button>
                    </Group></Table.Td>
                  </Table.Tr>
                );
              })}
            </Table.Tbody>
          </Table>
        </Table.ScrollContainer>
      )}
		</>
	  ) : null}

      {section === "policies" ? (
		<>
      <Group justify="space-between" align="flex-start">
        <Stack gap={2}>
          <Title order={4}>Policies</Title>
          <Text c="dimmed" size="sm">Ordered identity rules shared by issuers and routes.</Text>
        </Stack>
        <Button onClick={() => setPolicyEditor({ name: null })}>Add policy</Button>
      </Group>
      {Object.keys(config.policies ?? {}).length === 0 ? (
        <Paper p="lg" withBorder radius="lg"><Text c="dimmed">No named policies in this draft.</Text></Paper>
      ) : (
        <Table.ScrollContainer minWidth={760}>
          <Table verticalSpacing="sm">
            <Table.Thead><Table.Tr><Table.Th>Name</Table.Th><Table.Th>Rules</Table.Th><Table.Th>References</Table.Th><Table.Th>Actions</Table.Th></Table.Tr></Table.Thead>
            <Table.Tbody>
              {Object.entries(config.policies ?? {}).sort(([a], [b]) => a.localeCompare(b)).map(([name, policy]) => {
                const references = policyReferences(config, name);
                return (
                  <Table.Tr key={name}>
                    <Table.Td><Code>{name}</Code></Table.Td>
                    <Table.Td>{String(policy.rules?.length ?? 0)}</Table.Td>
                    <Table.Td>{references.length === 0 ? "None" : references.join(", ")}</Table.Td>
                    <Table.Td><Group gap="xs">
                      <Button size="xs" variant="light" onClick={() => setPolicyEditor({ name })}>Edit</Button>
                      <Button
                        size="xs"
                        variant="subtle"
                        color="red"
                        disabled={references.length > 0}
                        title={references.length > 0 ? `Referenced by ${references.join(", ")}` : "Delete policy"}
                        onClick={() => {
                          const next = cloneConfig(config);
                          const policies = { ...(next.policies ?? {}) };
                          delete policies[name];
                          next.policies = policies;
                          props.onChange(next);
                        }}
                      >Delete</Button>
                    </Group></Table.Td>
                  </Table.Tr>
                );
              })}
            </Table.Tbody>
          </Table>
        </Table.ScrollContainer>
      )}
		</>
	  ) : null}

      {section === "handlers" ? (
		<Stack gap="md">
		  <Stack gap={2}>
			<Title order={4}>Handler instances</Title>
			<Text c="dimmed" size="sm">Named runtime handlers may be shared by routes. Route matching still belongs to each mux route.</Text>
		  </Stack>
		  <SimpleGrid cols={{ base: 1, md: 2 }}>
			{Object.entries(config.proxymodules ?? {}).sort(([a], [b]) => a.localeCompare(b)).map(([name, module]) => (
			  <Paper key={`proxy:${name}`} withBorder radius="lg" p="lg">
				<Stack gap="sm">
				  <Group justify="space-between"><Code>{name}</Code><Badge variant="light">Reverse proxy</Badge></Group>
				  <TextInput
					label="Default backend URL"
					value={module.to ?? ""}
					onChange={(event) => props.onChange(updateInstanceField(config, "proxymodules", name, "to", event.currentTarget.value))}
				  />
				</Stack>
			  </Paper>
			))}
			{Object.entries(config.nasshmodules ?? {}).sort(([a], [b]) => a.localeCompare(b)).map(([name, module]) => (
			  <Paper key={`nassh:${name}`} withBorder radius="lg" p="lg">
				<Stack gap="sm">
				  <Group justify="space-between"><Code>{name}</Code><Badge variant="light">NASSH</Badge></Group>
				  <TextInput
					label="Default relay host"
					value={module.relayhost ?? ""}
					onChange={(event) => props.onChange(updateInstanceField(config, "nasshmodules", name, "relayhost", event.currentTarget.value))}
				  />
				</Stack>
			  </Paper>
			))}
			{Object.keys(config.metricsmodules ?? {}).sort().map((name) => (
			  <Paper key={`metrics:${name}`} withBorder radius="lg" p="lg"><Group justify="space-between"><Code>{name}</Code><Badge variant="light">Metrics</Badge></Group></Paper>
			))}
			{Object.keys(config.controlmodules ?? {}).sort().map((name) => (
			  <Paper key={`control:${name}`} withBorder radius="lg" p="lg"><Group justify="space-between"><Code>{name}</Code><Badge variant="light">Control</Badge></Group></Paper>
			))}
		  </SimpleGrid>
		  {handlerCount === 0 ? <Paper p="lg" withBorder radius="lg"><Text c="dimmed">No named handler instances in this draft.</Text></Paper> : null}
		  <Group align="end">
			<Select
			  label="Handler kind"
			  allowDeselect={false}
			  value={newHandlerKind}
			  data={kindOptions.filter((option) => option.value !== "authentication")}
			  onChange={(value) => setNewHandlerKind((value as TargetKind | null) ?? "proxy")}
			/>
			<TextInput
			  label="New instance name"
			  description="Required; it must be unique for this handler kind."
			  required
			  value={newHandlerName}
			  error={newHandlerNameCollision ? "A handler instance with this name already exists." : undefined}
			  onChange={(event) => setNewHandlerName(event.currentTarget.value)}
			/>
			<Button
			  variant="light"
			  disabled={newHandlerTargetName === "" || newHandlerNameCollision}
			  title={newHandlerTargetName === "" ? "Enter an instance name first." : undefined}
			  onClick={() => {
				const name = newHandlerTargetName;
				if (name === "" || newHandlerNameCollision) return;
				props.onChange(setModule(config, newHandlerKind, name));
				setNewHandlerName("");
			  }}
			>Add instance</Button>
		  </Group>
		</Stack>
	  ) : null}

      {section === "muxes" ? (
		<>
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
                    <Button variant="light" size="xs" onClick={() => selectMuxRoutes(name)}>
                      View routes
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
          description="Required; it must be unique."
          required
          placeholder="public"
          value={newMuxName}
          error={newMuxNameCollision ? "A mux with this name already exists." : undefined}
          onChange={(event) => setNewMuxName(event.currentTarget.value)}
        />
        <Button
          variant="light"
          disabled={newMuxTargetName === "" || newMuxNameCollision}
          title={newMuxTargetName === "" ? "Enter a mux name first." : undefined}
          onClick={() => {
            const muxName = newMuxTargetName;
            if (muxName === "" || newMuxNameCollision) {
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
		</>
	  ) : null}

      {section === "listeners" ? (
		<>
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
		</>
	  ) : null}

      {section === "routes" ? (
		<>
      <Group justify="space-between" align="flex-start">
        <Stack gap={2}>
          <Title order={4}>Routes</Title>
          <Text c="dimmed" size="sm">
            Editing {mapping.length} draft route{mapping.length === 1 ? "" : "s"} in <Code>{activeMux}</Code>.
          </Text>
        </Stack>
        <Select
          label="Mux"
          allowDeselect={false}
          value={activeMux}
          data={names}
          onChange={(value) => setSelectedMux(value ?? defaultMuxName)}
        />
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
                    <Table.Td>{route.module || defaultModuleName}</Table.Td>
                    <Table.Td>
                      <Stack gap={2}>
                        <Badge color={route.auth === "public" ? "teal" : "gray"} variant="light">
                          {routeAuthLabel(route)}
                        </Badge>
                        {route.policy ? (
                          <Text size="xs" c="dimmed">{route.policy}</Text>
                        ) : null}
                      </Stack>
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
		</>
	  ) : null}

      {section === "domains" ? (
		<Stack gap="md">
		  <Stack gap={2}>
			<Title order={4}>Certificate domains</Title>
			<Text c="dimmed" size="sm">Additional domains for which enproxy should obtain certificates.</Text>
		  </Stack>
		  <Textarea
			label="Domains"
			description="Enter one domain per line."
			minRows={8}
			value={(config.domains ?? []).join("\n")}
			onChange={(event) => {
			  const next = cloneConfig(config);
			  const domains = event.currentTarget.value.split("\n").map((domain) => domain.trim()).filter((domain) => domain !== "");
			  if (domains.length === 0) delete next.domains;
			  else next.domains = domains;
			  props.onChange(next);
			}}
		  />
		</Stack>
	  ) : null}
      <ConfigEditorDrawer opened={drawerOpened} onClose={closeEditorDrawer} title={drawerTitle} size={drawerSize}>
        {editor != null ? (
          <RouteEditorContent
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
          <ListenerEditorContent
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
        {authenticationEditor != null ? (
          <AuthenticationModuleEditorContent
            originalName={authenticationEditor.name}
            config={config}
            onCancel={() => setAuthenticationEditor(null)}
            onSave={(nextConfig) => {
              props.onChange(nextConfig);
              setAuthenticationEditor(null);
            }}
          />
        ) : null}
        {policyEditor != null ? (
          <PolicyEditorContent
            originalName={policyEditor.name}
            config={config}
            onCancel={() => setPolicyEditor(null)}
            onSave={(nextConfig) => {
              props.onChange(nextConfig);
              setPolicyEditor(null);
            }}
          />
        ) : null}
      </ConfigEditorDrawer>
            </Stack>
          </fieldset>
        </Box>
      </Group>
    </Stack>
  );
}
