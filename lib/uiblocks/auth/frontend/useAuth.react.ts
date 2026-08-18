import * as React from "react";
import type { AuthClient } from "./auth_client";
import {
  createBrowserAuthAdapter,
  initialAuthStage,
  isAuthenticationError,
  loginRequestErrorMessage,
  resendCooldownRemainingSeconds,
  resendCooldownUntilUnixMs,
  sessionErrorMessage,
  tokenValidationErrorMessage,
  type AuthLoadingKind,
  type AuthStage,
  type BrowserAuthAdapter,
  type LoginErrorMessage,
} from "./auth_model";
import type { AuthMethod, Profile } from "../proto/auth_pb";

export type UseAuthOptions = {
  client: AuthClient;
  browser?: BrowserAuthAdapter | undefined;
  target?: string | undefined;
  token?: string | undefined;
  hasStoredCredentials?: boolean | undefined;
  forceLogin?: boolean | undefined;
  loginErrorMessage?: ((err: unknown) => LoginErrorMessage) | undefined;
  onAuthorized?: ((profile: Profile, target: string) => void) | undefined;
};

export type UseAuthResult = {
  stage: AuthStage;
  loadingKind: AuthLoadingKind | null;
  profile: Profile | null;
  methods: AuthMethod[];
  methodsLoading: boolean;
  methodsReady: boolean;
  methodsError: string | null;
  loginEmail: string;
  loginLoading: boolean;
  loginSent: string | null;
  authError: LoginErrorMessage | null;
  cooldownRemainingSeconds: number;
  canSubmitEmail: boolean;
  setLoginEmail: (email: string) => void;
  submitEmailLogin: () => Promise<void>;
  refreshMethods: () => Promise<void>;
  refreshProfile: () => Promise<void>;
  logout: () => Promise<void>;
};

export function useAuth(options: UseAuthOptions): UseAuthResult {
  const browser = React.useMemo(() => options.browser ?? createBrowserAuthAdapter(), [options.browser]);
  const client = options.client;
  const target = options.target ?? "";
  const [initialToken] = React.useState(() => (options.token ?? browser.readToken()).trim());
  const [stage, setStage] = React.useState<AuthStage>(() => initialAuthStage(
    initialToken,
    options.hasStoredCredentials ?? browser.hasStoredCredentials(),
    options.forceLogin ?? false,
  ));
  const [validationToken, setValidationToken] = React.useState(initialToken);
  const [profile, setProfile] = React.useState<Profile | null>(null);
  const [methods, setMethods] = React.useState<AuthMethod[]>([]);
  const [methodsLoading, setMethodsLoading] = React.useState(true);
  const [methodsReady, setMethodsReady] = React.useState(false);
  const [methodsError, setMethodsError] = React.useState<string | null>(null);
  const [loginEmail, setLoginEmail] = React.useState("");
  const [loginLoading, setLoginLoading] = React.useState(false);
  const [loginSent, setLoginSent] = React.useState<string | null>(null);
  const [authError, setAuthError] = React.useState<LoginErrorMessage | null>(null);
  const [cooldownUntilUnixMs, setCooldownUntilUnixMs] = React.useState(0);
  const [nowUnixMs, setNowUnixMs] = React.useState(() => Date.now());
  const mounted = React.useRef(false);
  const lastValidationToken = React.useRef("");
  const validationRequest = React.useRef<{
    client: AuthClient;
    token: string;
    promise: ReturnType<AuthClient["validateToken"]>;
  } | null>(null);
  const authorizedTarget = React.useRef("");
  const mapLoginError = options.loginErrorMessage ?? loginRequestErrorMessage;

  React.useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  const loadMethods = React.useCallback(async (): Promise<string | null> => {
    setMethodsLoading(true);
    setMethodsError(null);
    try {
      const response = await client.getAuthMethods({ target });
      const resolvedTarget = response.target.trim();
      if (resolvedTarget === "") {
        throw new Error("Authentication server returned an empty redirect target.");
      }
      if (mounted.current) {
        setMethods(response.methods);
      }
      return resolvedTarget;
    } catch (caught) {
      if (mounted.current) {
        setMethods([]);
        setMethodsError(caught instanceof Error ? caught.message : "Could not load authentication methods.");
      }
      return null;
    } finally {
      if (mounted.current) {
        setMethodsLoading(false);
        setMethodsReady(true);
      }
    }
  }, [client, target]);

  const refreshMethods = React.useCallback(async () => {
    await loadMethods();
  }, [loadMethods]);

  React.useEffect(() => {
    if (stage === "login") {
      void refreshMethods();
    }
  }, [refreshMethods, stage]);

  const handleAuthorized = React.useCallback((nextProfile: Profile, nextTarget: string) => {
    authorizedTarget.current = "";
    setProfile(nextProfile);
    setStage("authorized");
    setAuthError(null);
    options.onAuthorized?.(nextProfile, nextTarget);
  }, [options.onAuthorized]);

  const refreshProfile = React.useCallback(async () => {
    try {
      let resolvedTarget = authorizedTarget.current;
      if (resolvedTarget === "") {
        const discoveredTarget = await loadMethods();
        if (discoveredTarget == null || !mounted.current) {
          if (mounted.current) {
            setProfile(null);
            setStage("login");
          }
          return;
        }
        resolvedTarget = discoveredTarget;
      }
      const nextProfile = await client.getProfile({});
      if (mounted.current) {
        handleAuthorized(nextProfile, resolvedTarget);
      }
    } catch (caught) {
      const authenticationError = isAuthenticationError(caught);
      if (authenticationError) {
        try {
          await client.logout({});
        } catch {
          // Best effort: a logout failure must not trap the user on a rejected
          // session.
        }
        browser.clearStoredCredentials();
      }
      if (!mounted.current) {
        return;
      }
      setProfile(null);
      if (authenticationError) {
        setAuthError(null);
      } else {
        setAuthError(sessionErrorMessage(caught));
      }
      setStage("login");
    }
  }, [browser, client, handleAuthorized, loadMethods]);

  React.useEffect(() => {
    if (stage === "checking") {
      void refreshProfile();
    }
  }, [refreshProfile, stage]);

  React.useEffect(() => {
    const nextToken = (options.token ?? "").trim();
    if ((options.forceLogin ?? false) || nextToken === "" || nextToken === lastValidationToken.current) {
      return;
    }
    setValidationToken(nextToken);
    setProfile(null);
    setAuthError(null);
    setStage("validating");
  }, [options.forceLogin, options.token]);

  React.useEffect(() => {
    if (stage !== "validating" || validationToken === "" || validationToken === lastValidationToken.current) {
      return;
    }
    let active = true;
    let request = validationRequest.current;
    if (request == null || request.client !== client || request.token !== validationToken) {
      request = {
        client,
        token: validationToken,
        promise: client.validateToken({ token: validationToken }),
      };
      validationRequest.current = request;
    }
    request.promise.then((response) => {
      if (!active || !mounted.current) {
        return;
      }
      if (validationRequest.current === request) {
        validationRequest.current = null;
      }
      const nextTarget = response.target.trim();
      if (nextTarget === "") {
        throw new Error("Authentication server returned an empty redirect target.");
      }
      lastValidationToken.current = validationToken;
      browser.clearToken();
      setValidationToken("");
      authorizedTarget.current = nextTarget;
      if (nextTarget !== "" && browser.navigate(nextTarget)) {
        return;
      }
      setStage("checking");
    }).catch((caught) => {
      if (!active || !mounted.current) {
        return;
      }
      if (validationRequest.current === request) {
        validationRequest.current = null;
      }
      const authenticationError = isAuthenticationError(caught);
      if (authenticationError) {
        lastValidationToken.current = validationToken;
        browser.clearToken();
      }
      setValidationToken("");
      setProfile(null);
      setAuthError(authenticationError
        ? { message: "That sign-in link did not work. Request a new one." }
        : tokenValidationErrorMessage(caught));
      setStage("login");
    });
    return () => {
      active = false;
    };
  }, [browser, client, stage, validationToken]);

  React.useEffect(() => {
    if (cooldownUntilUnixMs <= 0 || typeof window === "undefined") {
      return undefined;
    }
    const tick = () => {
      const now = Date.now();
      setNowUnixMs(now);
      if (now >= cooldownUntilUnixMs) {
        window.clearInterval(timer);
        setCooldownUntilUnixMs(0);
      }
    };
    const timer = window.setInterval(tick, 1000);
    tick();
    return () => window.clearInterval(timer);
  }, [cooldownUntilUnixMs]);

  const cooldownRemainingSeconds = resendCooldownRemainingSeconds(cooldownUntilUnixMs, nowUnixMs);
  const canSubmitEmail = loginEmail.trim() !== "" && !loginLoading && cooldownRemainingSeconds === 0;

  const submitEmailLogin = React.useCallback(async () => {
    const email = loginEmail.trim().toLowerCase();
    if (email === "" || loginLoading || cooldownRemainingSeconds > 0) {
      return;
    }
    setLoginLoading(true);
    setAuthError(null);
    setLoginSent(null);
    try {
      const response = await client.requestEmailLogin({ email, target });
      if (mounted.current) {
        setLoginSent(email);
        setCooldownUntilUnixMs(resendCooldownUntilUnixMs(response.resendCooldownSeconds, Date.now()));
      }
    } catch (caught) {
      if (mounted.current) {
        setAuthError(mapLoginError(caught));
      }
    } finally {
      if (mounted.current) {
        setLoginLoading(false);
      }
    }
  }, [client, cooldownRemainingSeconds, loginEmail, loginLoading, mapLoginError, target]);

  const logout = React.useCallback(async () => {
    try {
      await client.logout({});
    } finally {
      browser.clearStoredCredentials();
      if (mounted.current) {
        setProfile(null);
        setAuthError(null);
        setLoginSent(null);
        setCooldownUntilUnixMs(0);
        setStage("login");
      }
    }
  }, [browser, client]);

  const loadingKind: AuthLoadingKind | null = stage === "checking"
    ? "session"
    : stage === "validating"
      ? "token"
      : stage === "login" && !methodsReady
        ? "methods"
        : null;

  return {
    stage,
    loadingKind,
    profile,
    methods,
    methodsLoading,
    methodsReady,
    methodsError,
    loginEmail,
    loginLoading,
    loginSent,
    authError,
    cooldownRemainingSeconds,
    canSubmitEmail,
    setLoginEmail,
    submitEmailLogin,
    refreshMethods,
    refreshProfile,
    logout,
  };
}
