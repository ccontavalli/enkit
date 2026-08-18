import * as React from "react";
import { Box } from "@mantine/core";
import type { AuthClient } from "./auth_client";
import {
  LoginPanel,
  resolveLoginPresentation,
  type LoginPresentationOptions,
} from "./LoginPanel.mantine";
import {
  defaultLoginVisualConfig,
  type LoginViewState,
  type LoginVisualConfig,
} from "./LoginView.mantine";
import { useAuth, type UseAuthResult } from "./useAuth.react";
import type {
  AuthLoadingKind,
  BrowserAuthAdapter,
  LoginErrorMessage,
} from "./auth_model";
import type { Profile } from "../proto/auth_pb";

export type AuthGateProps = {
  client: AuthClient;
  browser?: BrowserAuthAdapter | undefined;
  target?: string | undefined;
  token?: string | undefined;
  hasStoredCredentials?: boolean | undefined;
  forceLogin?: boolean | undefined;
  transitionFromHome?: boolean | undefined;
  presentation?: LoginPresentationOptions | undefined;
  loginVisual?: Partial<LoginVisualConfig> | undefined;
  loginErrorMessage?: ((err: unknown) => LoginErrorMessage) | undefined;
  onAuthorized?: ((profile: Profile, target: string) => void) | undefined;
  onFeedbackAction?: ((action: string) => void) | undefined;
  renderLoading?: ((kind: AuthLoadingKind) => React.ReactNode) | undefined;
  renderLogin?: ((state: LoginViewState) => React.ReactNode) | undefined;
  children: React.ReactNode | ((auth: UseAuthResult) => React.ReactNode);
};

function AuthLoadingScreen(props: {
  title: string;
  description: string;
  visual: LoginVisualConfig;
}) {
  const label = props.description.trim() === ""
    ? props.title
    : `${props.title}: ${props.description}`;
  return (
    <>
      <style>{`
        @keyframes enkit-auth-progress {
          0% {
            transform: translateX(-120%) scaleX(0.42);
          }
          45% {
            transform: translateX(54vw) scaleX(0.86);
          }
          100% {
            transform: translateX(120vw) scaleX(0.36);
          }
        }
        .enkit-auth-progress-indicator {
          animation:
            enkit-auth-progress 1.18s
            cubic-bezier(0.65, 0, 0.35, 1) infinite;
        }
        @media (prefers-reduced-motion: reduce) {
          .enkit-auth-progress-indicator {
            animation-duration: 2.4s;
          }
        }
      `}</style>
      <Box
        aria-label={label}
        aria-valuetext={label}
        role="progressbar"
        mih="100vh"
        style={{ background: props.visual.background }}
      >
        <Box
          h={props.visual.progressHeight}
          pos="fixed"
          top={0}
          left={0}
          right={0}
          style={{
            overflow: "hidden",
            pointerEvents: "none",
            zIndex: 10000,
          }}
        >
          <Box
            className="enkit-auth-progress-indicator"
            h="100%"
            w="38%"
            style={{
              background: props.visual.progressBackground,
              boxShadow: props.visual.progressShadow,
              transformOrigin: "center center",
            }}
          />
        </Box>
      </Box>
    </>
  );
}

export function AuthGate(props: AuthGateProps) {
  const auth = useAuth({
    client: props.client,
    browser: props.browser,
    target: props.target,
    token: props.token,
    hasStoredCredentials: props.hasStoredCredentials,
    forceLogin: props.forceLogin,
    loginErrorMessage: props.loginErrorMessage,
    onAuthorized: props.onAuthorized,
  });
  const presentation = resolveLoginPresentation(props.presentation);
  const visual = { ...defaultLoginVisualConfig, ...props.loginVisual };
  const [transitionActive, setTransitionActive] = React.useState(
    props.transitionFromHome ?? false,
  );

  React.useEffect(() => {
    if (props.transitionFromHome) {
      setTransitionActive(true);
    }
  }, [props.transitionFromHome]);

  React.useEffect(() => {
    if (!transitionActive || auth.stage !== "login" || !auth.methodsReady) {
      return undefined;
    }
    const timer = window.setTimeout(() => setTransitionActive(false), 420);
    return () => window.clearTimeout(timer);
  }, [auth.methodsReady, auth.stage, transitionActive]);

  if (auth.stage === "authorized") {
    return typeof props.children === "function"
      ? props.children(auth)
      : props.children;
  }

  if (auth.loadingKind != null) {
    if (props.renderLoading) {
      return props.renderLoading(auth.loadingKind);
    }
    if (transitionActive && auth.loadingKind !== "token") {
      return (
        <Box
          aria-hidden="true"
          mih="100vh"
          style={{ background: visual.background }}
        />
      );
    }
    const copy = presentation.loading[auth.loadingKind];
    return (
      <AuthLoadingScreen
        title={copy.title}
        description={copy.description}
        visual={visual}
      />
    );
  }

  const loginState: LoginViewState = {
    methods: auth.methods,
    methodsError: auth.methodsError,
    authError: auth.authError,
    transitionFromHome: transitionActive,
    loginCooldownRemainingSeconds: auth.cooldownRemainingSeconds,
    loginEmail: auth.loginEmail,
    loginLoading: auth.loginLoading,
    loginSent: auth.loginSent,
    canSubmitEmail: auth.canSubmitEmail,
    onLoginEmailChange: auth.setLoginEmail,
    onSubmitLogin: () => void auth.submitEmailLogin(),
  };

  if (props.renderLogin) {
    return props.renderLogin(loginState);
  }
  return (
    <LoginPanel
      {...loginState}
      presentation={props.presentation}
      visual={props.loginVisual}
      onFeedbackAction={props.onFeedbackAction}
    />
  );
}
