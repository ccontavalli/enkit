import * as React from "react";
import {
  Alert,
  Badge,
  Button,
  Group,
  Loader,
  Paper,
  SimpleGrid,
  Stack,
  Text,
  Title,
} from "@mantine/core";
import type { BuildInfoClient } from "./buildinfo_client";
import type { BuildInfoLike } from "./buildinfo_model";
import { formatCommit, isBuildMismatch, reloadForNewVersion } from "./buildinfo_model";
import { BuildInfoDetails } from "./BuildInfoDetails.mantine";
import { useBuildInfo } from "./useBuildInfo.react";

export type BuildInfoPanelProps = {
  client: BuildInfoClient;
  frontend: BuildInfoLike;
  intervalMs?: number | undefined;
  minRefreshIntervalMs?: number | undefined;
  title?: React.ReactNode | undefined;
  description?: React.ReactNode | undefined;
  onReload?: (() => void) | undefined;
};

export function BuildInfoPanel(props: BuildInfoPanelProps) {
  const build = useBuildInfo({
    client: props.client,
    intervalMs: props.intervalMs,
    minRefreshIntervalMs: props.minRefreshIntervalMs,
  });
  const hasBackend = build.backend != null;
  const mismatch = !build.error && isBuildMismatch(props.frontend, build.backend);
  let badgeColor = "gray";
  let badgeLabel = "Unknown";
  if (build.error) {
    badgeColor = "red";
    badgeLabel = "Unavailable";
  } else if (hasBackend) {
    badgeColor = mismatch ? "yellow" : "green";
    badgeLabel = mismatch ? "Update available" : "Current";
  } else if (build.loading) {
    badgeColor = "blue";
    badgeLabel = "Loading";
  }
  return (
    <Stack gap="md">
      <Paper p="lg" radius="xl" shadow="sm" withBorder>
        <Stack gap="md">
          <Group justify="space-between" align="flex-start" gap="md">
            <Stack gap={2}>
              <Title order={3}>{props.title ?? "Build info"}</Title>
              <Text c="dimmed">
                {props.description ?? "Frontend and backend build metadata for the running application."}
              </Text>
            </Stack>
            <Group gap="sm" justify="flex-end">
              <Badge color={badgeColor} variant="light">
                {badgeLabel}
              </Badge>
              <Button variant="light" onClick={() => void build.refresh()} loading={build.loading}>
                Refresh
              </Button>
              {mismatch ? (
                <Button color="yellow" variant="light" onClick={props.onReload ?? (() => reloadForNewVersion())}>
                  Reload
                </Button>
              ) : null}
            </Group>
          </Group>
          {build.error ? <Alert color="red" title="Build info request failed">{build.error}</Alert> : null}
          {build.loading && build.backend == null ? (
            <Group gap="sm">
              <Loader size="sm" />
              <Text size="sm" c="dimmed">Loading backend build info.</Text>
            </Group>
          ) : null}
          <Text size="sm" c="dimmed">
            Frontend {formatCommit(props.frontend.gitCommit)} / Backend {formatCommit(build.backend?.gitCommit)}
          </Text>
        </Stack>
      </Paper>

      <SimpleGrid cols={{ base: 1, md: 2 }} spacing="md">
        <Paper p="lg" radius="xl" shadow="sm" withBorder>
          <Stack gap="sm">
            <Title order={4}>Frontend</Title>
            <BuildInfoDetails build={props.frontend} />
          </Stack>
        </Paper>
        <Paper p="lg" radius="xl" shadow="sm" withBorder>
          <Stack gap="sm">
            <Title order={4}>Backend</Title>
            {build.backend != null ? (
              <BuildInfoDetails build={build.backend} />
            ) : (
              <Text size="sm" c="dimmed">
                Backend build info has not been loaded.
              </Text>
            )}
          </Stack>
        </Paper>
      </SimpleGrid>
    </Stack>
  );
}
