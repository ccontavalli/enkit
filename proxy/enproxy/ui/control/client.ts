import { createGrpcWebTransport } from "@connectrpc/connect-web";

export function createTransport(baseUrl: string) {
  return createGrpcWebTransport({
    baseUrl,
    credentials: "include",
  });
}
