import { createPromiseClient, type Transport } from "@connectrpc/connect";
import { RuntimeDiagnostics } from "lib/uiblocks/runtime/proto/runtime_connect";
import { RuntimeGoroutineGroupingMode } from "lib/uiblocks/runtime/proto/runtime_pb";

export type { Transport } from "@connectrpc/connect";

export type {
  RuntimeChildProcess,
  RuntimeDiagnosticsConfig,
  RuntimeDiagnosticsData,
  RuntimeDiagnosticsResponse,
  RuntimeGoroutineGroup,
  RuntimeThread,
} from "lib/uiblocks/runtime/proto/runtime_pb";

export { RuntimeGoroutineGroupingMode } from "lib/uiblocks/runtime/proto/runtime_pb";

export type RuntimeDiagnosticsRequestOptions = {
  goroutineGroupLimit: number;
  goroutineGroupingMode: RuntimeGoroutineGroupingMode;
  goroutineRowFilter: string;
  threadLimit: number;
  childProcessLimit: number;
};

export function defaultRuntimeDiagnosticsRequest(): RuntimeDiagnosticsRequestOptions {
  return {
    goroutineGroupLimit: 0,
    goroutineGroupingMode: RuntimeGoroutineGroupingMode.UNSPECIFIED,
    goroutineRowFilter: "",
    threadLimit: 0,
    childProcessLimit: 0,
  };
}

export function createRuntimeDiagnosticsClient(transport: Transport) {
  return createPromiseClient(RuntimeDiagnostics, transport);
}

export type RuntimeDiagnosticsClient = ReturnType<typeof createRuntimeDiagnosticsClient>;
