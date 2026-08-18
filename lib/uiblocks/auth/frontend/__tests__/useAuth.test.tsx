import * as React from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { act, render, screen, waitFor } from "@testing-library/react";
import type { AuthClient } from "../auth_client";
import type { BrowserAuthAdapter } from "../auth_model";
import { useAuth, type UseAuthResult } from "../useAuth.react";
import type { Profile } from "../../proto/auth_pb";

function Harness(props: {
  client: AuthClient;
  browser: BrowserAuthAdapter;
  onState: (state: UseAuthResult) => void;
  target?: string;
  onAuthorized?: (profile: Profile, target: string) => void;
}) {
  const auth = useAuth({
    client: props.client,
    browser: props.browser,
    target: props.target,
    onAuthorized: props.onAuthorized,
  });
  React.useEffect(() => props.onState(auth), [auth, props]);
  return <div>{auth.loadingKind ?? auth.stage}</div>;
}

function fakeBrowser(token = "", stored = false): BrowserAuthAdapter & {
  clearToken: jest.Mock;
  clearStoredCredentials: jest.Mock;
  navigate: jest.Mock;
} {
  return {
    readToken: () => token,
    clearToken: jest.fn(),
    hasStoredCredentials: () => stored,
    clearStoredCredentials: jest.fn(),
    navigate: jest.fn(() => true),
  };
}

describe("useAuth", () => {
  it("keeps login behind method discovery and preserves sent feedback", async () => {
    let resolveMethods: ((value: { methods: []; target: string }) => void) | undefined;
    const client = {
      getAuthMethods: jest.fn(() => new Promise((resolve) => {
        resolveMethods = resolve;
      })),
      requestEmailLogin: jest.fn().mockResolvedValue({
        resendCooldownSeconds: 30,
      }),
    } as unknown as AuthClient;
    let state: UseAuthResult | undefined;
    render(
      <Harness
        client={client}
        browser={fakeBrowser()}
        onState={(next) => {
          state = next;
        }}
      />,
    );
    expect(screen.getByText("methods")).toBeInTheDocument();
    await act(async () => resolveMethods?.({ methods: [], target: "/" }));
    await waitFor(() => expect(screen.getByText("login")).toBeInTheDocument());

    act(() => state?.setLoginEmail("USER@example.com"));
    await act(async () => state?.submitEmailLogin());
    await waitFor(() => {
      expect(state?.loginSent).toBe("user@example.com");
    });
    act(() => state?.setLoginEmail("another@example.com"));
    expect(state?.loginSent).toBe("user@example.com");
  });

  it("hands a non-current token target to browser navigation", async () => {
    const browser = fakeBrowser("token", false);
    const client = {
      getAuthMethods: jest.fn().mockResolvedValue({ methods: [], target: "/" }),
      validateToken: jest.fn().mockResolvedValue({ target: "/app" }),
      getProfile: jest.fn(),
    } as unknown as AuthClient;
    render(
      <Harness client={client} browser={browser} onState={() => undefined} />,
    );

    await waitFor(() => {
      expect(browser.navigate).toHaveBeenCalledWith("/app");
    });
    expect(browser.clearToken).toHaveBeenCalled();
    expect(client.getProfile).not.toHaveBeenCalled();
    expect(screen.getByText("token")).toBeInTheDocument();
  });

  it("retries token validation after StrictMode effect cleanup", async () => {
    const browser = fakeBrowser("token", false);
    const client = {
      getAuthMethods: jest.fn().mockResolvedValue({ methods: [], target: "/" }),
      validateToken: jest.fn().mockResolvedValue({ target: "/app" }),
      getProfile: jest.fn(),
    } as unknown as AuthClient;

    render(
      <React.StrictMode>
        <Harness client={client} browser={browser} onState={() => undefined} />
      </React.StrictMode>,
    );

    await waitFor(() => {
      expect(browser.navigate).toHaveBeenCalledWith("/app");
    });
    expect(client.validateToken).toHaveBeenCalledTimes(1);
  });

  it("verifies the issued session when navigation is unnecessary", async () => {
    const browser = fakeBrowser("token", false);
    browser.navigate.mockReturnValue(false);
    const client = {
      getAuthMethods: jest.fn().mockResolvedValue({ methods: [], target: "/" }),
      validateToken: jest.fn().mockResolvedValue({ target: "/" }),
      getProfile: jest.fn().mockResolvedValue({
        email: "user@example.com",
        username: "",
        organization: "",
        groups: [],
      }),
    } as unknown as AuthClient;
    render(
      <Harness client={client} browser={browser} onState={() => undefined} />,
    );

    await waitFor(() => expect(client.getProfile).toHaveBeenCalled());
    await waitFor(() => {
      expect(screen.getByText("authorized")).toBeInTheDocument();
    });
  });

  it("consumes an invalid token and presents a stable message", async () => {
    const browser = fakeBrowser("bad-token", false);
    const client = {
      getAuthMethods: jest.fn().mockResolvedValue({ methods: [], target: "/" }),
      validateToken: jest.fn().mockRejectedValue(
        new ConnectError("internal token details", Code.PermissionDenied),
      ),
    } as unknown as AuthClient;
    let state: UseAuthResult | undefined;
    render(
      <Harness
        client={client}
        browser={browser}
        onState={(next) => {
          state = next;
        }}
      />,
    );
    await waitFor(() => expect(screen.getByText("login")).toBeInTheDocument());
    expect(browser.clearToken).toHaveBeenCalled();
    expect(state?.authError?.message).toBe(
      "That sign-in link did not work. Request a new one.",
    );
  });

  it("retains a sign-in token when authorization is unavailable", async () => {
    const browser = fakeBrowser("token", false);
    const client = {
      getAuthMethods: jest.fn().mockResolvedValue({ methods: [], target: "/" }),
      validateToken: jest.fn().mockRejectedValue(
        new ConnectError("database unavailable", Code.Unavailable),
      ),
    } as unknown as AuthClient;
    let state: UseAuthResult | undefined;
    render(
      <Harness
        client={client}
        browser={browser}
        onState={(next) => {
          state = next;
        }}
      />,
    );

    await waitFor(() => expect(screen.getByText("login")).toBeInTheDocument());
    expect(browser.clearToken).not.toHaveBeenCalled();
    expect(state?.authError?.message).toContain("Refresh");
  });

  it("clears rejected stored credentials and reloads methods", async () => {
    const browser = fakeBrowser("", true);
    const client = {
      getAuthMethods: jest.fn().mockResolvedValue({ methods: [], target: "/" }),
      getProfile: jest.fn().mockRejectedValue(
        new ConnectError("expired", Code.Unauthenticated),
      ),
      logout: jest.fn().mockResolvedValue({}),
    } as unknown as AuthClient;
    render(
      <Harness client={client} browser={browser} onState={() => undefined} />,
    );
    await waitFor(() => expect(screen.getByText("login")).toBeInTheDocument());
    expect(browser.clearStoredCredentials).toHaveBeenCalled();
    expect(client.logout).toHaveBeenCalledTimes(1);
    expect(client.getAuthMethods).toHaveBeenCalledTimes(2);
  });

  it("returns to login when rejected-cookie cleanup fails", async () => {
    const browser = fakeBrowser("", true);
    const client = {
      getAuthMethods: jest.fn().mockResolvedValue({ methods: [], target: "/" }),
      getProfile: jest.fn().mockRejectedValue(new ConnectError("revoked", Code.PermissionDenied)),
      logout: jest.fn().mockRejectedValue(new Error("network failure")),
    } as unknown as AuthClient;
    render(<Harness client={client} browser={browser} onState={() => undefined} />);
    await waitFor(() => expect(screen.getByText("login")).toBeInTheDocument());
    expect(client.logout).toHaveBeenCalledTimes(1);
    expect(browser.clearStoredCredentials).toHaveBeenCalled();
  });

  it("retains stored credentials when authorization is unavailable", async () => {
    const browser = fakeBrowser("", true);
    const client = {
      getAuthMethods: jest.fn().mockResolvedValue({ methods: [], target: "/" }),
      getProfile: jest.fn().mockRejectedValue(
        new ConnectError("database unavailable", Code.Unavailable),
      ),
      logout: jest.fn().mockResolvedValue({}),
    } as unknown as AuthClient;
    let state: UseAuthResult | undefined;
    render(
      <Harness
        client={client}
        browser={browser}
        onState={(next) => {
          state = next;
        }}
      />,
    );

    await waitFor(() => expect(screen.getByText("login")).toBeInTheDocument());
    expect(client.logout).not.toHaveBeenCalled();
    expect(browser.clearStoredCredentials).not.toHaveBeenCalled();
    expect(state?.authError?.message).toContain("temporarily unavailable");
  });

  it("clears local state even when the logout RPC fails", async () => {
    const browser = fakeBrowser("", true);
    const client = {
      getAuthMethods: jest.fn().mockResolvedValue({ methods: [], target: "/" }),
      getProfile: jest.fn().mockResolvedValue({
        email: "user@example.com",
        username: "",
        organization: "",
        groups: [],
      }),
      logout: jest.fn().mockRejectedValue(new Error("network failure")),
    } as unknown as AuthClient;
    let state: UseAuthResult | undefined;
    render(
      <Harness
        client={client}
        browser={browser}
        onState={(next) => {
          state = next;
        }}
      />,
    );
    await waitFor(() => {
      expect(screen.getByText("authorized")).toBeInTheDocument();
    });

    await act(async () => {
      await expect(state?.logout()).rejects.toThrow("network failure");
    });
    expect(browser.clearStoredCredentials).toHaveBeenCalled();
    expect(screen.getByText("login")).toBeInTheDocument();
  });

  it("stops the resend timer when its deadline expires", async () => {
    jest.useFakeTimers();
    jest.setSystemTime(new Date("2026-07-27T12:00:00Z"));
    const clearInterval = jest.spyOn(window, "clearInterval");
    const client = {
      getAuthMethods: jest.fn().mockResolvedValue({ methods: [], target: "/" }),
      requestEmailLogin: jest.fn().mockResolvedValue({
        resendCooldownSeconds: 2,
      }),
    } as unknown as AuthClient;
    let state: UseAuthResult | undefined;
    render(
      <Harness
        client={client}
        browser={fakeBrowser()}
        onState={(next) => {
          state = next;
        }}
      />,
    );
    await act(async () => {
      await Promise.resolve();
    });
    act(() => state?.setLoginEmail("user@example.com"));
    await act(async () => state?.submitEmailLogin());
    expect(state?.cooldownRemainingSeconds).toBe(2);

    await act(async () => {
      jest.advanceTimersByTime(2_000);
    });
    expect(state?.cooldownRemainingSeconds).toBe(0);
    expect(clearInterval).toHaveBeenCalled();
    clearInterval.mockRestore();
    jest.useRealTimers();
  });

  it("uses only the server-resolved target for an existing session", async () => {
    const onAuthorized = jest.fn();
    const client = {
      getAuthMethods: jest.fn().mockResolvedValue({
        methods: [],
        target: "/validated",
      }),
      getProfile: jest.fn().mockResolvedValue({
        email: "user@example.com",
        username: "",
        organization: "",
        groups: [],
      }),
    } as unknown as AuthClient;

    render(
      <Harness
        client={client}
        browser={fakeBrowser("", true)}
        target="https://attacker.example/"
        onAuthorized={onAuthorized}
        onState={() => undefined}
      />,
    );

    await waitFor(() => expect(onAuthorized).toHaveBeenCalled());
    expect(onAuthorized.mock.calls[0]?.[1]).toBe("/validated");
  });

  it("fails closed when target validation fails for an existing session", async () => {
    const onAuthorized = jest.fn();
    const client = {
      getAuthMethods: jest.fn().mockRejectedValue(
        new ConnectError("target is not allowed", Code.InvalidArgument),
      ),
      getProfile: jest.fn().mockResolvedValue({
        email: "user@example.com",
        username: "",
        organization: "",
        groups: [],
      }),
    } as unknown as AuthClient;

    render(
      <Harness
        client={client}
        browser={fakeBrowser("", true)}
        target="https://attacker.example/"
        onAuthorized={onAuthorized}
        onState={() => undefined}
      />,
    );

    await waitFor(() => expect(screen.getByText("login")).toBeInTheDocument());
    expect(client.getProfile).not.toHaveBeenCalled();
    expect(onAuthorized).not.toHaveBeenCalled();
  });
});
