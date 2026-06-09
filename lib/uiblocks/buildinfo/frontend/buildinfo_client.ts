import { createPromiseClient, type Transport } from "@connectrpc/connect";
import { BuildInfoService } from "../proto/buildinfo_connect";

export type { Transport } from "@connectrpc/connect";

export type {
  BuildInfo,
} from "../proto/buildinfo_pb";

export function createBuildInfoClient(transport: Transport) {
  return createPromiseClient(BuildInfoService, transport);
}

export type BuildInfoClient = ReturnType<typeof createBuildInfoClient>;
