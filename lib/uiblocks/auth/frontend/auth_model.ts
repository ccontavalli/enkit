import { Code, ConnectError } from "@connectrpc/connect";
import { AuthMethodKind, type AuthMethod } from "../proto/auth_pb";

export type AuthStage = "checking" | "authorized" | "login" | "validating";
export type AuthLoadingKind = "session" | "token" | "methods";

export type LoginErrorMessage = {
  message: string;
  action?: string | undefined;
  actionLabel?: string | undefined;
};

export type AuthMethodGroups = {
  emailEnabled: boolean;
  buttonMethods: AuthMethod[];
};

export type BrowserAuthAdapter = {
  readToken: () => string;
  clearToken: () => void;
  hasStoredCredentials: () => boolean;
  clearStoredCredentials: () => void;
  navigate: (target: string) => boolean;
};

export type BrowserAuthAdapterOptions = {
  tokenParam?: string | undefined;
  hasStoredCredentials?: (() => boolean) | undefined;
  clearStoredCredentials?: (() => void) | undefined;
  navigate?: ((target: string) => boolean) | undefined;
};

export function authTargetFromURL(href: string): string {
  return new URL(href).searchParams.get("target") ?? "";
}

export function createBrowserAuthAdapter(options: BrowserAuthAdapterOptions = {}): BrowserAuthAdapter {
  const tokenParam = options.tokenParam ?? "token";
  return {
    readToken: () => {
      if (typeof window === "undefined") {
        return "";
      }
      return new URL(window.location.href).searchParams.get(tokenParam) ?? "";
    },
    clearToken: () => {
      if (typeof window === "undefined") {
        return;
      }
      const url = new URL(window.location.href);
      url.searchParams.delete(tokenParam);
      window.history.replaceState(window.history.state, "", `${url.pathname}${url.search}${url.hash}`);
    },
    hasStoredCredentials: options.hasStoredCredentials ?? (() => true),
    clearStoredCredentials: options.clearStoredCredentials ?? (() => undefined),
    navigate: options.navigate ?? ((target) => {
      if (typeof window === "undefined" || target.trim() === "") {
        return false;
      }
      const destination = new URL(target, window.location.href);
      const current = new URL(window.location.href);
      if (destination.href === current.href) {
        return false;
      }
      window.location.assign(target);
      return true;
    }),
  };
}

export function isAuthenticationError(err: unknown): boolean {
  return err instanceof ConnectError && (err.code === Code.Unauthenticated || err.code === Code.PermissionDenied);
}

export function sessionErrorMessage(err: unknown): LoginErrorMessage {
  if (err instanceof ConnectError && err.code === Code.Unavailable) {
    return { message: "Authorization is temporarily unavailable. Try again in a moment." };
  }
  return { message: "Could not load your session. Refresh or request a new link." };
}

export function tokenValidationErrorMessage(err: unknown): LoginErrorMessage {
  if (err instanceof ConnectError && err.code === Code.Unavailable) {
    return { message: "Authorization is temporarily unavailable. Refresh to try this sign-in link again." };
  }
  return { message: "Could not validate this sign-in link. Refresh to try again." };
}

export function initialAuthStage(token: string, hasStoredCredentials: boolean, forceLogin = false): AuthStage {
  if (forceLogin) {
    return "login";
  }
  if (token.trim() !== "") {
    return "validating";
  }
  return hasStoredCredentials ? "checking" : "login";
}

export function groupAuthMethods(methods: readonly AuthMethod[]): AuthMethodGroups {
  return {
    emailEnabled: methods.some((method) => method.kind === AuthMethodKind.EMAIL),
    buttonMethods: methods.filter((method) => method.kind === AuthMethodKind.OAUTH || method.kind === AuthMethodKind.REDIRECT),
  };
}

export function loginDescription(methods: readonly AuthMethod[]): string {
  const grouped = groupAuthMethods(methods);
  if (grouped.emailEnabled && grouped.buttonMethods.length > 0) {
    return "Use a provider or enter your email address to sign in.";
  }
  if (grouped.buttonMethods.length > 0) {
    return "Use a provider to sign in.";
  }
  if (grouped.emailEnabled) {
    return "Enter your email address to receive a sign-in link.";
  }
  return "Authentication is required, but no login methods are configured on the server.";
}

export function loginRequestErrorMessage(err: unknown): LoginErrorMessage {
  if (err instanceof ConnectError) {
    switch (err.code) {
      case Code.InvalidArgument:
        return { message: "Enter a valid email address." };
      case Code.PermissionDenied:
        return { message: "This email is not authorized." };
      case Code.FailedPrecondition:
        return { message: "Sign-in is not available right now." };
      case Code.ResourceExhausted:
        return { message: "A sign-in link was sent recently. Wait before trying again." };
      case Code.Unavailable:
        return { message: "Cannot reach the server. Try again in a moment." };
      default:
        break;
    }
  }
  return { message: "Could not send the sign-in link. Try again." };
}

export function resendCooldownRemainingSeconds(untilUnixMs: number, nowUnixMs: number): number {
  if (!Number.isFinite(untilUnixMs) || !Number.isFinite(nowUnixMs)) {
    return 0;
  }
  return Math.max(0, Math.ceil((untilUnixMs - nowUnixMs) / 1000));
}

export function resendCooldownUntilUnixMs(resendCooldownSeconds: number, nowUnixMs: number): number {
  if (!Number.isFinite(resendCooldownSeconds) || resendCooldownSeconds <= 0) {
    return 0;
  }
  return nowUnixMs + resendCooldownSeconds * 1000;
}
