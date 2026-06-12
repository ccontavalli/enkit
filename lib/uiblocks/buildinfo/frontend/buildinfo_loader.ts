import type { BuildInfoClient, BuildInfo } from "./buildinfo_client";

export const DEFAULT_BUILD_INFO_MIN_REFRESH_INTERVAL_MS = 10_000;

export type BuildInfoLoadState = {
  backend: BuildInfo | null;
  loading: boolean;
  error: string;
  lastRequestMs: number;
  lastSuccessMs: number;
};

export type BuildInfoLoaderOptions = {
  client: BuildInfoClient;
  minRefreshIntervalMs?: number | undefined;
  now?: (() => number) | undefined;
};

export function buildInfoErrorMessage(caught: unknown): string {
  return caught instanceof Error ? caught.message : String(caught);
}

export class BuildInfoLoader {
  private readonly client: BuildInfoClient;
  private readonly minRefreshIntervalMs: number;
  private readonly now: () => number;
  private backend: BuildInfo | null = null;
  private error = "";
  private inFlight: Promise<void> | null = null;
  private lastRequestMs = 0;
  private lastSuccessMs = 0;

  constructor(options: BuildInfoLoaderOptions) {
    this.client = options.client;
    this.minRefreshIntervalMs = Math.max(
      0,
      options.minRefreshIntervalMs ?? DEFAULT_BUILD_INFO_MIN_REFRESH_INTERVAL_MS,
    );
    this.now = options.now ?? (() => Date.now());
  }

  snapshot(): BuildInfoLoadState {
    return {
      backend: this.backend,
      loading: this.inFlight != null,
      error: this.error,
      lastRequestMs: this.lastRequestMs,
      lastSuccessMs: this.lastSuccessMs,
    };
  }

  async refresh(): Promise<BuildInfoLoadState> {
    const request = this.startRefresh();
    if (request == null) {
      return this.snapshot();
    }
    await request;
    return this.snapshot();
  }

  private startRefresh(): Promise<void> | null {
    if (this.inFlight != null) {
      return this.inFlight;
    }
    const now = this.now();
    if (this.lastRequestMs > 0 && now - this.lastRequestMs < this.minRefreshIntervalMs) {
      return null;
    }

    this.lastRequestMs = now;
    this.inFlight = Promise.resolve().then(() => this.client.getBuildInfo({})).then(
      (response) => {
        this.backend = response;
        this.error = "";
        this.lastSuccessMs = this.now();
      },
      (caught: unknown) => {
        this.error = buildInfoErrorMessage(caught);
      },
    ).finally(() => {
      this.inFlight = null;
    });
    return this.inFlight;
  }
}
