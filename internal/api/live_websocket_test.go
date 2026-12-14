package api_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ghoti-cat/owl/internal/api"
	"github.com/ghoti-cat/owl/internal/media/fmp4"
	"github.com/ghoti-cat/owl/internal/store"
)

func TestLiveWebSocket(t *testing.T) {
	env := newTestEnv(t, nil, api.Options{})
	resp := env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name": "Mock", "mode": "watch_only", "main_stream_url": "mock://live?fps=25&gop=5",
	}, env.adminHeaders())
	cam := decodeBody[store.Camera](t, resp)
	if resp.StatusCode != http.StatusCreated || cam.ID == "" {
		t.Fatalf("create camera: status %d", resp.StatusCode)
	}
	_, key, err := env.store.CreateAPIKey(t.Context(), "live-test", store.RoleRelay)
	if err != nil {
		t.Fatal(err)
	}
	resp = env.doJSON(http.MethodPost, "/api/v1/auth/stream-token", nil, map[string]string{"X-API-Key": key})
	token := decodeBody[struct {
		Token string `json:"token"`
	}](t, resp).Token
	if token == "" {
		t.Fatalf("issue relay token: status %d", resp.StatusCode)
	}
	endpoint := func(id, variant string) string {
		return "ws" + strings.TrimPrefix(env.httpServer.URL, "http") + "/api/v1/cameras/" + id + "/streams/" + variant + "/live.mp4"
	}
	mainURL := endpoint(cam.ID, "main")
	query := "?token=" + url.QueryEscape(token)
	dialer := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
	for _, tc := range []struct {
		name   string
		path   string
		header http.Header
		want   int
	}{
		{"anonymous", mainURL, nil, http.StatusUnauthorized},
		{"invalid token", mainURL + "?token=invalid", nil, http.StatusUnauthorized},
		{"invalid variant", endpoint(cam.ID, "other") + query, nil, http.StatusBadRequest},
		{"unknown camera", endpoint("missing", "main") + query, nil, http.StatusNotFound},
		{"foreign origin", mainURL + query, http.Header{"Origin": {"https://other.invalid"}}, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, response, err := dialer.DialContext(t.Context(), tc.path, tc.header)
			if conn != nil {
				_ = conn.Close()
			}
			if response == nil {
				t.Fatalf("no HTTP response: %v", err)
			}
			_ = response.Body.Close()
			if err == nil || response.StatusCode != tc.want {
				t.Fatalf("handshake: got %d, want %d", response.StatusCode, tc.want)
			}
		})
	}

	connect := func(path string) *websocket.Conn {
		t.Helper()
		conn, response, err := dialer.DialContext(t.Context(), path, http.Header{"Origin": {env.httpServer.URL}})
		if response != nil {
			_ = response.Body.Close()
		}
		if err != nil {
			t.Fatalf("handshake: %v", err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		kind, codec, err := conn.ReadMessage()
		if err != nil || kind != websocket.TextMessage || string(codec) != "avc1.42E01E" {
			t.Fatalf("expected raw codec text first, got type=%d payload=%.64q err=%v", kind, codec, err)
		}
		for _, want := range [][2]string{{"ftyp", "moov"}, {"moof", "mdat"}} {
			kind, data, err := conn.ReadMessage()
			if err != nil || kind != websocket.BinaryMessage {
				t.Fatalf("expected binary fMP4, got type=%d err=%v", kind, err)
			}
			boxes, err := fmp4.ParseBoxes(data)
			if err != nil || len(boxes) != 2 || boxes[0].Type != want[0] || boxes[1].Type != want[1] {
				t.Fatalf("expected %v, got %+v err=%v", want, boxes, err)
			}
		}
		return conn
	}
	waitViewers := func(want int) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for env.hub.Stats(cam.ID).Viewers != want {
			if time.Now().After(deadline) {
				t.Fatalf("expected %d live viewers, got %d", want, env.hub.Stats(cam.ID).Viewers)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	main := connect(mainURL + query)
	sub := connect(endpoint(cam.ID, "sub") + query)
	waitViewers(2)
	_ = main.Close()
	waitViewers(1)
	if kind, _, err := sub.ReadMessage(); err != nil || kind != websocket.BinaryMessage {
		t.Fatalf("remaining viewer stopped: type=%d err=%v", kind, err)
	}
	env.server.Close()
	for {
		if _, _, err := sub.ReadMessage(); err != nil {
			if !websocket.IsCloseError(err, websocket.CloseGoingAway) {
				t.Fatalf("unexpected shutdown: %v", err)
			}
			break
		}
	}
	waitViewers(0)
}
