import { onTestFinished, vi } from 'vitest';

export function mockLiveSockets() {
  const sockets: LiveSocket[] = [];
  class LiveSocket extends EventTarget {
    static readonly CONNECTING = 0;
    static readonly OPEN = 1;
    static readonly CLOSED = 3;
    readonly url: string;
    binaryType: BinaryType = 'blob';
    readyState: number = LiveSocket.CONNECTING;

    constructor(url: string | URL) {
      super();
      this.url = String(url);
      sockets.push(this);
    }

    open(codec = 'avc1.640032, mp4a.40.2') {
      this.readyState = LiveSocket.OPEN;
      this.dispatchEvent(new Event('open'));
      this.dispatchEvent(new MessageEvent('message', { data: codec }));
    }

    receive(bytes: Uint8Array) {
      this.dispatchEvent(new MessageEvent('message', { data: bytes.slice().buffer }));
    }

    close(code = 1000) {
      if (this.readyState === LiveSocket.CLOSED) return;
      this.readyState = LiveSocket.CLOSED;
      this.dispatchEvent(new CloseEvent('close', { code, wasClean: code === 1000 }));
    }
  }

  vi.stubGlobal('WebSocket', LiveSocket);
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(null, { status: 404 })),
  );
  onTestFinished(() => {
    vi.unstubAllGlobals();
  });
  return sockets;
}
