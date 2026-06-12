import * as React from "react";
import type { BuildInfoClient } from "./buildinfo_client";
import {
  BuildInfoLoader,
  DEFAULT_BUILD_INFO_MIN_REFRESH_INTERVAL_MS,
  type BuildInfoLoadState,
} from "./buildinfo_loader";

export type UseBuildInfoOptions = {
  client: BuildInfoClient;
  intervalMs?: number | undefined;
  minRefreshIntervalMs?: number | undefined;
};

export type UseBuildInfoResult = BuildInfoLoadState & {
  refresh: () => Promise<void>;
};

export function useBuildInfo(options: UseBuildInfoOptions): UseBuildInfoResult {
  const intervalMs = options.intervalMs ?? 10 * 60 * 1000;
  const minRefreshIntervalMs = options.minRefreshIntervalMs ?? DEFAULT_BUILD_INFO_MIN_REFRESH_INTERVAL_MS;
  const loader = React.useMemo(
    () => new BuildInfoLoader({
      client: options.client,
      minRefreshIntervalMs,
    }),
    [options.client, minRefreshIntervalMs],
  );
  const activeLoader = React.useRef(loader);
  const mounted = React.useRef(false);
  const [state, setState] = React.useState<BuildInfoLoadState>(() => loader.snapshot());
  activeLoader.current = loader;

  const refresh = React.useCallback(async () => {
    const pending = loader.refresh();
    if (mounted.current && activeLoader.current === loader) {
      setState(loader.snapshot());
    }
    const next = await pending;
    if (mounted.current && activeLoader.current === loader) {
      setState(next);
    }
  }, [loader]);

  React.useEffect(() => {
    mounted.current = true;
    setState(loader.snapshot());
    void refresh();
    return () => {
      mounted.current = false;
    };
  }, [loader, refresh]);

  React.useEffect(() => {
    if (intervalMs <= 0 || typeof window === "undefined") {
      return undefined;
    }
    const timer = window.setInterval(() => {
      void refresh();
    }, intervalMs);
    return () => window.clearInterval(timer);
  }, [intervalMs, refresh]);

  React.useEffect(() => {
    if (typeof window === "undefined") {
      return undefined;
    }
    const handleFocus = () => {
      void refresh();
    };
    window.addEventListener("focus", handleFocus);
    return () => window.removeEventListener("focus", handleFocus);
  }, [refresh]);

  React.useEffect(() => {
    if (typeof document === "undefined") {
      return undefined;
    }
    const handleVisibility = () => {
      if (document.visibilityState === "visible") {
        void refresh();
      }
    };
    document.addEventListener("visibilitychange", handleVisibility);
    return () => document.removeEventListener("visibilitychange", handleVisibility);
  }, [refresh]);

  return {
    ...state,
    refresh,
  };
}
