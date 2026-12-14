package api

import (
	"context"
	"time"

	"github.com/gorilla/websocket"
)

type liveWebSocketWriter struct {
	conn *websocket.Conn
}

func (w liveWebSocketWriter) writeMessage(kind int, data []byte) error {
	if err := w.conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	return w.conn.WriteMessage(kind, data)
}

// WriteCodecs sends the raw RFC 6381 codec string before the fMP4 data.
func (w liveWebSocketWriter) WriteCodecs(mime string) error {
	return w.writeMessage(websocket.TextMessage, []byte(mime))
}

// The hub writes one initialization segment or media fragment per call.
func (w liveWebSocketWriter) Write(p []byte) (int, error) {
	if err := w.writeMessage(websocket.BinaryMessage, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func closeLiveWebSocket(conn *websocket.Conn, code int) {
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, ""), time.Now().Add(time.Second))
	_ = conn.Close()
}

func (s *Server) streamLiveWebSocket(ctx context.Context, conn *websocket.Conn, cameraID, variant string) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Hijacked sockets outlive HTTP shutdown. Closing also interrupts a blocked write.
	stopClose := context.AfterFunc(ctx, func() {
		closeLiveWebSocket(conn, websocket.CloseGoingAway)
	})

	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		defer cancel()
		// NextReader handles ping, pong and close internally. This is a one-way
		// stream, so any application message or disconnect ends the subscription.
		_, _, _ = conn.NextReader()
	}()

	err := s.hub.StreamLiveFMP4(ctx, cameraID, variant, liveWebSocketWriter{conn}, nil)
	if stopClose() {
		code := websocket.CloseNormalClosure
		if err != nil {
			s.logger.Debug("live WebSocket stream ended with error", "camera_id", cameraID, "error", err)
			code = websocket.CloseInternalServerErr
		}
		closeLiveWebSocket(conn, code)
	}
	<-readDone
}
