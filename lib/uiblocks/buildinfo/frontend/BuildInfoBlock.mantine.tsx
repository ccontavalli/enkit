import * as React from "react";
import { Alert, Badge, Box, Button, Group, Loader, Stack, Text } from "@mantine/core";
import type { BuildInfoClient, BuildInfo } from "./buildinfo_client";
import type { BuildInfoLike } from "./buildinfo_model";
import { formatCommit, isBuildMismatch, reloadForNewVersion } from "./buildinfo_model";
import { BuildInfoDetails } from "./BuildInfoDetails.mantine";

export type BuildInfoBlockProps = {
  client: BuildInfoClient;
  frontend: BuildInfoLike;
  intervalMs?: number;
  showDetails?: boolean;
  showMismatchBanner?: boolean;
  onReload?: () => void;
};

export function BuildInfoBlock(props: BuildInfoBlockProps) {
  const [backend, setBackend] = React.useState<BuildInfo | null>(null);
  const [loading, setLoading] = React.useState(true);
  const [error, setError] = React.useState("");

  React.useEffect(() => {
    let mounted = true;
    const refresh = async () => {
      try {
        const response = await props.client.getBuildInfo({});
        if (!mounted) {
          return;
        }
        setBackend(response);
        setLoading(false);
        setError("");
      } catch (caught) {
        if (!mounted) {
          return;
        }
        setLoading(false);
        setError(caught instanceof Error ? caught.message : String(caught));
      }
    };
    const handleFocus = () => {
      void refresh();
    };
    const handleVisibility = () => {
      if (document.visibilityState === "visible") {
        void refresh();
      }
    };

    void refresh();
    const interval = window.setInterval(refresh, props.intervalMs ?? 10 * 60 * 1000);
    window.addEventListener("focus", handleFocus);
    document.addEventListener("visibilitychange", handleVisibility);
    return () => {
      mounted = false;
      window.clearInterval(interval);
      window.removeEventListener("focus", handleFocus);
      document.removeEventListener("visibilitychange", handleVisibility);
    };
  }, [props.client, props.intervalMs]);

  const mismatch = isBuildMismatch(props.frontend, backend);
  return (
    <Stack gap="sm">
      {props.showMismatchBanner !== false && mismatch ? (
        <Alert color="yellow" variant="light">
          <Group justify="space-between" align="center" gap="sm" wrap="nowrap">
            <Text size="sm" fw={600}>
              A newer version is available. Reload to stay up to date.
            </Text>
            <Button size="xs" color="yellow" variant="light" onClick={props.onReload ?? (() => reloadForNewVersion())}>
              Reload
            </Button>
          </Group>
        </Alert>
      ) : null}
      {loading ? (
        <Box>
          <Loader size="sm" />
        </Box>
      ) : error ? (
        <Alert color="red" variant="light">{error}</Alert>
      ) : (
        <>
          <Stack gap={4}>
            <Group gap="xs" align="center">
              <Badge color={mismatch ? "yellow" : "green"} variant="light">
                {mismatch ? "Update available" : "Current"}
              </Badge>
              <Text size="sm" c="dimmed">
                Frontend {formatCommit(props.frontend.gitCommit)} / Backend {formatCommit(backend?.gitCommit)}
              </Text>
            </Group>
          </Stack>
          {props.showDetails ? <BuildInfoDetails build={backend} /> : null}
        </>
      )}
    </Stack>
  );
}
