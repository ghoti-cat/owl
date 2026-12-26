interface ManagedMediaSourceWindow extends Window {
  ManagedMediaSource?: typeof MediaSource;
}

export function getMseConstructor(): typeof MediaSource | null {
  const win = window as ManagedMediaSourceWindow;
  if (typeof win.ManagedMediaSource === 'function') {
    return win.ManagedMediaSource;
  }
  if (typeof window.MediaSource === 'function') {
    return window.MediaSource;
  }
  return null;
}

// A saved audio choice doesn't count as a user gesture after a reload.
export async function playVideo(video: HTMLVideoElement): Promise<void> {
  try {
    await video.play();
  } catch (err) {
    if (video.muted || !(err instanceof DOMException) || err.name !== 'NotAllowedError') throw err;
    video.muted = true;
    await video.play();
  }
}
