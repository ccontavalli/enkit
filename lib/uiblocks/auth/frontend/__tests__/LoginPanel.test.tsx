import * as React from "react";
import { MantineProvider } from "@mantine/core";
import {
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import {
  LoginPanel,
  defaultLoginPresentation,
  resolveLoginPresentation,
} from "../LoginPanel.mantine";
import {
  LoginView,
  defaultLoginVisualConfig,
  type LoginViewContent,
  type LoginViewState,
} from "../LoginView.mantine";
import { AuthMethodKind, type AuthMethod } from "../../proto/auth_pb";

function method(
  id: string,
  kind: AuthMethodKind,
  displayName = "",
): AuthMethod {
  return {
    id,
    kind,
    displayName,
    authUrl: `/login/${id}`,
  } as AuthMethod;
}

function loginState(
  overrides: Partial<LoginViewState> = {},
): LoginViewState {
  return {
    methods: [method("email", AuthMethodKind.EMAIL)],
    methodsError: null,
    authError: null,
    transitionFromHome: false,
    loginCooldownRemainingSeconds: 0,
    loginEmail: "",
    loginLoading: false,
    loginSent: null,
    canSubmitEmail: false,
    onLoginEmailChange: jest.fn(),
    onSubmitLogin: jest.fn(),
    ...overrides,
  };
}

function renderWithMantine(node: React.ReactNode) {
  return render(<MantineProvider>{node}</MantineProvider>);
}

describe("LoginPanel", () => {
  it("turns primitive presentation values into the login surface", async () => {
    renderWithMantine(
      <LoginPanel
        {...loginState()}
        presentation={{
          productName: "Example",
          badge: "Example access",
          logo: { src: "/logo.png", alt: "Example logo" },
          brandHeading: "Enter Example",
          brandDescription: "A configured product description.",
          formHeading: "Continue",
          formDescription: "Choose how to authenticate.",
        }}
      />,
    );

    expect(screen.getByText("Example access")).toBeInTheDocument();
    expect(screen.getByText("Enter Example")).toBeInTheDocument();
    expect(screen.getByText("Continue")).toBeInTheDocument();
    expect(screen.getByText("Choose how to authenticate."))
      .toBeInTheDocument();
    expect(screen.getByAltText("Example logo")).toBeInTheDocument();
    await waitFor(() => expect(screen.getByLabelText("Email")).toHaveFocus());
  });

  it("renders every supported method combination", () => {
    renderWithMantine(
      <LoginPanel
        {...loginState({
          methods: [
            method("email", AuthMethodKind.EMAIL),
            method("google", AuthMethodKind.OAUTH, "Google"),
            method("github", AuthMethodKind.OAUTH, "GitHub"),
            method("company", AuthMethodKind.REDIRECT, "Company SSO"),
          ],
        })}
      />,
    );

    expect(screen.getByLabelText("Email")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Continue with Google" }))
      .toHaveAttribute("href", "/login/google");
    expect(screen.getByRole("link", { name: "Continue with GitHub" }))
      .toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Continue with Company SSO" }))
      .toBeInTheDocument();
  });

  it("renders provider-only and redirector-only login surfaces", () => {
    const view = renderWithMantine(
      <LoginPanel
        {...loginState({
          methods: [
            method("google", AuthMethodKind.OAUTH, "Google"),
          ],
        })}
      />,
    );
    expect(screen.queryByLabelText("Email")).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Continue with Google" }))
      .toBeInTheDocument();

    view.rerender(
      <MantineProvider>
        <LoginPanel
          {...loginState({
            methods: [
              method("company", AuthMethodKind.REDIRECT, "Company SSO"),
            ],
          })}
        />
      </MantineProvider>,
    );
    expect(screen.queryByLabelText("Email")).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Continue with Company SSO" }))
      .toBeInTheDocument();
  });

  it("keeps the established responsive layout contract neutral", () => {
    const { container } = renderWithMantine(
      <LoginPanel
        {...loginState({
          authError: { message: "Not authorized." },
          transitionFromHome: true,
        })}
      />,
    );
    const screenElement = container.querySelector(
      ".enkit-auth-login-screen",
    );
    const styles = Array.from(container.querySelectorAll("style"))
      .map((element) => element.textContent)
      .join("\n");

    expect(defaultLoginPresentation.productName).toBe("Application");
    expect(resolveLoginPresentation({ productName: "Example" }).badge)
      .toBe("Example");
    expect(resolveLoginPresentation({ badge: null }).badge).toBeNull();
    expect(defaultLoginVisualConfig.cardMaxWidth).toBe(980);
    expect(defaultLoginVisualConfig.cardMinHeight).toBe(380);
    expect(defaultLoginVisualConfig.feedbackHeight).toBe(38);
    expect(defaultLoginVisualConfig.mobileFeedbackHeight).toBe(58);
    expect(defaultLoginVisualConfig.transitionDurationMs).toBe(360);
    expect(defaultLoginVisualConfig.progressHeight).toBe(5);
    expect(screenElement).toHaveAttribute(
      "data-transition-from-home",
      "true",
    );
    expect(screenElement).toHaveAttribute(
      "data-has-login-feedback",
      "true",
    );
    expect(styles).toContain("@media (max-width: 47.99em)");
    expect(styles).toContain("position: fixed !important");
    expect(styles).toContain("@media (prefers-reduced-motion: reduce)");
  });
});

describe("LoginView", () => {
  it("accepts React content without replacing authentication behavior", () => {
    const onSubmitLogin = jest.fn();
    const onFeedbackAction = jest.fn();
    const content: LoginViewContent = {
      logo: <span data-testid="custom-logo">L</span>,
      badge: <strong>Custom badge</strong>,
      brandHeading: <span>Custom brand heading</span>,
      brandDescription: <em>Custom brand description</em>,
      formEyebrow: <span>Custom eyebrow</span>,
      formHeading: <span>Custom form heading</span>,
      formDescription: <span>Custom form description</span>,
      emailLabel: <span>Email address</span>,
      emailPlaceholder: "account@example.com",
      submitLabel: <span>Request link</span>,
      noMethodsMessage: <span>No methods</span>,
      methodsErrorMessage: <span>Methods failed</span>,
      defaultActionLabel: <span>Details</span>,
      providerLabel: (provider) => (
        <span>Use {provider.displayName}</span>
      ),
      sentMessage: (email) => <span>Sent to {email}</span>,
      cooldownLabel: (seconds) => <span>Wait {seconds}</span>,
    };

    renderWithMantine(
      <LoginView
        state={loginState({
          authError: {
            message: "Authorization required.",
            action: "request_access",
          },
          canSubmitEmail: true,
          loginEmail: "user@example.com",
          onSubmitLogin,
        })}
        content={content}
        onFeedbackAction={onFeedbackAction}
      />,
    );

    expect(screen.getByTestId("custom-logo")).toBeInTheDocument();
    expect(screen.getByText("Custom brand heading")).toBeInTheDocument();
    fireEvent.submit(screen.getByRole("button", { name: "Request link" })
      .closest("form") as HTMLFormElement);
    expect(onSubmitLogin).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole("button", { name: "Details" }));
    expect(onFeedbackAction).toHaveBeenCalledWith("request_access");
  });
});
