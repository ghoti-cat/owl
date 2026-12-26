import { fireEvent, screen, within } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { LiveWallPage } from '../pages/LiveWallPage';
import { jsonResponse, renderWithProviders } from './testUtils';

async function mountWall(...ids: number[]) {
  const cameras = ids.map((id) => ({
    id: `cam-${id}`,
    name: `Camera ${id}`,
    slug: `camera-${id}`,
    mode: 'continuous',
    protocol: 'rtsp',
    sub_stream_url: `rtsp://192.0.2.${id}/sub`,
    capabilities: { ptz: false },
    runtime: { state: 'online', audio_codec: 'aac' },
  }));
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) =>
    String(input) === '/api/v1/cameras' ? jsonResponse({ cameras }) : jsonResponse({}, 404),
  );
  const { unmount } = renderWithProviders(<LiveWallPage />);
  await screen.findByTestId('live-camera-strip');
  return unmount;
}

function tile(id: number) {
  return screen.getByTestId(`live-camera-tile-cam-${id}`);
}

function expectWall(layout: string, ...ids: number[]) {
  expect(screen.getByTestId('live-camera-grid')).toHaveAttribute('data-layout', layout);
  expect(screen.getAllByTestId(/^live-camera-tile-/)).toHaveLength(ids.length);
  for (const id of ids) expect(tile(id)).toBeInTheDocument();
}

function preview(id: number) {
  return within(screen.getByTestId('live-camera-strip')).getByRole('button', {
    name: `Camera ${id}`,
  });
}

function tileButton(id: number, name: string) {
  return within(tile(id)).getByRole('button', { name });
}

describe('live wall preferences across visits', () => {
  it('keeps an explicit subset and includes newly added cameras after selecting all', async () => {
    const unmountInitial = await mountWall(1, 2, 3);
    expectWall('auto', 1, 2, 3);
    expect(preview(2)).toHaveAttribute('aria-pressed', 'true');
    fireEvent.click(preview(2));
    expect(preview(2)).toHaveAttribute('aria-pressed', 'false');
    expectWall('auto', 1, 3);
    unmountInitial();

    // Removing the only hidden camera must not convert a subset to "all".
    const unmountReduced = await mountWall(3, 1);
    expectWall('auto', 1, 3);
    unmountReduced();

    const unmountSubset = await mountWall(3, 1, 4);
    expectWall('auto', 1, 3);
    expect(preview(4)).toHaveAttribute('aria-pressed', 'false');
    fireEvent.click(screen.getByRole('button', { name: 'Select all' }));
    expect(preview(4)).toHaveAttribute('aria-pressed', 'true');
    unmountSubset();

    await mountWall(1, 2, 3, 4, 5);
    expectWall('auto', 1, 2, 3, 4, 5);
  });

  it('remembers an empty wall and lets a single camera be enabled from its preview', async () => {
    const unmountInitial = await mountWall(1, 2);
    fireEvent.click(screen.getByRole('button', { name: 'Deselect all' }));
    expect(screen.queryAllByTestId(/^live-camera-tile-/)).toHaveLength(0);
    unmountInitial();

    const unmountEmpty = await mountWall(1, 2, 3);
    expect(screen.queryAllByTestId(/^live-camera-tile-/)).toHaveLength(0);
    expect(preview(2)).toHaveAttribute('aria-pressed', 'false');
    fireEvent.click(preview(2));
    expect(preview(2)).toHaveAttribute('aria-pressed', 'true');
    expectWall('auto', 2);
    unmountEmpty();

    await mountWall(1, 2, 3);
    expectWall('auto', 2);
  });

  it('restores solo, its underlying page and per-camera stream and audio choices', async () => {
    const unmountInitial = await mountWall(1, 2, 3, 4);
    fireEvent.click(screen.getByRole('button', { name: '2' }));
    fireEvent.click(screen.getByRole('button', { name: 'Go to page 2' }));
    fireEvent.click(tileButton(3, 'MAIN'));
    fireEvent.click(tileButton(3, 'Unmute audio'));
    fireEvent.click(tileButton(4, 'MAIN'));
    fireEvent.doubleClick(within(tile(4)).getByTestId('pinch-zoom-surface'));
    unmountInitial();

    const unmountSolo = await mountWall(1, 2, 3, 4);
    expectWall('solo', 4);
    expect(tileButton(4, 'MAIN')).toHaveAttribute('aria-pressed', 'true');
    expect(tileButton(4, 'Unmute audio')).toBeInTheDocument();
    fireEvent.click(tileButton(4, 'SUB'));
    fireEvent.click(screen.getByRole('button', { name: 'Back to grid' }));
    expectWall('2', 3, 4);
    fireEvent.click(tileButton(3, 'Mute audio'));
    const filter = screen.getByLabelText('Filter cameras');
    fireEvent.change(filter, { target: { value: 'Camera 1' } });
    expectWall('2', 1);
    fireEvent.change(filter, { target: { value: '' } });
    expectWall('2', 3, 4);
    fireEvent.change(filter, { target: { value: 'Camera 1' } });
    unmountSolo();

    await mountWall(1, 2, 3, 4);
    expectWall('2', 3, 4);
    expect(tileButton(3, 'MAIN')).toHaveAttribute('aria-pressed', 'true');
    expect(tileButton(3, 'Unmute audio')).toBeInTheDocument();
    expect(tileButton(4, 'SUB')).toHaveAttribute('aria-pressed', 'true');
  });

  it('restores the spotlight and recovers when selected cameras disappear', async () => {
    const unmountInitial = await mountWall(1, 2, 3);
    fireEvent.click(screen.getByRole('button', { name: '8' }));
    fireEvent.click(screen.getByRole('button', { name: 'Set as Primary Camera 3' }));
    fireEvent.click(preview(1));
    unmountInitial();

    const unmountSpotlight = await mountWall(1, 2, 3);
    expect(tile(3)).toHaveAttribute('data-primary', 'true');
    fireEvent.doubleClick(within(tile(3)).getByTestId('pinch-zoom-surface'));
    unmountSpotlight();

    const unmountReduced = await mountWall(1, 2, 4);
    expectWall('8', 2);
    expect(tile(2)).toHaveAttribute('data-primary', 'true');
    unmountReduced();

    await mountWall(1, 4);
    expectWall('8', 1, 4);
  });
});
