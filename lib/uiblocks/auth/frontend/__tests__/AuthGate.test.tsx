import * as React from "react";
import { MantineProvider } from "@mantine/core";
import { act, render, screen, waitFor } from "@testing-library/react";
import { AuthGate } from "../AuthGate.mantine";
import type { AuthClient } from "../auth_client";

function renderGate(node: React.ReactNode) {
  return render(<MantineProvider>{node}</MantineProvider>);
}

describe("AuthGate", () => {
  it("uses a top progress state while methods are loading", () => {
    const client = {
      getAuthMethods: jest.fn(() => new Promise(() => undefined)),
    } as unknown as AuthClient;
    renderGate(
      <AuthGate
        client={client}
        hasStoredCredentials={false}
        presentation={{
          loading: {
            methods: {
              title: "Options",
              description: "Custom methods loading",
            },
          },
        }}
      >
        Content
      </AuthGate>,
    );

    expect(screen.getByRole("progressbar")).toHaveAttribute(
      "aria-label",
      "Options: Custom methods loading",
    );
    expect(document.querySelector(".enkit-auth-progress-indicator"))
      .toBeInTheDocument();
  });

  it("exposes complete login state to a custom renderer", async () => {
    const client = {
      getAuthMethods: jest.fn().mockResolvedValue({ methods: [], target: "/" }),
    } as unknown as AuthClient;
    renderGate(
      <AuthGate
        client={client}
        hasStoredCredentials={false}
        renderLogin={(state) => (
          <button type="button" onClick={state.onSubmitLogin}>
            {state.methodsError ?? "Custom login"}
          </button>
        )}
      >
        Content
      </AuthGate>,
    );

    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Custom login" }))
        .toBeInTheDocument();
    });
  });

  it("holds the source background and ends the login transition", async () => {
    jest.useFakeTimers();
    let resolveMethods: ((value: { methods: []; target: string }) => void) | undefined;
    const client = {
      getAuthMethods: jest.fn(() => new Promise((resolve) => {
        resolveMethods = resolve;
      })),
    } as unknown as AuthClient;
    const { container } = renderGate(
      <AuthGate
        client={client}
        hasStoredCredentials={false}
        transitionFromHome
      >
        Content
      </AuthGate>,
    );

    expect(container.querySelector("[aria-hidden='true']")).toBeInTheDocument();
    await act(async () => resolveMethods?.({ methods: [], target: "/" }));
    expect(container.querySelector(".enkit-auth-login-screen"))
      .toHaveAttribute("data-transition-from-home", "true");

    act(() => jest.advanceTimersByTime(420));
    expect(container.querySelector(".enkit-auth-login-screen"))
      .toHaveAttribute("data-transition-from-home", "false");
    jest.useRealTimers();
  });
});
