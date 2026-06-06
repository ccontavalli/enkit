import * as React from "react";
import {
  Stack,
  Title,
} from "@mantine/core";
import type {
  RuntimeDiagnosticsClient,
  RuntimeDiagnosticsRequestOptions,
  RuntimeDiagnosticsResponse,
} from "./runtime_client";
import {
  defaultRuntimeDiagnosticsRequest,
} from "./runtime_client";
import {
  RuntimeDiagnosticsPanel,
} from "./RuntimeDiagnosticsPanel.mantine";

export type RuntimeDiagnosticsBlockProps = {
  client: RuntimeDiagnosticsClient;
  initialRequest?: RuntimeDiagnosticsRequestOptions;
  pollIntervalMs?: number;
  title?: string;
};

export function RuntimeDiagnosticsBlock(props: RuntimeDiagnosticsBlockProps) {
  const [request, setRequest] = React.useState<RuntimeDiagnosticsRequestOptions>(
    props.initialRequest ?? defaultRuntimeDiagnosticsRequest(),
  );
  const [diagnostics, setDiagnostics] = React.useState<RuntimeDiagnosticsResponse | null>(null);
  const [loading, setLoading] = React.useState(false);
  const [error, setError] = React.useState("");

  async function refresh(nextRequest: RuntimeDiagnosticsRequestOptions = request) {
    setLoading(true);
    try {
      const response = await props.client.getRuntimeDiagnostics(nextRequest);
      setDiagnostics(response);
      setError("");
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  }

  React.useEffect(() => {
    void refresh(request);
  }, [props.client, request]);

  React.useEffect(() => {
    if (props.pollIntervalMs == null || props.pollIntervalMs <= 0) {
      return;
    }
    const timer = window.setInterval(() => {
      void refresh(request);
    }, props.pollIntervalMs);
    return () => window.clearInterval(timer);
  }, [props.client, props.pollIntervalMs, request]);

  return (
    <Stack gap="md">
      {props.title ? <Title order={3}>{props.title}</Title> : null}
      <RuntimeDiagnosticsPanel
        diagnostics={diagnostics}
        loading={loading}
        error={error}
        request={request}
        onChangeRequest={setRequest}
        onRefresh={(nextRequest) => void refresh(nextRequest)}
      />
    </Stack>
  );
}
