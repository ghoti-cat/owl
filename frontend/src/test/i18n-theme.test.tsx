import { act, fireEvent, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { CapacityBar } from '../components/CapacityBar';
import { ConfirmDialog } from '../components/ConfirmDialog';
import { CopyIconButton } from '../components/common/CopyIconButton';
import { SecretTextField } from '../components/common/SecretTextField';
import { useNotify } from '../components/common/notificationContext';
import { ThemeLangControls } from '../components/ThemeLangControls';
import { useI18n } from '../i18n/context';
import { enMessages } from '../i18n/en';
import { zhMessages } from '../i18n/zh';
import { useThemeMode } from '../theme/context';
import { createOwlTheme } from '../theme/palette';
import {
  bytesToGibString,
  formatClock,
  formatMediaSummary,
  GIB,
  gibStringToBytes,
  usageSeverityColor,
} from '../utils/format';
import { TestRecordingTimeline } from './TestRecordingTimeline';
import { renderWithProviders } from './testUtils';

function Probe() {
  const { locale, t } = useI18n();
  const { mode, resolvedMode } = useThemeMode();
  return (
    <div>
      <span data-testid="locale">{locale}</span>
      <span data-testid="title">{t('nav.live')}</span>
      <span data-testid="theme-mode">{mode}</span>
      <span data-testid="resolved-mode">{resolvedMode}</span>
      <ThemeLangControls />
    </div>
  );
}

function ToastTriggerProbe() {
  const notify = useNotify();
  return (
    <button type="button" onClick={() => notify.success('Saved via toast!')}>
      Trigger Toast
    </button>
  );
}

describe('i18n, MUI v6 colorSchemes, and shared UI primitives', () => {
  it('maintains 100% key parity and non-empty strings between en.ts and zh.ts', () => {
    const enKeys = Object.keys(enMessages).sort();
    const zhKeys = Object.keys(zhMessages).sort();
    expect(zhKeys).toEqual(enKeys);
    for (const key of enKeys) {
      expect(enMessages[key as keyof typeof enMessages].trim().length).toBeGreaterThan(0);
      expect(zhMessages[key as keyof typeof zhMessages].trim().length).toBeGreaterThan(0);
    }
  });

  it('contains no double quotes in i18n catalogs and no CJK-Latin spaces in zh copy', () => {
    const doubleQuotePattern = /["“”]/;
    const cjkLatinSpacePattern = /[\u4e00-\u9fff] [A-Za-z0-9{]|[A-Za-z0-9}] [\u4e00-\u9fff]/;
    for (const value of Object.values(enMessages)) {
      expect(value).not.toMatch(doubleQuotePattern);
    }
    for (const value of Object.values(zhMessages)) {
      expect(value).not.toMatch(doubleQuotePattern);
      expect(value).not.toMatch(cjkLatinSpacePattern);
    }
  });

  it('auto-detects Simplified Chinese from zh-CN browser locale and switches live to English', async () => {
    const user = userEvent.setup();
    renderWithProviders(<Probe />, { browserLanguage: 'zh-CN' });

    expect(screen.getByTestId('locale')).toHaveTextContent('zh');
    expect(screen.getByTestId('title')).toHaveTextContent(zhMessages['nav.live']);

    await user.click(screen.getByRole('button', { name: zhMessages['lang.en'] }));
    expect(screen.getByTestId('locale')).toHaveTextContent('en');
    expect(screen.getByTestId('title')).toHaveTextContent('Live Wall');
    expect(window.localStorage.getItem('owl.locale')).toBe('en');
  });

  it('defaults to English for en-US browser locale and persists theme modes in owl.theme', async () => {
    const user = userEvent.setup();
    renderWithProviders(<Probe />);

    expect(screen.getByTestId('locale')).toHaveTextContent('en');
    expect(screen.getByTestId('theme-mode')).toHaveTextContent('system');
    expect(screen.getByTestId('resolved-mode')).toHaveTextContent('light');

    await user.click(screen.getByRole('button', { name: 'Dark' }));
    expect(screen.getByTestId('theme-mode')).toHaveTextContent('dark');
    expect(screen.getByTestId('resolved-mode')).toHaveTextContent('dark');
    expect(window.localStorage.getItem('owl.theme')).toBe('dark');

    await user.click(screen.getByRole('button', { name: 'Light' }));
    expect(screen.getByTestId('theme-mode')).toHaveTextContent('light');
    expect(screen.getByTestId('resolved-mode')).toHaveTextContent('light');
  });

  it('configures WCAG AA #00b894 teal colorSchemes and MUI locale bundles', () => {
    const enTheme = createOwlTheme('en');
    const zhTheme = createOwlTheme('zh');
    const light = enTheme.colorSchemes.light?.palette;
    const dark = enTheme.colorSchemes.dark?.palette;

    expect(light?.primary.main).toBe('#007a62');
    expect(light?.primary.light).toBe('#00b894');
    expect(light?.warning.main).toBe('#b45309');
    expect(light?.success.main).toBe('#047857');
    expect(light?.background.default).toBe('#f4f6f9');
    expect(dark?.primary.main).toBe('#26d0ae');
    expect(dark?.primary.dark).toBe('#00b894');
    expect(dark?.background.default).toBe('#0a0d12');
    expect(zhTheme.components?.MuiAlert?.defaultProps?.closeText).toBe('关闭');
    expect(zhTheme.components?.MuiAutocomplete?.defaultProps?.noOptionsText).toBe('没有可用选项');
    expect(enTheme.components?.MuiAlert?.defaultProps?.closeText).toBeUndefined();
  });

  it('retains ConfirmDialog text snapshot while closing with cleared props', () => {
    const { rerender } = renderWithProviders(
      <ConfirmDialog
        open
        title="Delete Camera Front Door?"
        description="Stop ingest immediately."
        confirmLabel="Delete"
        onCancel={() => undefined}
        onConfirm={() => undefined}
      />,
    );

    expect(screen.getByText('Delete Camera Front Door?')).toBeInTheDocument();

    rerender(
      <ConfirmDialog
        open={false}
        title="Delete Camera ?"
        description="Empty text that should not flash"
        confirmLabel="Delete"
        onCancel={() => undefined}
        onConfirm={() => undefined}
      />,
    );

    expect(screen.queryByText('Delete Camera ?')).not.toBeInTheDocument();
  });

  it('renders native MUI progressbar ARIA semantics in CapacityBar and toggles visibility in SecretTextField', async () => {
    const user = userEvent.setup();
    renderWithProviders(
      <div>
        <CapacityBar
          recordingsBytes={20 * GIB}
          diskFreeBytes={50 * GIB}
          diskTotalBytes={100 * GIB}
        />
        <SecretTextField
          label="API Secret"
          keepExisting
          keepExistingHelper="Leave empty to keep existing secret."
          defaultValue="s3cr3t"
        />
        <ToastTriggerProbe />
      </div>,
    );

    const progress = screen.getByRole('progressbar');
    expect(progress).toHaveAttribute('aria-valuenow', '20');
    expect(screen.getByText('Leave empty to keep existing secret.')).toBeInTheDocument();

    const secretInput = screen.getByLabelText('API Secret');
    expect(secretInput).toHaveAttribute('type', 'password');
    await user.click(screen.getByRole('button', { name: 'Show secret' }));
    expect(secretInput).toHaveAttribute('type', 'text');

    await user.click(screen.getByRole('button', { name: 'Trigger Toast' }));
    expect(await screen.findByText('Saved via toast!')).toBeInTheDocument();
  });

  it('supports keyboard-accessible MUI Slider scrubbing on RecordingTimeline and shared format utilities', () => {
    const dayStart = new Date(2026, 11, 9, 0, 0, 0, 0).getTime();
    const onSeek = vi.fn();

    renderWithProviders(
      <TestRecordingTimeline
        dayStartMs={dayStart}
        tracks={[{ cameraId: 'cam-1', cameraName: 'Gate', recordings: [], events: [] }]}
        playheadMs={dayStart + 3600_000}
        selectedRecordingIds={new Set()}
        onSeekTimestamp={onSeek}
      />,
    );

    const slider = screen.getByRole('slider', { name: '24-Hour Timeline' });
    fireEvent.change(slider, { target: { value: String(dayStart + 7200_000) } });
    expect(onSeek).toHaveBeenCalledWith(dayStart + 7200_000);

    expect(bytesToGibString(5 * GIB)).toBe('5');
    expect(gibStringToBytes('2.5')).toBe(Math.round(2.5 * GIB));
    expect(usageSeverityColor(92)).toBe('error');
    expect(usageSeverityColor(80)).toBe('warning');
    expect(usageSeverityColor(40)).toBe('primary');
    expect(formatClock(new Date(2026, 11, 9, 0, 5, 9))).toBe('00:05:09');
    expect(formatClock(new Date(2026, 11, 9, 0, 5, 9), { includeSeconds: false })).toBe('00:05');
    expect(
      formatMediaSummary({
        videoCodec: 'h264',
        audioCodec: 'aac',
        codecSeparator: ' / ',
        width: 1920,
        height: 1080,
        fps: 15,
        bitrateBps: 2_000_000,
      }),
    ).toBe('H264 / AAC · 1920×1080 · 15 fps · 2.0 Mbps');
  });

  it('copies text via fallback execCommand inside dialogs on non-secure HTTP origins', async () => {
    const originalClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard');
    const originalExecCommand = document.execCommand;
    let copiedSelection = '';
    let copiedInsideDialog = false;

    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: undefined,
    });
    document.execCommand = vi.fn((cmd: string) => {
      if (cmd !== 'copy') return false;
      const active = document.activeElement;
      if (active instanceof HTMLTextAreaElement) {
        copiedSelection = active.value.slice(
          active.selectionStart ?? 0,
          active.selectionEnd ?? active.value.length,
        );
        copiedInsideDialog = Boolean(active.closest('[role="dialog"]'));
        return true;
      }
      return false;
    });

    try {
      renderWithProviders(
        <div role="dialog">
          <CopyIconButton value="rtsp://api:owl_test@192.0.2.10:8554/cat-room/main" />
        </div>,
      );

      const copyBtn = screen.getByRole('button', { name: 'Copy' });
      act(() => {
        copyBtn.focus();
        fireEvent.click(copyBtn);
      });

      await waitFor(() => {
        expect(copiedSelection).toBe('rtsp://api:owl_test@192.0.2.10:8554/cat-room/main');
      });
      expect(copiedInsideDialog).toBe(true);
      expect(copyBtn.querySelector('[data-testid="CheckIcon"]')).not.toBeNull();
    } finally {
      if (originalClipboard) {
        Object.defineProperty(navigator, 'clipboard', originalClipboard);
      }
      document.execCommand = originalExecCommand;
    }
  });
});
