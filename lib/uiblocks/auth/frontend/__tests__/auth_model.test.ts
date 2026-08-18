import { Code, ConnectError } from "@connectrpc/connect";
import {
  authTargetFromURL,
  createBrowserAuthAdapter,
  groupAuthMethods,
  initialAuthStage,
  loginRequestErrorMessage,
  resendCooldownRemainingSeconds,
  resendCooldownUntilUnixMs,
  sessionErrorMessage,
  tokenValidationErrorMessage,
} from "../auth_model";
import { AuthMethodKind, type AuthMethod } from "../../proto/auth_pb";

function method(kind: AuthMethodKind): AuthMethod {
  return { kind } as AuthMethod;
}

describe("auth model", () => {
  it("leaves an omitted login target for the backend to resolve", () => {
    expect(authTargetFromURL("https://app.example/login")).toBe("");
    expect(authTargetFromURL("https://app.example/login?target=%2Fdashboard")).toBe("/dashboard");
  });

  it("groups alternative methods and chooses initial stages", () => {
    const grouped = groupAuthMethods([
      method(AuthMethodKind.EMAIL),
      method(AuthMethodKind.OAUTH),
      method(AuthMethodKind.REDIRECT),
    ]);
    expect(grouped.emailEnabled).toBe(true);
    expect(grouped.buttonMethods).toHaveLength(2);
    expect(initialAuthStage(" token ", false)).toBe("validating");
    expect(initialAuthStage("", true)).toBe("checking");
    expect(initialAuthStage("", false)).toBe("login");
  });

  it("maps errors and server cooldowns", () => {
    expect(loginRequestErrorMessage(new ConnectError("denied", Code.PermissionDenied)).message).toBe("This email is not authorized.");
    expect(loginRequestErrorMessage(new ConnectError("slow down", Code.ResourceExhausted)).message).toContain("sent recently");
    expect(sessionErrorMessage(new ConnectError("offline", Code.Unavailable)).message).toContain("temporarily unavailable");
    expect(tokenValidationErrorMessage(new ConnectError("offline", Code.Unavailable)).message).toContain("Refresh");
    expect(resendCooldownUntilUnixMs(30, 1000)).toBe(31_000);
    expect(resendCooldownUntilUnixMs(0, 1000)).toBe(0);
    expect(resendCooldownRemainingSeconds(31_000, 1_500)).toBe(30);
  });

  it("reads and consumes the browser token without dropping other URL state", () => {
    window.history.replaceState({}, "", "/login?token=secret&target=%2Fapp#top");
    const adapter = createBrowserAuthAdapter();
    expect(adapter.readToken()).toBe("secret");
    adapter.clearToken();
    expect(window.location.pathname + window.location.search + window.location.hash).toBe("/login?target=%2Fapp#top");
    expect(adapter.navigate("/login?target=%2Fapp#top")).toBe(false);
    window.history.replaceState({}, "", "/");
    expect(adapter.navigate("/")).toBe(false);
  });
});
