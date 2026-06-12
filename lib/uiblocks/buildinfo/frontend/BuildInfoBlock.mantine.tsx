import * as React from "react";
import { Alert, Button, Group, Text } from "@mantine/core";
import type { BuildInfoClient } from "./buildinfo_client";
import type { BuildInfoLike } from "./buildinfo_model";
import { isBuildMismatch, reloadForNewVersion } from "./buildinfo_model";
import { useBuildInfo } from "./useBuildInfo.react";

export type BuildInfoBlockProps = {
  client: BuildInfoClient;
  frontend: BuildInfoLike;
  intervalMs?: number | undefined;
  minRefreshIntervalMs?: number | undefined;
  message?: React.ReactNode | undefined;
  reloadLabel?: React.ReactNode | undefined;
  showErrors?: boolean | undefined;
  onReload?: (() => void) | undefined;
};

export function BuildInfoBlock(props: BuildInfoBlockProps) {
  const build = useBuildInfo({
    client: props.client,
    intervalMs: props.intervalMs,
    minRefreshIntervalMs: props.minRefreshIntervalMs,
  });
  const mismatch = !build.error && isBuildMismatch(props.frontend, build.backend);
  if (!mismatch) {
    if (props.showErrors && build.error) {
      return <Alert color="red" variant="light">{build.error}</Alert>;
    }
    return null;
  }
  return (
    <Alert color="yellow" variant="light">
      <Group justify="space-between" align="center" gap="sm" wrap="nowrap">
        <Text size="sm" fw={600}>
          {props.message ?? "A newer version is available. Reload to stay up to date."}
        </Text>
        <Button size="xs" color="yellow" variant="light" onClick={props.onReload ?? (() => reloadForNewVersion())}>
          {props.reloadLabel ?? "Reload"}
        </Button>
      </Group>
    </Alert>
  );
}
