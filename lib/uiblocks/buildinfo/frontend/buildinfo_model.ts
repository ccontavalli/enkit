import type { BuildInfo } from "./buildinfo_client";

export type BuildInfoLike = Omit<Partial<BuildInfo>, "buildTimestampUnix" | "dirtyFiles"> & {
  dirtyFiles?: readonly string[];
  buildTimestampUnix?: number | bigint;
};

export function isBuildMismatch(
  frontend: BuildInfoLike | null | undefined,
  backend: BuildInfoLike | null | undefined,
): boolean {
  const frontendCommit = frontend?.gitCommit?.trim() ?? "";
  const backendCommit = backend?.gitCommit?.trim() ?? "";
  return Boolean(frontendCommit && backendCommit && frontendCommit !== backendCommit);
}

export function formatCommit(commit: string | null | undefined): string {
  const value = commit?.trim() ?? "";
  if (!value) {
    return "-";
  }
  return value.length > 12 ? value.slice(0, 12) : value;
}

export function formatDirtyFiles(files: readonly string[] | null | undefined): string {
  const values = files?.filter(Boolean) ?? [];
  if (values.length === 0) {
    return "None";
  }
  return values.join(", ");
}

export function formatBuildTimestamp(unixSeconds: number | bigint | null | undefined): string {
  const seconds = typeof unixSeconds === "bigint" ? Number(unixSeconds) : unixSeconds;
  if (!seconds || seconds <= 0) {
    return "-";
  }
  return new Date(seconds * 1000).toLocaleString();
}

export function reloadForNewVersion(now = Date.now(), locationRef: Pick<Location, "href" | "replace"> = window.location): void {
  const url = new URL(locationRef.href);
  url.searchParams.set("reload", String(now));
  locationRef.replace(url.toString());
}
