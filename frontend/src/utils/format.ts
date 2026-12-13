import { ApiError } from '../api/client';

const BYTE_UNITS = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'] as const;

export const GIB = 1024 ** 3;

export function bytesToGibString(bytes: number | undefined | null): string {
  if (!bytes || bytes <= 0 || !Number.isFinite(bytes)) {
    return '0';
  }
  const gib = bytes / GIB;
  return Number.isInteger(gib) ? String(gib) : gib.toFixed(1);
}

export function gibStringToBytes(raw: string): number {
  const parsed = Number.parseFloat(raw);
  if (!Number.isFinite(parsed) || parsed <= 0) {
    return 0;
  }
  return Math.round(parsed * GIB);
}

export function clampPercent(pct: number): number {
  if (!Number.isFinite(pct)) {
    return 0;
  }
  return Math.min(100, Math.max(0, Math.round(pct)));
}

export function usageSeverityColor(pct: number): 'primary' | 'warning' | 'error' {
  if (pct >= 90) return 'error';
  if (pct >= 75) return 'warning';
  return 'primary';
}

export function formatBytes(bytes: number | undefined | null): string {
  if (!bytes || bytes <= 0 || !Number.isFinite(bytes)) {
    return '0 B';
  }
  let value = bytes;
  let unitIdx = 0;
  while (value >= 1024 && unitIdx < BYTE_UNITS.length - 1) {
    value /= 1024;
    unitIdx += 1;
  }
  const unit = BYTE_UNITS[unitIdx] ?? 'B';
  if (unitIdx === 0) {
    return `${Math.round(value)} ${unit}`;
  }
  return `${value >= 100 ? value.toFixed(0) : value.toFixed(1)} ${unit}`;
}

function formatBitrate(bps: number | undefined | null): string {
  if (!bps || bps <= 0 || !Number.isFinite(bps)) {
    return '';
  }
  if (bps >= 1_000_000) {
    return `${(bps / 1_000_000).toFixed(1)} Mbps`;
  }
  return `${Math.round(bps / 1000)} kbps`;
}

export function formatDurationMs(durationMs: number | undefined | null): string {
  if (!durationMs || durationMs <= 0 || !Number.isFinite(durationMs)) {
    return '0:00';
  }
  const totalSec = Math.floor(durationMs / 1000);
  const hrs = Math.floor(totalSec / 3600);
  const mins = Math.floor((totalSec % 3600) / 60);
  const secs = totalSec % 60;
  const pad = (n: number) => String(n).padStart(2, '0');
  if (hrs > 0) {
    return `${hrs}:${pad(mins)}:${pad(secs)}`;
  }
  return `${mins}:${pad(secs)}`;
}

const dateTimeFormatters = new Map<string, Intl.DateTimeFormat>();

function getDateTimeFormatter(bcp47?: string): Intl.DateTimeFormat {
  const key = bcp47 ?? 'default';
  let fmt = dateTimeFormatters.get(key);
  if (!fmt) {
    fmt = new Intl.DateTimeFormat(bcp47, {
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
      hourCycle: 'h23',
    });
    dateTimeFormatters.set(key, fmt);
  }
  return fmt;
}

const clockWithSecondsFormatter = new Intl.DateTimeFormat('en-GB', {
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hourCycle: 'h23',
});

const clockShortFormatter = new Intl.DateTimeFormat('en-GB', {
  hour: '2-digit',
  minute: '2-digit',
  hourCycle: 'h23',
});

export function formatDateTime(iso: string | undefined | null, locale?: 'en' | 'zh'): string {
  if (!iso) {
    return '—';
  }
  const parsed = new Date(iso);
  if (Number.isNaN(parsed.getTime())) {
    return iso;
  }
  let bcp47: string | undefined;
  if (locale === 'zh') {
    bcp47 = 'zh-CN';
  } else if (locale === 'en') {
    bcp47 = 'en-US';
  }
  return getDateTimeFormatter(bcp47).format(parsed);
}

export function formatClock(
  value: string | number | Date | undefined | null,
  options?: { includeSeconds?: boolean },
): string {
  if (value === undefined || value === null || value === '') {
    return '—';
  }
  const parsed = value instanceof Date ? value : new Date(value);
  if (Number.isNaN(parsed.getTime())) {
    return typeof value === 'string' ? value : '—';
  }
  const includeSeconds = options?.includeSeconds ?? true;
  return (includeSeconds ? clockWithSecondsFormatter : clockShortFormatter).format(parsed);
}

interface MediaSummaryOptions {
  videoCodec?: string;
  videoProfile?: string;
  audioCodec?: string;
  codecSeparator?: string;
  width?: number;
  height?: number;
  fps?: number;
  bitrateBps?: number;
}

export function formatMediaSummary(opts: MediaSummaryOptions): string {
  const parts: string[] = [];
  const codecParts: string[] = [];
  if (opts.videoCodec) {
    const vc = opts.videoCodec.toUpperCase();
    codecParts.push(opts.videoProfile ? `${vc} (${opts.videoProfile})` : vc);
  }
  if (opts.audioCodec) {
    codecParts.push(opts.audioCodec.toUpperCase());
  }
  if (codecParts.length > 0) {
    parts.push(codecParts.join(opts.codecSeparator ?? '+'));
  }
  if (opts.width && opts.height && opts.width > 0 && opts.height > 0) {
    parts.push(`${opts.width}×${opts.height}`);
  }
  if (opts.fps && opts.fps > 0) {
    const fpsText = Number.isInteger(opts.fps) ? String(opts.fps) : opts.fps.toFixed(1);
    parts.push(`${fpsText} fps`);
  }
  const rate = formatBitrate(opts.bitrateBps);
  if (rate) {
    parts.push(rate);
  }
  return parts.join(' · ');
}

export function formatPercent(part: number, total: number): number {
  if (!total || total <= 0) {
    return 0;
  }
  return clampPercent((part / total) * 100);
}

export function localDateInputValue(date = new Date()): string {
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`;
}

export function dayRangeIso(dateStr: string): { from: string; to: string; startMs: number } {
  const parts = dateStr.split('-').map((p) => Number.parseInt(p, 10));
  const year = parts[0] || new Date().getFullYear();
  const month = (parts[1] || 1) - 1;
  const day = parts[2] || 1;
  const start = new Date(year, month, day, 0, 0, 0, 0);
  const end = new Date(year, month, day + 1, 0, 0, 0, 0);
  return {
    from: start.toISOString(),
    to: end.toISOString(),
    startMs: start.getTime(),
  };
}

export function errorMessage(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

export function authErrorMessage(err: unknown, invalidFallback: string): string {
  if (err instanceof ApiError && (err.status === 401 || err.status === 403)) {
    return invalidFallback;
  }
  return err instanceof Error ? err.message : invalidFallback;
}
