export function numberValue(value: number | bigint | undefined | null): number {
  if (value == null) {
    return 0;
  }
  return Number(value);
}

export function formatUnix(value: number | bigint | undefined | null, empty = "never"): string {
  const seconds = numberValue(value);
  if (seconds <= 0) {
    return empty;
  }
  return new Date(seconds * 1000).toLocaleString();
}

export function formatBytes(value: number | bigint | undefined | null): string {
  const bytes = numberValue(value);
  if (bytes <= 0 || !Number.isFinite(bytes)) {
    return "0 B";
  }
  const units = ["B", "KB", "MB", "GB", "TB"];
  let amount = bytes;
  let unit = 0;
  while (amount >= 1024 && unit < units.length - 1) {
    amount /= 1024;
    unit += 1;
  }
  return `${amount >= 10 || unit === 0 ? amount.toFixed(0) : amount.toFixed(1)} ${units[unit]}`;
}

export function formatPercent(value: number | undefined | null): string {
  const amount = Number(value || 0);
  if (!Number.isFinite(amount)) {
    return "0%";
  }
  return `${amount.toFixed(amount >= 10 ? 0 : 1)}%`;
}

export function formatDurationSeconds(value: number | bigint | undefined | null): string {
  const seconds = numberValue(value);
  if (seconds <= 0 || !Number.isFinite(seconds)) {
    return "0s";
  }
  const days = Math.floor(seconds / 86400);
  const hours = Math.floor((seconds % 86400) / 3600);
  const minutes = Math.floor((seconds % 3600) / 60);
  const remainingSeconds = Math.floor(seconds % 60);
  if (days > 0) {
    return `${days}d ${hours}h`;
  }
  if (hours > 0) {
    return `${hours}h ${minutes}m`;
  }
  if (minutes > 0) {
    return `${minutes}m ${remainingSeconds}s`;
  }
  return `${remainingSeconds}s`;
}
