import { Badge, Box } from "@mantine/core";
import {
  loginDescription,
} from "./auth_model";
import {
  LoginView,
  type LoginViewContent,
  type LoginViewState,
  type LoginVisualConfig,
} from "./LoginView.mantine";
import type { AuthMethod } from "../proto/auth_pb";

export type LoginPresentation = {
  productName: string;
  badge: string | null;
  logo: {
    src: string;
    alt: string;
  } | null;
  brandHeading: string;
  brandDescription: string;
  formEyebrow: string;
  formHeading: string;
  formDescription: string | null;
  emailLabel: string;
  emailPlaceholder: string;
  submitLabel: string;
  providerPrefix: string;
  noMethodsMessage: string;
  methodsErrorMessage: string;
  defaultActionLabel: string;
  sentMessage: (email: string) => string;
  cooldownLabel: (remainingSeconds: number) => string;
  loading: {
    session: { title: string; description: string };
    token: { title: string; description: string };
    methods: { title: string; description: string };
  };
};

export type LoginPresentationOptions = Omit<
  Partial<LoginPresentation>,
  "loading"
> & {
  loading?: {
    session?: Partial<LoginPresentation["loading"]["session"]> | undefined;
    token?: Partial<LoginPresentation["loading"]["token"]> | undefined;
    methods?: Partial<LoginPresentation["loading"]["methods"]> | undefined;
  } | undefined;
};

export const defaultLoginPresentation: LoginPresentation = {
  productName: "Application",
  badge: "Application",
  logo: null,
  brandHeading: "Sign in and continue.",
  brandDescription: "Use an available authentication method to continue.",
  formEyebrow: "Sign in",
  formHeading: "Welcome",
  formDescription: null,
  emailLabel: "Email",
  emailPlaceholder: "you@example.com",
  submitLabel: "Send sign-in link",
  providerPrefix: "Continue with",
  noMethodsMessage: "Sign-in is not available. Please contact support.",
  methodsErrorMessage: "Could not load sign-in options. Try again.",
  defaultActionLabel: "Learn more.",
  sentMessage: (email) => `Link sent to ${email}. Check your email.`,
  cooldownLabel: (remainingSeconds) =>
    `Send again in ${remainingSeconds}s`,
  loading: {
    session: {
      title: "Loading application",
      description: "Checking whether you already have an active session.",
    },
    token: {
      title: "Validating sign-in link",
      description: "Confirming your sign-in link.",
    },
    methods: {
      title: "Loading sign-in options",
      description: "Fetching the available authentication methods.",
    },
  },
};

export type LoginPanelProps = LoginViewState & {
  presentation?: LoginPresentationOptions | undefined;
  visual?: Partial<LoginVisualConfig> | undefined;
  onFeedbackAction?: ((action: string) => void) | undefined;
};

export function resolveLoginPresentation(
  presentation: LoginPresentationOptions = {},
): LoginPresentation {
  const productName = presentation.productName ??
    defaultLoginPresentation.productName;
  const badge = Object.prototype.hasOwnProperty.call(presentation, "badge")
    ? presentation.badge ?? null
    : productName;
  return {
    ...defaultLoginPresentation,
    ...presentation,
    productName,
    badge,
    loading: {
      session: {
        ...defaultLoginPresentation.loading.session,
        ...presentation.loading?.session,
      },
      token: {
        ...defaultLoginPresentation.loading.token,
        ...presentation.loading?.token,
      },
      methods: {
        ...defaultLoginPresentation.loading.methods,
        ...presentation.loading?.methods,
      },
    },
  };
}

function contentForPresentation(
  presentation: LoginPresentation,
  methods: readonly AuthMethod[],
): LoginViewContent {
  return {
    logo: presentation.logo == null ? undefined : (
      <Box
        component="img"
        src={presentation.logo.src}
        alt={presentation.logo.alt}
        aria-hidden={presentation.logo.alt === "" ? "true" : undefined}
        style={{
          borderRadius: 8,
          boxShadow: "0 12px 32px rgba(31, 41, 55, 0.18)",
          height: 42,
          objectFit: "cover",
          width: 42,
        }}
      />
    ),
    badge: presentation.badge == null || presentation.badge === ""
      ? undefined
      : (
      <Badge color="teal" variant="light" w="fit-content">
        {presentation.badge}
      </Badge>
      ),
    brandHeading: presentation.brandHeading,
    brandDescription: presentation.brandDescription,
    formEyebrow: presentation.formEyebrow,
    formHeading: presentation.formHeading,
    formDescription: presentation.formDescription ??
      loginDescription(methods),
    emailLabel: presentation.emailLabel,
    emailPlaceholder: presentation.emailPlaceholder,
    submitLabel: presentation.submitLabel,
    noMethodsMessage: presentation.noMethodsMessage,
    methodsErrorMessage: presentation.methodsErrorMessage,
    defaultActionLabel: presentation.defaultActionLabel,
    providerLabel: (method) =>
      `${presentation.providerPrefix} ${method.displayName || method.id}`,
    sentMessage: presentation.sentMessage,
    cooldownLabel: presentation.cooldownLabel,
  };
}

export function LoginPanel(props: LoginPanelProps) {
  const presentation = resolveLoginPresentation(props.presentation);
  return (
    <LoginView
      state={props}
      content={contentForPresentation(presentation, props.methods)}
      visual={props.visual}
      onFeedbackAction={props.onFeedbackAction}
    />
  );
}
