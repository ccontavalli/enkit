import { createPromiseClient, type Transport } from "@connectrpc/connect";
import { AuthService } from "../proto/auth_connect";

export type { Transport } from "@connectrpc/connect";

export type {
  AuthMethod,
  GetAuthMethodsResponse,
  Profile,
  RequestEmailLoginResponse,
  ValidateTokenResponse,
} from "../proto/auth_pb";

export { AuthMethodKind } from "../proto/auth_pb";

export function createAuthClient(transport: Transport) {
  return createPromiseClient(AuthService, transport);
}

export type AuthClient = ReturnType<typeof createAuthClient>;
