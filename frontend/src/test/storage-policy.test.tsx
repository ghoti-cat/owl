import { fireEvent, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { api } from '../api/client';
import type { SystemPolicySettings } from '../api/types';
import { StoragePolicyCard } from '../pages/system/StoragePolicyCard';
import { renderWithProviders } from './testUtils';

const settings: SystemPolicySettings = {
  min_free_bytes: 5 * 1024 ** 3,
  min_free_percent: 10,
  max_storage_bytes: 0,
  default_retention_days: 14,
  event_snapshot_min_interval_sec: 15,
};

function renderPolicy() {
  const onSaved = vi.fn();
  const onError = vi.fn();
  const card = (values: SystemPolicySettings) => (
    <StoragePolicyCard settings={values} onSaved={onSaved} onError={onError} />
  );
  const { rerender } = renderWithProviders(card(settings));
  return {
    onSaved,
    onError,
    poll: (values: SystemPolicySettings) => rerender(card(values)),
    retention: screen.getByLabelText('Default Retention (days)'),
    ratio: screen.getByLabelText('Minimum Free Disk Ratio (%)'),
    save: screen.getByRole('button', { name: 'Save Policy' }),
  };
}

describe('storage policy drafts', () => {
  it('keeps edited fields across polls, follows remote changes elsewhere and retries only edits', async () => {
    const user = userEvent.setup();
    const update = vi
      .spyOn(api, 'updateSystemSettings')
      .mockRejectedValueOnce(new Error('Offline'));
    const { poll, retention, ratio, save, onError, onSaved } = renderPolicy();

    await user.clear(retention);
    poll({ ...settings });
    expect(retention).toHaveValue(null);
    await user.type(retention, '21');
    const refreshed = { ...settings, default_retention_days: 18, min_free_percent: 12 };
    poll(refreshed);
    expect(retention).toHaveValue(21);
    expect(ratio).toHaveValue(12);

    await user.click(save);
    await waitFor(() => expect(onError).toHaveBeenCalledWith('Offline'));
    poll({ ...refreshed });
    expect(retention).toHaveValue(21);
    const saved = { ...refreshed, default_retention_days: 21 };
    update.mockResolvedValueOnce(saved);
    await user.click(save);
    await waitFor(() => expect(onSaved).toHaveBeenCalledWith(saved));
    expect(update).toHaveBeenLastCalledWith({ default_retention_days: 21 });
    expect(retention).toHaveValue(21);
    poll({ ...saved, default_retention_days: 30 });
    expect(retention).toHaveValue(30);
  });

  it('keeps newer edits while an earlier save completes and reloads', async () => {
    let resolveSave!: (value: SystemPolicySettings) => void;
    const pending = new Promise<SystemPolicySettings>((resolve) => {
      resolveSave = resolve;
    });
    const update = vi.spyOn(api, 'updateSystemSettings').mockReturnValueOnce(pending);
    const { poll, retention, ratio, save, onSaved } = renderPolicy();
    fireEvent.change(retention, { target: { value: '21' } });
    fireEvent.click(save);
    expect(update).toHaveBeenCalledWith({ default_retention_days: 21 });
    fireEvent.change(retention, { target: { value: '14' } });
    fireEvent.change(screen.getByRole('slider'), { target: { value: '20' } });
    const saved = { ...settings, default_retention_days: 21 };
    resolveSave(saved);
    await waitFor(() => expect(onSaved).toHaveBeenCalledWith(saved));
    poll({ ...saved });
    expect(retention).toHaveValue(14);
    expect(ratio).toHaveValue(20);
  });
});
