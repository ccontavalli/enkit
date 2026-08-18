import type { Transport } from "@connectrpc/connect";
import { createGrpcWebTransport } from "@connectrpc/connect-web";

/**
 * Creates a gRPC-Web transport for an application served alongside its RPC
 * endpoint. Browser credentials are included so cookie-backed services can
 * share the caller's session.
 */
export function createBrowserTransport(baseUrl: string): Transport {
  return createGrpcWebTransport({
    baseUrl,
    credentials: "include",
  });
}
