import * as React from "react";
import {
  Box,
  Button,
  Center,
  Group,
  Paper,
  SimpleGrid,
  Stack,
  Text,
  TextInput,
  Title,
} from "@mantine/core";
import type { AuthMethod } from "../proto/auth_pb";
import {
  groupAuthMethods,
  type LoginErrorMessage,
} from "./auth_model";

export type LoginVisualConfig = {
  background: string;
  cardBackground: string;
  cardBorder: string;
  cardShadow: string;
  cardRadius: string | number;
  cardMaxWidth: number;
  cardMinHeight: number;
  brandBackground: string;
  brandBorder: string;
  formBackground: string;
  errorBackground: string;
  successBackground: string;
  feedbackHeight: number;
  mobileFeedbackHeight: number;
  mobileBreakpointEm: number;
  transitionDurationMs: number;
  progressHeight: number;
  progressBackground: string;
  progressShadow: string;
};

export const defaultLoginVisualConfig: LoginVisualConfig = {
  background: "linear-gradient(180deg, #f7f8fa 0%, #eef5f2 100%)",
  cardBackground: "rgba(255, 255, 255, 0.96)",
  cardBorder: "1px solid rgba(31, 41, 55, 0.14)",
  cardShadow: "0 26px 70px rgba(31, 41, 55, 0.12)",
  cardRadius: 8,
  cardMaxWidth: 980,
  cardMinHeight: 380,
  brandBackground: "linear-gradient(180deg, rgba(49, 86, 121, 0.09) 0%, rgba(42, 125, 103, 0.06) 100%)",
  brandBorder: "1px solid rgba(31, 41, 55, 0.10)",
  formBackground: "rgba(255, 255, 255, 0.96)",
  errorBackground: "#b42318",
  successBackground: "#0f766e",
  feedbackHeight: 38,
  mobileFeedbackHeight: 58,
  mobileBreakpointEm: 47.99,
  transitionDurationMs: 360,
  progressHeight: 5,
  progressBackground: "linear-gradient(90deg, #168aad 0%, #2a9d8f 48%, #e9c46a 100%)",
  progressShadow: "0 0 16px rgba(42, 157, 143, 0.42)",
};

export type LoginViewContent = {
  logo?: React.ReactNode | undefined;
  badge?: React.ReactNode | undefined;
  brandHeading: React.ReactNode;
  brandDescription?: React.ReactNode | undefined;
  formEyebrow?: React.ReactNode | undefined;
  formHeading: React.ReactNode;
  formDescription: React.ReactNode;
  emailLabel: React.ReactNode;
  emailPlaceholder: string;
  submitLabel: React.ReactNode;
  noMethodsMessage: React.ReactNode;
  methodsErrorMessage: React.ReactNode;
  defaultActionLabel: React.ReactNode;
  providerLabel: (method: AuthMethod) => React.ReactNode;
  sentMessage: (email: string) => React.ReactNode;
  cooldownLabel: (remainingSeconds: number) => React.ReactNode;
};

export type LoginViewState = {
  methods: readonly AuthMethod[];
  methodsError: string | null;
  authError: LoginErrorMessage | null;
  transitionFromHome: boolean;
  loginCooldownRemainingSeconds: number;
  loginEmail: string;
  loginLoading: boolean;
  loginSent: string | null;
  canSubmitEmail: boolean;
  onLoginEmailChange: (email: string) => void;
  onSubmitLogin: () => void;
};

export type LoginViewProps = {
  state: LoginViewState;
  content: LoginViewContent;
  visual?: Partial<LoginVisualConfig> | undefined;
  onFeedbackAction?: ((action: string) => void) | undefined;
};

function responsiveStyles(visual: LoginVisualConfig): string {
  return `
    @keyframes enkit-auth-login-fade-in {
      from { opacity: 0; }
      to { opacity: 1; }
    }

    .enkit-auth-login-screen[data-transition-from-home="true"] {
      animation: enkit-auth-login-fade-in ${visual.transitionDurationMs}ms ease both;
    }

    @media (prefers-reduced-motion: reduce) {
      .enkit-auth-login-screen[data-transition-from-home="true"] {
        animation: none;
        opacity: 1;
      }
    }

    @media (max-width: ${visual.mobileBreakpointEm}em) {
      .enkit-auth-login-screen {
        min-height: 100dvh;
        overflow-x: hidden;
        padding: 0 !important;
      }

      .enkit-auth-login-stack,
      .enkit-auth-login-card,
      .enkit-auth-login-grid,
      .enkit-auth-login-brand-band,
      .enkit-auth-login-form-band {
        box-sizing: border-box;
        max-width: 100vw;
        width: 100%;
      }

      .enkit-auth-login-center {
        align-items: stretch !important;
        justify-content: flex-start !important;
        min-height: 100dvh !important;
      }

      .enkit-auth-login-stack {
        max-width: none !important;
      }

      .enkit-auth-login-card {
        background: transparent !important;
        border: 0 !important;
        border-radius: 0 !important;
        box-shadow: none !important;
        min-height: 100dvh;
      }

      .enkit-auth-login-grid {
        display: block !important;
        min-height: auto !important;
      }

      .enkit-auth-login-brand-band {
        border-bottom: ${visual.brandBorder};
        border-right: 0 !important;
        justify-content: center;
        min-height: 38dvh;
        padding: 2.25rem 1.5rem !important;
      }

      .enkit-auth-login-brand-band > *,
      .enkit-auth-login-form-band > * {
        box-sizing: border-box;
        max-width: calc(100vw - 3rem);
        width: 100%;
      }

      .enkit-auth-login-title {
        font-size: 2.35rem !important;
        line-height: 0.98 !important;
        max-width: 100%;
      }

      .enkit-auth-login-form-band {
        background: ${visual.formBackground};
        justify-content: flex-start !important;
        min-height: 62dvh;
        padding: 2rem 1.5rem !important;
      }

      .enkit-auth-login-screen[data-has-login-feedback="true"]
        .enkit-auth-login-form-band {
        padding-bottom: calc(
          2rem + ${visual.mobileFeedbackHeight}px +
          env(safe-area-inset-bottom)
        ) !important;
      }

      .enkit-auth-login-feedback {
        border-top: 0 !important;
        bottom: 0 !important;
        box-shadow: 0 -10px 30px rgba(31, 41, 55, 0.18);
        height: auto !important;
        left: 0 !important;
        min-height: calc(
          ${visual.mobileFeedbackHeight}px + env(safe-area-inset-bottom)
        );
        padding-bottom: env(safe-area-inset-bottom);
        padding-left: 1rem !important;
        padding-right: 1rem !important;
        position: fixed !important;
        right: 0 !important;
        width: 100vw;
      }

      .enkit-auth-login-feedback-group {
        flex-wrap: wrap !important;
        line-height: 1.18;
      }

      .enkit-auth-login-feedback-message {
        overflow: visible !important;
        text-overflow: clip !important;
        white-space: normal !important;
      }
    }
  `;
}

export function LoginView(props: LoginViewProps) {
  const visual = { ...defaultLoginVisualConfig, ...props.visual };
  const grouped = groupAuthMethods(props.state.methods);
  const inputRef = React.useRef<HTMLInputElement | null>(null);
  const feedback = props.state.authError?.message ??
    (props.state.loginSent
      ? props.content.sentMessage(props.state.loginSent)
      : null);

  React.useEffect(() => {
    if (!grouped.emailEnabled || typeof window === "undefined") {
      return undefined;
    }
    const frame = window.requestAnimationFrame(() => {
      inputRef.current?.focus();
    });
    return () => window.cancelAnimationFrame(frame);
  }, [grouped.emailEnabled]);

  return (
    <>
      <style>{responsiveStyles(visual)}</style>
      <Box
        className="enkit-auth-login-screen"
        data-has-login-feedback={feedback == null ? "false" : "true"}
        data-transition-from-home={
          props.state.transitionFromHome ? "true" : "false"
        }
        mih="100vh"
        px="md"
        py="xl"
        style={{ background: visual.background }}
      >
        <Center
          className="enkit-auth-login-center"
          mih="calc(100vh - 4rem)"
        >
          <Stack
            className="enkit-auth-login-stack"
            w="100%"
            maw={visual.cardMaxWidth}
            gap="md"
          >
            <Paper
              className="enkit-auth-login-card"
              radius={visual.cardRadius}
              style={{
                background: visual.cardBackground,
                border: visual.cardBorder,
                boxShadow: visual.cardShadow,
                overflow: "hidden",
                position: "relative",
              }}
            >
              <SimpleGrid
                className="enkit-auth-login-grid"
                cols={{ base: 1, md: 2 }}
                spacing={0}
                style={{ minHeight: visual.cardMinHeight }}
              >
                <Stack
                  className="enkit-auth-login-brand-band"
                  gap="lg"
                  p="xl"
                  style={{
                    background: visual.brandBackground,
                    borderRight: visual.brandBorder,
                  }}
                >
                  <Stack gap="sm">
                    {props.content.logo != null ||
                    props.content.badge != null ? (
                      <Group gap="xs" align="center" wrap="nowrap">
                        {props.content.logo}
                        {props.content.badge}
                      </Group>
                    ) : null}
                    <Title
                      className="enkit-auth-login-title"
                      order={1}
                      style={{
                        fontSize: "3.15rem",
                        lineHeight: 1.02,
                      }}
                    >
                      {props.content.brandHeading}
                    </Title>
                    {props.content.brandDescription != null ? (
                      <Text size="lg" c="dimmed" maw={420}>
                        {props.content.brandDescription}
                      </Text>
                    ) : null}
                  </Stack>
                </Stack>
                <Stack
                  className="enkit-auth-login-form-band"
                  gap="lg"
                  p="xl"
                  justify="center"
                  style={{
                    paddingBottom: `calc(
                      var(--mantine-spacing-xl) +
                      ${visual.feedbackHeight + 16}px
                    )`,
                  }}
                >
                  <Stack gap={6}>
                    {props.content.formEyebrow != null ? (
                      <Text
                        size="xs"
                        tt="uppercase"
                        fw={700}
                        c="dimmed"
                        style={{ letterSpacing: 0 }}
                      >
                        {props.content.formEyebrow}
                      </Text>
                    ) : null}
                    <Title order={2}>{props.content.formHeading}</Title>
                    <Text c="dimmed">{props.content.formDescription}</Text>
                  </Stack>
                  {grouped.buttonMethods.length > 0 ? (
                    <Stack gap="xs">
                      {grouped.buttonMethods.map((method) => (
                        <Button
                          key={method.id}
                          component="a"
                          href={method.authUrl}
                          variant="default"
                          size="md"
                          fullWidth
                        >
                          {props.content.providerLabel(method)}
                        </Button>
                      ))}
                    </Stack>
                  ) : null}
                  {grouped.emailEnabled ? (
                    <Box
                      component="form"
                      onSubmit={(event: React.FormEvent<HTMLFormElement>) => {
                        event.preventDefault();
                        if (props.state.canSubmitEmail) {
                          props.state.onSubmitLogin();
                        }
                      }}
                    >
                      <Stack gap="sm">
                        <TextInput
                          ref={inputRef}
                          autoFocus
                          label={props.content.emailLabel}
                          placeholder={props.content.emailPlaceholder}
                          value={props.state.loginEmail}
                          autoComplete="email"
                          onChange={(event) => {
                            props.state.onLoginEmailChange(
                              event.currentTarget.value,
                            );
                          }}
                        />
                        <Button
                          type="submit"
                          loading={props.state.loginLoading}
                          disabled={!props.state.canSubmitEmail}
                          size="md"
                          fullWidth
                        >
                          {props.state.loginCooldownRemainingSeconds > 0
                            ? props.content.cooldownLabel(
                              props.state.loginCooldownRemainingSeconds,
                            )
                            : props.content.submitLabel}
                        </Button>
                      </Stack>
                    </Box>
                  ) : null}
                  {!grouped.emailEnabled &&
                  grouped.buttonMethods.length === 0 ? (
                    <Text c="dimmed" ta="center">
                      {props.state.methodsError
                        ? props.content.methodsErrorMessage
                        : props.content.noMethodsMessage}
                    </Text>
                  ) : null}
                </Stack>
              </SimpleGrid>
              {feedback != null ? (
                <Box
                  className="enkit-auth-login-feedback"
                  h={visual.feedbackHeight}
                  px="xl"
                  aria-live="polite"
                  style={{
                    alignItems: "center",
                    background: props.state.authError
                      ? visual.errorBackground
                      : visual.successBackground,
                    borderTop: "1px solid rgba(255, 255, 255, 0.24)",
                    bottom: 0,
                    display: "flex",
                    left: 0,
                    position: "absolute",
                    right: 0,
                    zIndex: 2,
                  }}
                >
                  <Group
                    className="enkit-auth-login-feedback-group"
                    gap={5}
                    justify="center"
                    wrap="nowrap"
                    w="100%"
                    style={{ minWidth: 0 }}
                  >
                    <Text
                      className="enkit-auth-login-feedback-message"
                      size="sm"
                      fw={700}
                      c="white"
                      truncate
                      ta="center"
                    >
                      {feedback}
                    </Text>
                    {props.state.authError?.action ? (
                      <Text
                        component="button"
                        type="button"
                        size="sm"
                        fw={700}
                        c="white"
                        style={{
                          background: "transparent",
                          border: 0,
                          cursor: "pointer",
                          flexShrink: 0,
                          padding: 0,
                          textDecoration: "underline",
                        }}
                        onClick={() => {
                          const action = props.state.authError?.action;
                          if (action != null) {
                            props.onFeedbackAction?.(action);
                          }
                        }}
                      >
                        {props.state.authError.actionLabel ||
                          props.content.defaultActionLabel}
                      </Text>
                    ) : null}
                  </Group>
                </Box>
              ) : null}
            </Paper>
          </Stack>
        </Center>
      </Box>
    </>
  );
}
