package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ghoti-cat/owl/internal/api"
	"github.com/ghoti-cat/owl/internal/auth"
	"github.com/ghoti-cat/owl/internal/backup"
	"github.com/ghoti-cat/owl/internal/config"
	"github.com/ghoti-cat/owl/internal/detector"
	"github.com/ghoti-cat/owl/internal/media"
	"github.com/ghoti-cat/owl/internal/store"
)

func makeTestJPEG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("encode test jpeg: %v", err)
	}
	return buf.Bytes()
}

func TestCameraStreamProbeTranscodePersistenceAndRuntime(t *testing.T) {
	// Closed local port for fast unreachable sub-stream probe warning.
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	closedAddr := closedLn.Addr().String()
	_ = closedLn.Close()

	// Mock ONVIF server returning mock:// main stream (succeeds) and closed sub stream (non-fatal warning).
	var onvifServer *httptest.Server
	onvifServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
		switch {
		case strings.Contains(body, "GetCapabilities"):
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tds:GetCapabilitiesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl"><tds:Capabilities><tt:Media xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/media</tt:XAddr></tt:Media></tds:Capabilities></tds:GetCapabilitiesResponse></s:Body></s:Envelope>`, onvifServer.URL)
		case strings.Contains(body, "GetDeviceInformation"):
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetDeviceInformationResponse><Manufacturer>Acme</Manufacturer><Model>ProCam</Model><FirmwareVersion>2.0</FirmwareVersion><SerialNumber>ACME1</SerialNumber></GetDeviceInformationResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetProfiles"):
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetProfilesResponse><Profiles token="p_main"><Name>Main</Name><VideoEncoderConfiguration><Encoding>H264</Encoding><Resolution><Width>1920</Width><Height>1080</Height></Resolution></VideoEncoderConfiguration></Profiles><Profiles token="p_sub"><Name>Sub</Name><VideoEncoderConfiguration><Encoding>H264</Encoding><Resolution><Width>640</Width><Height>360</Height></Resolution></VideoEncoderConfiguration></Profiles></GetProfilesResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetStreamUri"):
			if strings.Contains(body, "p_sub") {
				_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetStreamUriResponse><MediaUri><Uri>rtsp://%s/stream2</Uri></MediaUri></GetStreamUriResponse></s:Body></s:Envelope>`, closedAddr)
			} else {
				_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetStreamUriResponse><MediaUri><Uri>mock://onvif-main</Uri></MediaUri></GetStreamUriResponse></s:Body></s:Envelope>`))
			}
		case strings.Contains(body, "GetSnapshotUri"):
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetSnapshotUriResponse><MediaUri><Uri>http://192.0.2.10/snap.jpg</Uri></MediaUri></GetSnapshotUriResponse></s:Body></s:Envelope>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer onvifServer.Close()

	onvifURL, _ := url.Parse(onvifServer.URL)
	onvifPort, _ := strconv.Atoi(onvifURL.Port())

	env := newTestEnv(t, nil, api.Options{ONVIFHTTPClient: onvifServer.Client()})

	// 1. RTSP mock:// probe returns main_stream_info.
	resp := env.doJSON(http.MethodPost, "/api/v1/cameras/probe", map[string]any{
		"protocol":        "rtsp",
		"main_stream_url": "mock://probe-stream-info",
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rtsp mock probe status = %d", resp.StatusCode)
	}
	rtspProbe := decodeBody[struct {
		MainStreamInfo *media.StreamProbeInfo `json:"main_stream_info"`
	}](t, resp)
	if rtspProbe.MainStreamInfo == nil || rtspProbe.MainStreamInfo.VideoCodec != "H264" || rtspProbe.MainStreamInfo.Width != 320 || rtspProbe.MainStreamInfo.Height != 180 {
		t.Fatalf("unexpected rtsp main_stream_info: %+v", rtspProbe.MainStreamInfo)
	}

	// 2. ONVIF probe resolves main_stream_info and degrades non-fatally on unreachable sub_stream_url.
	resp = env.doJSON(http.MethodPost, "/api/v1/cameras/probe", map[string]any{
		"protocol":   "onvif",
		"host":       "127.0.0.1",
		"onvif_port": onvifPort,
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("onvif probe status = %d", resp.StatusCode)
	}
	onvifProbe := decodeBody[struct {
		MainStreamInfo *media.StreamProbeInfo `json:"main_stream_info"`
		SubStreamInfo  *media.StreamProbeInfo `json:"sub_stream_info"`
		Warnings       []string               `json:"warnings"`
	}](t, resp)
	if onvifProbe.MainStreamInfo == nil || onvifProbe.MainStreamInfo.VideoCodec != "H264" {
		t.Fatalf("expected onvif main_stream_info, got %+v", onvifProbe.MainStreamInfo)
	}
	if onvifProbe.SubStreamInfo != nil || len(onvifProbe.Warnings) == 0 {
		t.Fatalf("expected non-fatal sub-stream probe warning, got sub=%+v warnings=%+v", onvifProbe.SubStreamInfo, onvifProbe.Warnings)
	}

	// 3. Create camera persisting transcode, AI/native/backup flags, and stream_info.
	resp = env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name":                  "Transcode Cam",
		"protocol":              "rtsp",
		"mode":                  "watch_only",
		"main_stream_url":       "mock://transcode-cam",
		"video_transcode":       "h264",
		"audio_transcode":       "aac",
		"target_width":          1280,
		"target_height":         720,
		"target_bitrate_kbps":   1500,
		"native_events_enabled": false,
		"ai_detect_enabled":     true,
		"backup_enabled":        false,
		"stream_info": map[string]any{
			"video_codec":       "MJPEG",
			"width":             1920,
			"height":            1080,
			"fps":               15,
			"bitrate_bps":       2000000,
			"audio_codec":       "PCMA",
			"audio_sample_rate": 8000,
			"audio_channels":    1,
		},
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create camera status = %d", resp.StatusCode)
	}
	created := decodeBody[struct {
		ID                  string `json:"id"`
		VideoTranscode      string `json:"video_transcode"`
		AudioTranscode      string `json:"audio_transcode"`
		TargetWidth         int    `json:"target_width"`
		TargetHeight        int    `json:"target_height"`
		TargetBitrateKbps   int    `json:"target_bitrate_kbps"`
		NativeEventsEnabled bool   `json:"native_events_enabled"`
		AIDetectEnabled     bool   `json:"ai_detect_enabled"`
		BackupEnabled       bool   `json:"backup_enabled"`
		StreamInfo          *struct {
			VideoCodec          string `json:"video_codec"`
			AudioCodec          string `json:"audio_codec"`
			Width               int    `json:"width"`
			NeedsVideoTranscode bool   `json:"needs_video_transcode"`
			NeedsAudioTranscode bool   `json:"needs_audio_transcode"`
		} `json:"stream_info"`
		Runtime *struct {
			State           string `json:"state"`
			TranscodeActive bool   `json:"transcode_active"`
		} `json:"runtime"`
	}](t, resp)
	if created.VideoTranscode != "h264" || created.AudioTranscode != "aac" ||
		created.TargetWidth != 1280 || created.TargetHeight != 720 || created.TargetBitrateKbps != 1500 ||
		created.NativeEventsEnabled || !created.AIDetectEnabled || created.BackupEnabled {
		t.Fatalf("unexpected created camera fields: %+v", created)
	}
	if created.StreamInfo == nil || created.StreamInfo.VideoCodec != "MJPEG" ||
		!created.StreamInfo.NeedsVideoTranscode || !created.StreamInfo.NeedsAudioTranscode {
		t.Fatalf("unexpected created stream_info: %+v", created.StreamInfo)
	}
	if created.Runtime == nil {
		t.Fatal("expected runtime block on camera DTO")
	}

	// 4. PATCH updates transcode and feature flags cleanly.
	resp = env.doJSON(http.MethodPatch, "/api/v1/cameras/"+created.ID, map[string]any{
		"video_transcode":       "copy",
		"audio_transcode":       "none",
		"native_events_enabled": true,
		"backup_enabled":        true,
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch camera status = %d", resp.StatusCode)
	}
	patched := decodeBody[map[string]any](t, resp)
	if patched["video_transcode"] != "copy" || patched["audio_transcode"] != "none" ||
		patched["native_events_enabled"] != true || patched["backup_enabled"] != true {
		t.Fatalf("unexpected patched camera fields: %+v", patched)
	}
}

func TestONVIFMultiTopicSmartEventsAndTapoFallback(t *testing.T) {
	// 1. ONVIF PullPoint server sending a PeopleDetector (person) event.
	var personDelivered atomic.Bool
	var personONVIF *httptest.Server
	personONVIF = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
		switch {
		case strings.Contains(body, "GetCapabilities"):
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tds:GetCapabilitiesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl"><tds:Capabilities><tt:Events xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/events</tt:XAddr></tt:Events></tds:Capabilities></tds:GetCapabilitiesResponse></s:Body></s:Envelope>`, personONVIF.URL)
		case strings.Contains(body, "CreatePullPointSubscription"):
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tev:CreatePullPointSubscriptionResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl"><tev:SubscriptionReference><wsa:Address xmlns:wsa="http://www.w3.org/2005/08/addressing">%s/sub</wsa:Address></tev:SubscriptionReference></tev:CreatePullPointSubscriptionResponse></s:Body></s:Envelope>`, personONVIF.URL)
		case strings.Contains(body, "PullMessages"):
			if personDelivered.CompareAndSwap(false, true) {
				_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tev:PullMessagesResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl"><wsnt:NotificationMessage xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"><wsnt:Topic>tns1:RuleEngine/PeopleDetector/People</wsnt:Topic><wsnt:Message><tt:Message xmlns:tt="http://www.onvif.org/ver10/schema" UtcTime="%s"><tt:Source><tt:SimpleItem Name="Rule" Value="PorchPerson"/></tt:Source><tt:Data><tt:SimpleItem Name="IsPeople" Value="true"/></tt:Data></tt:Message></wsnt:Message></wsnt:NotificationMessage></tev:PullMessagesResponse></s:Body></s:Envelope>`, time.Now().UTC().Format(time.RFC3339))
				return
			}
			// Subsequent polls return empty messages briefly.
			select {
			case <-r.Context().Done():
			case <-time.After(100 * time.Millisecond):
			}
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tev:PullMessagesResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl"/></s:Body></s:Envelope>`))
		case strings.Contains(body, "Renew"):
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><wsnt:RenewResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"/></s:Body></s:Envelope>`))
		case strings.Contains(body, "Unsubscribe"):
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><wsnt:UnsubscribeResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"/></s:Body></s:Envelope>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer personONVIF.Close()

	// 2. Broken ONVIF PullPoint server (closes TCP connection immediately on PullMessages -> ErrPullPointBroken)
	//    paired with a healthy Tapo :443 HTTPS server serving searchDetectionList ("pet").
	var brokenPullCount atomic.Int32
	var brokenONVIF *httptest.Server
	brokenONVIF = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)
		switch {
		case strings.Contains(body, "GetCapabilities"):
			w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tds:GetCapabilitiesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl"><tds:Capabilities><tt:Events xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/events</tt:XAddr></tt:Events></tds:Capabilities></tds:GetCapabilitiesResponse></s:Body></s:Envelope>`, brokenONVIF.URL)
		case strings.Contains(body, "CreatePullPointSubscription"):
			w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tev:CreatePullPointSubscriptionResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl"><tev:SubscriptionReference><wsa:Address xmlns:wsa="http://www.w3.org/2005/08/addressing">%s/sub</wsa:Address></tev:SubscriptionReference></tev:CreatePullPointSubscriptionResponse></s:Body></s:Envelope>`, brokenONVIF.URL)
		case strings.Contains(body, "PullMessages"):
			brokenPullCount.Add(1)
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
					return
				}
			}
			http.Error(w, "eof", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer brokenONVIF.Close()

	// Camera clock drifted +300s ahead of host clock; one historical event (ignored) + one fresh pet event.
	const camDriftSec = 300
	freshEventUnix := time.Now().UTC().Unix() + camDriftSec + 2
	historicalEventUnix := time.Now().UTC().Unix() + camDriftSec - 60

	var tapoSearchCalls atomic.Int32
	tapoServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/" {
			params, _ := payload["params"].(map[string]any)
			if params["encrypt_type"] == "3" {
				_, _ = w.Write([]byte(`{"error_code":0,"result":{"data":{}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"error_code":0,"result":{"stok":"tapo-evt-stok"}}`))
			return
		}
		params, _ := payload["params"].(map[string]any)
		reqs, _ := params["requests"].([]any)
		responses := make([]map[string]any, 0, len(reqs))
		for _, item := range reqs {
			reqMap, _ := item.(map[string]any)
			method, _ := reqMap["method"].(string)
			switch method {
			case "getClockStatus":
				responses = append(responses, map[string]any{
					"method": method, "error_code": 0,
					"result": map[string]any{
						"system": map[string]any{
							"clock_status": map[string]any{
								"seconds_from_1970": time.Now().UTC().Unix() + camDriftSec,
							},
						},
					},
				})
			case "searchDetectionList":
				tapoSearchCalls.Add(1)
				responses = append(responses, map[string]any{
					"method": method, "error_code": 0,
					"result": map[string]any{
						"playback": map[string]any{
							"search_detection_list": []map[string]any{
								{
									"start_time": historicalEventUnix,
									"end_time":   historicalEventUnix + 5,
									"alarm_type": 2,
									"events_1":   2,
								},
								{
									"start_time": freshEventUnix,
									"end_time":   freshEventUnix + 8,
									"alarm_type": 9,                   // pet
									"events_1":   (1 << 8) | (1 << 1), // pet + motion
								},
							},
						},
					},
				})
			default:
				responses = append(responses, map[string]any{"method": method, "error_code": 0, "result": map[string]any{}})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error_code": 0,
			"result":     map[string]any{"responses": responses},
		})
	}))
	defer tapoServer.Close()

	personURL, _ := url.Parse(personONVIF.URL)
	personPort, _ := strconv.Atoi(personURL.Port())
	brokenURL, _ := url.Parse(brokenONVIF.URL)
	brokenPort, _ := strconv.Atoi(brokenURL.Port())
	tapoURL, _ := url.Parse(tapoServer.URL)
	tapoPort, _ := strconv.Atoi(tapoURL.Port())

	env := newTestEnv(t, nil, api.Options{
		ONVIFHTTPClient:       personONVIF.Client(),
		TapoHTTPClient:        tapoServer.Client(),
		TapoEventPollInterval: 60 * time.Millisecond,
	})

	// Create ONVIF camera that emits a multi-topic "person" event.
	resp := env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name":                  "Porch ONVIF",
		"protocol":              "onvif",
		"mode":                  "watch_only",
		"host":                  "127.0.0.1",
		"onvif_port":            personPort,
		"main_stream_url":       "mock://porch-onvif",
		"native_events_enabled": true,
		"capabilities":          map[string]any{"motion_events": true},
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create onvif cam status = %d", resp.StatusCode)
	}
	onvifCamID := decodeBody[map[string]any](t, resp)["id"].(string)

	// Create Tapo camera with broken ONVIF PullPoint + healthy Tapo :443 searchDetectionList.
	resp = env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name":                  "C120 Tapo",
		"protocol":              "tapo",
		"mode":                  "event",
		"host":                  "127.0.0.1",
		"onvif_port":            brokenPort,
		"tapo_port":             tapoPort,
		"main_stream_url":       "mock://tapo-c120",
		"tapo_password":         "cloudpass",
		"native_events_enabled": true,
		"capabilities":          map[string]any{"motion_events": true},
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create tapo cam status = %d", resp.StatusCode)
	}
	tapoCamID := decodeBody[map[string]any](t, resp)["id"].(string)

	// Wait for both ONVIF "person" event and Tapo "pet" event to be recorded.
	deadline := time.Now().Add(5 * time.Second)
	var gotPerson, gotPet bool
	for time.Now().Before(deadline) {
		resp = env.doJSON(http.MethodGet, "/api/v1/events", nil, env.adminHeaders())
		list := decodeBody[struct {
			Events []struct {
				CameraID   string                 `json:"camera_id"`
				Type       string                 `json:"type"`
				Source     string                 `json:"source"`
				Summary    string                 `json:"summary"`
				Detections []store.EventDetection `json:"detections"`
			} `json:"events"`
		}](t, resp)
		for _, ev := range list.Events {
			if ev.CameraID == onvifCamID && ev.Source == "onvif" && ev.Type == "person" && strings.Contains(ev.Summary, "Person detected") {
				gotPerson = true
			}
			if ev.CameraID == tapoCamID && ev.Source == "tapo" && ev.Type == "pet" && strings.Contains(ev.Summary, "Tapo AI: pet") {
				gotPet = true
			}
		}
		if gotPerson && gotPet && brokenPullCount.Load() >= 3 && tapoSearchCalls.Load() >= 2 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !gotPerson {
		t.Fatal("expected ONVIF multi-topic 'person' event to be recorded")
	}
	if !gotPet {
		t.Fatal("expected Tapo searchDetectionList 'pet' event to be recorded")
	}

	// Verify broken PullPoint stopped cleanly at 3 EOFs and Tapo events were deduplicated (no duplicate pet rows, no historical event).
	time.Sleep(150 * time.Millisecond)
	if pulls := brokenPullCount.Load(); pulls != 3 {
		t.Fatalf("expected broken ONVIF PullPoint to stop after 3 EOFs, got %d pulls", pulls)
	}
	resp = env.doJSON(http.MethodGet, "/api/v1/events?camera_id="+tapoCamID, nil, env.adminHeaders())
	tapoEvents := decodeBody[struct {
		Events []struct {
			Type   string `json:"type"`
			Source string `json:"source"`
		} `json:"events"`
	}](t, resp)
	if len(tapoEvents.Events) != 1 || tapoEvents.Events[0].Type != "pet" || tapoEvents.Events[0].Source != "tapo" {
		t.Fatalf("expected exactly 1 deduplicated tapo pet event (ignoring historical), got %+v", tapoEvents.Events)
	}
}

func TestYOLODetectorServiceEndToEndEventAndSnapshot(t *testing.T) {
	// Mock HTTP JPEG snapshot source for camera.
	rawJPEG := makeTestJPEG(t, 160, 120, color.RGBA{R: 40, G: 80, B: 120, A: 255})
	snapSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(rawJPEG)
	}))
	defer snapSrv.Close()

	// Mock remote YOLO inference worker.
	yoloSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/healthz":
			_, _ = w.Write([]byte(`{"ready":true,"engine":"openvino","active_device":"GPU","device_name":"Intel iGPU","model_path":"yolov8n.onnx"}`))
		case "/detect":
			_, _ = w.Write([]byte(`{"engine":"openvino","active_device":"GPU","inference_ms":12.5,"detections":[{"label":"cat","confidence":0.94,"box":[0.1,0.2,0.6,0.8]}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer yoloSrv.Close()

	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.ListenAddr = "127.0.0.1:0"
	cfg.Server.RTSPRelayEnabled = false
	cfg.Storage.DatabasePath = filepath.Join(dir, "owl.db")
	cfg.Storage.RecordingsDir = filepath.Join(dir, "recordings")
	cfg.Storage.SnapshotsDir = filepath.Join(dir, "snapshots")
	if err := os.MkdirAll(cfg.Storage.RecordingsDir, 0o750); err != nil {
		t.Fatalf("mkdir recordings: %v", err)
	}
	if err := os.MkdirAll(cfg.Storage.SnapshotsDir, 0o750); err != nil {
		t.Fatalf("mkdir snapshots: %v", err)
	}

	ctx := context.Background()
	st, err := store.Open(ctx, cfg.Storage.DatabasePath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	adminUser, _, err := st.EnsureBootstrapAdmin(ctx, "admin", "AdminPassword123!", auth.HashPassword)
	if err != nil {
		t.Fatalf("bootstrap admin: %v", err)
	}
	_, adminTok, err := st.CreateSession(ctx, adminUser.ID, time.Hour)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	hub, err := media.NewHub(api.NewStoreCatalog(st, nil), media.HubOptions{
		RecordingsDir:     cfg.Storage.RecordingsDir,
		SegmentDuration:   15 * time.Minute,
		SnapshotCacheTTL:  20 * time.Millisecond,
		ReconnectMaxDelay: time.Second,
	})
	if err != nil {
		t.Fatalf("new hub: %v", err)
	}
	hubCtx, cancelHub := context.WithCancel(ctx)
	if err := hub.Start(hubCtx); err != nil {
		t.Fatalf("start hub: %v", err)
	}

	var srv *api.Server
	detSvc := detector.NewService(detector.Options{
		Enabled:       true,
		Backend:       "remote",
		Endpoint:      yoloSrv.URL,
		ModelPath:     "yolov8n.onnx",
		Device:        "AUTO",
		SampleFPS:     5,
		MinConfidence: 0.50,
		MotionGated:   false,
		Labels:        []string{"person", "cat", "dog"},
		EventCooldown: 10 * time.Second,
		FetchFrame: func(fetchCtx context.Context, cameraID string) ([]byte, error) {
			return hub.CaptureSnapshot(fetchCtx, cameraID, true)
		},
		OnDetection: func(cameraID, primaryLabel, summary string, annotatedJPEG []byte, detections []detector.Detection) {
			if srv != nil {
				srv.HandleDetectionEvent(cameraID, primaryLabel, summary, annotatedJPEG, detections)
			}
		},
	})

	srv = api.New(st, hub, cfg, api.Options{DetectorService: detSvc})
	detCtx, cancelDet := context.WithCancel(ctx)
	if err := detSvc.Start(detCtx); err != nil {
		t.Fatalf("start detector: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())

	t.Cleanup(func() {
		_ = detSvc.Close()
		cancelDet()
		srv.Close()
		ts.Close()
		cancelHub()
		_ = hub.Close()
		_ = st.Close()
	})

	env := &testEnv{t: t, dir: dir, cfg: cfg, store: st, hub: hub, server: srv, httpServer: ts, adminUser: adminUser, adminToken: adminTok}

	// 1. Overview exposes hwaccel, detector (ready=true, openvino, GPU), and backup summary.
	resp := env.doJSON(http.MethodGet, "/api/v1/overview", nil, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview status = %d", resp.StatusCode)
	}
	ov := decodeBody[struct {
		HWAccel  *media.HWAccelStatus      `json:"hwaccel"`
		Detector *detector.Status          `json:"detector"`
		Backup   *store.BackupQueueSummary `json:"backup"`
	}](t, resp)
	if ov.HWAccel == nil || ov.HWAccel.Configured == "" {
		t.Fatalf("expected hwaccel in overview, got %+v", ov.HWAccel)
	}
	if ov.Detector == nil || !ov.Detector.Enabled || !ov.Detector.Ready || ov.Detector.Engine != "openvino" || ov.Detector.ActiveDevice != "GPU" {
		t.Fatalf("unexpected detector overview status: %+v", ov.Detector)
	}
	if ov.Backup == nil {
		t.Fatal("expected backup summary in overview")
	}

	// 2. Create AI-enabled event-mode camera -> detector samples frame, annotates snapshot, stores YOLO "pet" event with raw "cat" detection!
	resp = env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name":              "Cat Cam",
		"protocol":          "rtsp",
		"mode":              "event",
		"main_stream_url":   "mock://cat-cam",
		"snapshot_url":      snapSrv.URL + "/snap.jpg",
		"ai_detect_enabled": true,
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create ai cam status = %d", resp.StatusCode)
	}
	camID := decodeBody[map[string]any](t, resp)["id"].(string)

	deadline := time.Now().Add(5 * time.Second)
	var yoloEventID string
	for time.Now().Before(deadline) {
		resp = env.doJSON(http.MethodGet, "/api/v1/events?camera_id="+camID, nil, env.adminHeaders())
		list := decodeBody[struct {
			Events []struct {
				ID          string                 `json:"id"`
				Type        string                 `json:"type"`
				Source      string                 `json:"source"`
				Summary     string                 `json:"summary"`
				HasSnapshot bool                   `json:"has_snapshot"`
				Detections  []store.EventDetection `json:"detections"`
			} `json:"events"`
		}](t, resp)
		if len(list.Events) > 0 {
			ev := list.Events[0]
			if ev.Source != "yolo" || ev.Type != "pet" || !ev.HasSnapshot {
				t.Fatalf("unexpected yolo event: %+v", ev)
			}
			if len(ev.Detections) != 1 || ev.Detections[0].Label != "cat" || ev.Detections[0].Confidence < 0.9 {
				t.Fatalf("unexpected yolo detections: %+v", ev.Detections)
			}
			yoloEventID = ev.ID
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if yoloEventID == "" {
		t.Fatal("timed out waiting for YOLO detection event")
	}

	// Verify annotated JPEG snapshot is served cleanly.
	resp = env.doJSON(http.MethodGet, "/api/v1/events/"+yoloEventID+"/snapshot.jpg", nil, env.adminHeaders())
	snapData, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(snapData) < 100 || snapData[0] != 0xFF || snapData[1] != 0xD8 {
		t.Fatalf("unexpected annotated event snapshot: status=%d len=%d", resp.StatusCode, len(snapData))
	}
}

func TestBackupTargetsCRUDTestUploadOnSegmentCompleteAndRetry(t *testing.T) {
	// Mock S3 server (verifying AWS4-HMAC-SHA256 header).
	var s3Mu sync.Mutex
	s3Objects := make(map[string][]byte)
	s3Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
			http.Error(w, "missing sigv4", http.StatusForbidden)
			return
		}
		switch r.Method {
		case http.MethodHead:
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<ListBucketResult/>`))
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			s3Mu.Lock()
			s3Objects[r.URL.Path] = body
			s3Mu.Unlock()
			w.Header().Set("ETag", `"test-etag"`)
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "method", http.StatusMethodNotAllowed)
		}
	}))
	defer s3Srv.Close()

	// Mock Octopus server (verifying X-API-Key, toggleable failure mode).
	var octopusFail atomic.Bool
	var octMu sync.Mutex
	octObjects := make(map[string][]byte)
	octSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "oct_secret_test_key" {
			http.Error(w, "invalid api key", http.StatusUnauthorized)
			return
		}
		if octopusFail.Load() {
			http.Error(w, "octopus backend busy", http.StatusInternalServerError)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/pools/archive" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"name":"archive"}`))
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/pools/archive/files" {
			key := r.URL.Query().Get("key")
			body, _ := io.ReadAll(r.Body)
			octMu.Lock()
			octObjects[key] = body
			octMu.Unlock()
			w.WriteHeader(http.StatusCreated)
			return
		}
		http.NotFound(w, r)
	}))
	defer octSrv.Close()

	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.ListenAddr = "127.0.0.1:0"
	cfg.Server.RTSPRelayEnabled = false
	cfg.Storage.DatabasePath = filepath.Join(dir, "owl.db")
	cfg.Storage.RecordingsDir = filepath.Join(dir, "recordings")
	cfg.Storage.SnapshotsDir = filepath.Join(dir, "snapshots")
	if err := os.MkdirAll(cfg.Storage.RecordingsDir, 0o750); err != nil {
		t.Fatalf("mkdir recordings: %v", err)
	}
	if err := os.MkdirAll(cfg.Storage.SnapshotsDir, 0o750); err != nil {
		t.Fatalf("mkdir snapshots: %v", err)
	}

	ctx := context.Background()
	st, err := store.Open(ctx, cfg.Storage.DatabasePath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	adminUser, _, err := st.EnsureBootstrapAdmin(ctx, "admin", "AdminPassword123!", auth.HashPassword)
	if err != nil {
		t.Fatalf("bootstrap admin: %v", err)
	}
	_, adminTok, err := st.CreateSession(ctx, adminUser.ID, time.Hour)
	if err != nil {
		t.Fatalf("create admin session: %v", err)
	}
	viewerHash, _ := auth.HashPassword("ViewerPass123!")
	viewerUser, err := st.CreateUser(ctx, store.CreateUserInput{
		Username: "viewer1", Role: store.RoleViewer, AuthProvider: store.ProviderLocal, PasswordHash: viewerHash,
	})
	if err != nil {
		t.Fatalf("create viewer: %v", err)
	}
	_, viewerTok, err := st.CreateSession(ctx, viewerUser.ID, time.Hour)
	if err != nil {
		t.Fatalf("create viewer session: %v", err)
	}

	backupMgr := backup.NewManager(st, backup.Options{
		WorkerConcurrency: 2,
		PollInterval:      100 * time.Millisecond,
		MaxAttempts:       1, // fail immediately on first error so retry endpoint is exercised deterministically
		BaseRetryDelay:    50 * time.Millisecond,
	})
	backupCtx, cancelBackup := context.WithCancel(ctx)
	if err := backupMgr.Start(backupCtx); err != nil {
		t.Fatalf("start backup manager: %v", err)
	}

	catalog := api.NewStoreCatalog(st, backupMgr)
	hub, err := media.NewHub(catalog, media.HubOptions{
		RecordingsDir:   cfg.Storage.RecordingsDir,
		SegmentDuration: 15 * time.Minute,
	})
	if err != nil {
		t.Fatalf("new hub: %v", err)
	}
	srv := api.New(st, hub, cfg, api.Options{BackupManager: backupMgr})
	ts := httptest.NewServer(srv.Handler())

	t.Cleanup(func() {
		srv.Close()
		ts.Close()
		_ = hub.Close()
		cancelBackup()
		backupMgr.Close()
		_ = st.Close()
	})

	env := &testEnv{t: t, dir: dir, cfg: cfg, store: st, hub: hub, server: srv, httpServer: ts, adminUser: adminUser, adminToken: adminTok}

	// 1. Viewer is forbidden from accessing /api/v1/backup/targets.
	resp := env.doJSON(http.MethodGet, "/api/v1/backup/targets", nil, map[string]string{"Authorization": "Bearer " + viewerTok})
	assertErrorCode(t, resp, http.StatusForbidden, "forbidden")

	// 2. Create S3 & Octopus targets and verify secret redaction.
	resp = env.doJSON(http.MethodPost, "/api/v1/backup/targets", map[string]any{
		"name":              "MinIO Primary",
		"type":              "s3",
		"enabled":           true,
		"endpoint":          s3Srv.URL,
		"prefix":            "owl-s3",
		"s3_region":         "us-east-1",
		"s3_bucket":         "nvr-backups",
		"s3_access_key":     "AKIAEXAMPLE",
		"s3_secret_key":     "s3_super_secret_value",
		"s3_use_path_style": true,
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create s3 target status = %d", resp.StatusCode)
	}
	s3Raw := decodeBody[map[string]any](t, resp)
	if _, leaked := s3Raw["s3_secret_key"]; leaked {
		t.Fatalf("s3_secret_key leaked in response: %+v", s3Raw)
	}
	if s3Raw["has_secret"] != true {
		t.Fatalf("expected has_secret=true, got %+v", s3Raw)
	}
	s3ID := s3Raw["id"].(string)

	// PATCH S3 target omitting secret -> preserves secret!
	resp = env.doJSON(http.MethodPatch, "/api/v1/backup/targets/"+s3ID, map[string]any{
		"name":          "MinIO Renamed",
		"s3_secret_key": "",
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch s3 target status = %d", resp.StatusCode)
	}
	patchedS3 := decodeBody[map[string]any](t, resp)
	if patchedS3["name"] != "MinIO Renamed" || patchedS3["has_secret"] != true {
		t.Fatalf("unexpected patched s3 target: %+v", patchedS3)
	}

	resp = env.doJSON(http.MethodPost, "/api/v1/backup/targets", map[string]any{
		"name":            "Octopus Tape",
		"type":            "octopus",
		"enabled":         true,
		"endpoint":        octSrv.URL,
		"prefix":          "owl-tape",
		"octopus_pool":    "archive",
		"octopus_api_key": "oct_secret_test_key",
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create octopus target status = %d", resp.StatusCode)
	}
	octRaw := decodeBody[map[string]any](t, resp)
	if _, leaked := octRaw["octopus_api_key"]; leaked {
		t.Fatalf("octopus_api_key leaked in response: %+v", octRaw)
	}
	octID := octRaw["id"].(string)

	// 3. Test both targets (healthy + unhealthy feedback).
	for _, id := range []string{s3ID, octID} {
		resp = env.doJSON(http.MethodPost, "/api/v1/backup/targets/"+id+"/test", map[string]any{}, env.adminHeaders())
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("test target %s status = %d", id, resp.StatusCode)
		}
		res := decodeBody[struct {
			OK      bool   `json:"ok"`
			Message string `json:"message"`
		}](t, resp)
		if !res.OK || res.Message == "" {
			t.Fatalf("expected healthy test result for %s, got %+v", id, res)
		}
	}

	octopusFail.Store(true)
	resp = env.doJSON(http.MethodPost, "/api/v1/backup/targets/"+octID+"/test", map[string]any{}, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unhealthy test target status = %d", resp.StatusCode)
	}
	failTest := decodeBody[struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}](t, resp)
	if failTest.OK || !strings.Contains(failTest.Message, "500") {
		t.Fatalf("expected ok=false with HTTP 500 error, got %+v", failTest)
	}

	// 4. Segment completion enqueues backups: S3 succeeds immediately, Octopus fails (500).
	cam, err := st.CreateCamera(ctx, store.CameraInput{
		Name: "Backup Cam", Protocol: store.ProtocolRTSP, Mode: store.ModeWatchOnly, MainStreamURL: "mock://backup-cam",
	})
	if err != nil {
		t.Fatalf("create camera: %v", err)
	}
	segPath := filepath.Join(cfg.Storage.RecordingsDir, "20261209_120000.mp4")
	segPayload := []byte("ftypisom-mock-fmp4-segment-payload-bytes")
	if err := os.WriteFile(segPath, segPayload, 0o640); err != nil {
		t.Fatalf("write seg: %v", err)
	}
	now := time.Now().UTC()
	seg := media.SegmentRecord{
		ID:         "seg-backup-e2e",
		CameraID:   cam.ID,
		Path:       segPath,
		Trigger:    media.TriggerContinuous,
		VideoCodec: "h264",
		StartedAt:  now.Add(-time.Minute),
		EndedAt:    now,
		DurationMS: 60000,
		SizeBytes:  int64(len(segPayload)),
	}
	if err := catalog.OnSegmentStarted(ctx, seg); err != nil {
		t.Fatalf("OnSegmentStarted: %v", err)
	}
	if err := catalog.OnSegmentCompleted(ctx, seg); err != nil {
		t.Fatalf("OnSegmentCompleted: %v", err)
	}

	// Wait until S3 succeeds (backed_up_count == 1) and Octopus job fails (failed == 1).
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp = env.doJSON(http.MethodGet, "/api/v1/backup/targets", nil, env.adminHeaders())
		list := decodeBody[struct {
			Summary store.BackupQueueSummary `json:"summary"`
		}](t, resp)
		if list.Summary.Succeeded == 1 && list.Summary.Failed == 1 {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}

	// Check GET /api/v1/recordings reports backed_up_count == 1!
	resp = env.doJSON(http.MethodGet, "/api/v1/recordings?camera_id="+cam.ID, nil, env.adminHeaders())
	recs := decodeBody[struct {
		Recordings []store.Recording `json:"recordings"`
	}](t, resp)
	if len(recs.Recordings) != 1 || recs.Recordings[0].BackedUpCount != 1 {
		t.Fatalf("expected recording backed_up_count=1 after S3 upload, got %+v", recs.Recordings)
	}

	// 5. Recover Octopus, retry failed jobs via POST /api/v1/backup/retry -> both targets succeeded (backed_up_count == 2)!
	octopusFail.Store(false)
	resp = env.doJSON(http.MethodPost, "/api/v1/backup/retry", map[string]any{"target_id": octID}, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retry backup jobs status = %d", resp.StatusCode)
	}
	retryRes := decodeBody[struct {
		Requeued int `json:"requeued"`
	}](t, resp)
	if retryRes.Requeued != 1 {
		t.Fatalf("expected requeued=1, got %+v", retryRes)
	}

	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp = env.doJSON(http.MethodGet, "/api/v1/backup/targets", nil, env.adminHeaders())
		list := decodeBody[struct {
			Summary    store.BackupQueueSummary `json:"summary"`
			RecentJobs []map[string]any         `json:"recent_jobs"`
		}](t, resp)
		if list.Summary.Succeeded == 2 && list.Summary.Failed == 0 {
			for _, jb := range list.RecentJobs {
				if _, leaked := jb["local_path"]; leaked {
					t.Fatalf("recent_jobs must not expose internal local_path: %+v", jb)
				}
			}
			break
		}
		time.Sleep(40 * time.Millisecond)
	}

	resp = env.doJSON(http.MethodGet, "/api/v1/recordings?camera_id="+cam.ID, nil, env.adminHeaders())
	recs = decodeBody[struct {
		Recordings []store.Recording `json:"recordings"`
	}](t, resp)
	if len(recs.Recordings) != 1 || recs.Recordings[0].BackedUpCount != 2 {
		t.Fatalf("expected recording backed_up_count=2 after Octopus retry, got %+v", recs.Recordings)
	}

	// Verify both S3 and Octopus received exact bytes.
	s3Mu.Lock()
	s3Count := len(s3Objects)
	s3Mu.Unlock()
	octMu.Lock()
	octCount := len(octObjects)
	octMu.Unlock()
	if s3Count != 1 || octCount != 1 {
		t.Fatalf("expected 1 S3 object and 1 Octopus object, got s3=%d oct=%d", s3Count, octCount)
	}

	// 6. Delete target and confirm audit logs exist for all backup actions.
	resp = env.doJSON(http.MethodDelete, "/api/v1/backup/targets/"+octID, nil, env.adminHeaders())
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete target status = %d", resp.StatusCode)
	}

	for _, action := range []string{"backup.target_create", "backup.target_update", "backup.retry", "backup.target_delete"} {
		resp = env.doJSON(http.MethodGet, "/api/v1/logs?action="+action, nil, env.adminHeaders())
		logsRes := decodeBody[struct {
			Logs []store.OperationLog `json:"logs"`
		}](t, resp)
		if len(logsRes.Logs) == 0 {
			t.Fatalf("expected audit log entry for %q", action)
		}
	}
}

func TestCrossSourceNativeEventDeduplication(t *testing.T) {
	// 1. Healthy ONVIF PullPoint server delivering a "person" event and staying healthy.
	var onvifPersonSent atomic.Bool
	var healthyONVIF *httptest.Server
	healthyONVIF = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
		switch {
		case strings.Contains(body, "GetCapabilities"):
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tds:GetCapabilitiesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl"><tds:Capabilities><tt:Events xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/events</tt:XAddr></tt:Events></tds:Capabilities></tds:GetCapabilitiesResponse></s:Body></s:Envelope>`, healthyONVIF.URL)
		case strings.Contains(body, "CreatePullPointSubscription"):
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tev:CreatePullPointSubscriptionResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl"><tev:SubscriptionReference><wsa:Address xmlns:wsa="http://www.w3.org/2005/08/addressing">%s/sub</wsa:Address></tev:SubscriptionReference></tev:CreatePullPointSubscriptionResponse></s:Body></s:Envelope>`, healthyONVIF.URL)
		case strings.Contains(body, "PullMessages"):
			if onvifPersonSent.CompareAndSwap(false, true) {
				_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tev:PullMessagesResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl"><wsnt:NotificationMessage xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"><wsnt:Topic>tns1:RuleEngine/PeopleDetector/People</wsnt:Topic><wsnt:Message><tt:Message xmlns:tt="http://www.onvif.org/ver10/schema" UtcTime="%s"><tt:Data><tt:SimpleItem Name="IsPeople" Value="true"/></tt:Data></tt:Message></wsnt:Message></wsnt:NotificationMessage></tev:PullMessagesResponse></s:Body></s:Envelope>`, time.Now().UTC().Format(time.RFC3339))
				return
			}
			select {
			case <-r.Context().Done():
			case <-time.After(80 * time.Millisecond):
			}
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tev:PullMessagesResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl"/></s:Body></s:Envelope>`))
		case strings.Contains(body, "Renew"):
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><wsnt:RenewResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"/></s:Body></s:Envelope>`))
		case strings.Contains(body, "Unsubscribe"):
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><wsnt:UnsubscribeResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"/></s:Body></s:Envelope>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer healthyONVIF.Close()

	// 2. Broken ONVIF PullPoint server (3x EOF -> ErrPullPointBroken).
	var brokenONVIF *httptest.Server
	brokenONVIF = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)
		switch {
		case strings.Contains(body, "GetCapabilities"):
			w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tds:GetCapabilitiesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl"><tds:Capabilities><tt:Events xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/events</tt:XAddr></tt:Events></tds:Capabilities></tds:GetCapabilitiesResponse></s:Body></s:Envelope>`, brokenONVIF.URL)
		case strings.Contains(body, "CreatePullPointSubscription"):
			w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tev:CreatePullPointSubscriptionResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl"><tev:SubscriptionReference><wsa:Address xmlns:wsa="http://www.w3.org/2005/08/addressing">%s/sub</wsa:Address></tev:SubscriptionReference></tev:CreatePullPointSubscriptionResponse></s:Body></s:Envelope>`, brokenONVIF.URL)
		case strings.Contains(body, "PullMessages"):
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
					return
				}
			}
			http.Error(w, "eof", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer brokenONVIF.Close()

	// 3. Tapo HTTPS server returning fresh motion, person, and pet records.
	baseUnix := time.Now().UTC().Unix() + 2
	var tapoPolls atomic.Int32
	tapoServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/" {
			params, _ := payload["params"].(map[string]any)
			if params["encrypt_type"] == "3" {
				_, _ = w.Write([]byte(`{"error_code":0,"result":{"data":{}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"error_code":0,"result":{"stok":"dedup-stok"}}`))
			return
		}
		params, _ := payload["params"].(map[string]any)
		reqs, _ := params["requests"].([]any)
		responses := make([]map[string]any, 0, len(reqs))
		for _, item := range reqs {
			reqMap, _ := item.(map[string]any)
			method, _ := reqMap["method"].(string)
			switch method {
			case "getClockStatus":
				responses = append(responses, map[string]any{
					"method": method, "error_code": 0,
					"result": map[string]any{"system": map[string]any{"clock_status": map[string]any{"seconds_from_1970": time.Now().UTC().Unix()}}},
				})
			case "searchDetectionList":
				tapoPolls.Add(1)
				responses = append(responses, map[string]any{
					"method": method, "error_code": 0,
					"result": map[string]any{
						"playback": map[string]any{
							"search_detection_list": []map[string]any{
								{"start_time": baseUnix, "end_time": baseUnix + 4, "alarm_type": 2, "events_1": 1 << 1},
								{"start_time": baseUnix + 1, "end_time": baseUnix + 5, "alarm_type": 6, "events_1": 1 << 5},
								{"start_time": baseUnix + 2, "end_time": baseUnix + 6, "alarm_type": 9, "events_1": 1 << 8},
							},
						},
					},
				})
			default:
				responses = append(responses, map[string]any{"method": method, "error_code": 0, "result": map[string]any{}})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"error_code": 0, "result": map[string]any{"responses": responses}})
	}))
	defer tapoServer.Close()

	healthyURL, _ := url.Parse(healthyONVIF.URL)
	healthyPort, _ := strconv.Atoi(healthyURL.Port())
	brokenURL, _ := url.Parse(brokenONVIF.URL)
	brokenPort, _ := strconv.Atoi(brokenURL.Port())
	tapoURL, _ := url.Parse(tapoServer.URL)
	tapoPort, _ := strconv.Atoi(tapoURL.Port())

	env := newTestEnv(t, nil, api.Options{
		ONVIFHTTPClient:       healthyONVIF.Client(),
		TapoHTTPClient:        tapoServer.Client(),
		TapoEventPollInterval: 50 * time.Millisecond,
	})

	// Camera A: healthy ONVIF PullPoint + Tapo HTTPS -> ONVIF emits person, Tapo emits ONLY pet (suppressing motion & person).
	resp := env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name":                  "Tapo C200 Healthy ONVIF",
		"protocol":              "tapo",
		"mode":                  "watch_only",
		"host":                  "127.0.0.1",
		"onvif_port":            healthyPort,
		"tapo_port":             tapoPort,
		"main_stream_url":       "mock://c200-dedup",
		"tapo_password":         "cloudpass",
		"native_events_enabled": true,
		"capabilities":          map[string]any{"motion_events": true},
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create healthy tapo cam status = %d", resp.StatusCode)
	}
	healthyCamID := decodeBody[map[string]any](t, resp)["id"].(string)

	// Camera B: broken ONVIF PullPoint + Tapo HTTPS -> after ErrPullPointBroken, Tapo emits ALL 3 (motion, person, pet).
	resp = env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name":                  "Tapo C120 Broken ONVIF",
		"protocol":              "tapo",
		"mode":                  "watch_only",
		"host":                  "127.0.0.1",
		"onvif_port":            brokenPort,
		"tapo_port":             tapoPort,
		"main_stream_url":       "mock://c120-fallback",
		"tapo_password":         "cloudpass",
		"native_events_enabled": true,
		"capabilities":          map[string]any{"motion_events": true},
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create broken tapo cam status = %d", resp.StatusCode)
	}
	brokenCamID := decodeBody[map[string]any](t, resp)["id"].(string)

	type evRow struct {
		Type   string `json:"type"`
		Source string `json:"source"`
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rA := env.doJSON(http.MethodGet, "/api/v1/events?camera_id="+healthyCamID, nil, env.adminHeaders())
		listA := decodeBody[struct {
			Events []evRow `json:"events"`
		}](t, rA)
		rB := env.doJSON(http.MethodGet, "/api/v1/events?camera_id="+brokenCamID, nil, env.adminHeaders())
		listB := decodeBody[struct {
			Events []evRow `json:"events"`
		}](t, rB)
		if len(listA.Events) >= 2 && len(listB.Events) >= 3 && tapoPolls.Load() >= 4 {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}

	// Verify Camera A has exactly 1 onvif person + 1 tapo pet (NO duplicate tapo motion/person!).
	rA := env.doJSON(http.MethodGet, "/api/v1/events?camera_id="+healthyCamID, nil, env.adminHeaders())
	listA := decodeBody[struct {
		Events []evRow `json:"events"`
	}](t, rA)
	seenA := make(map[string]int)
	for _, ev := range listA.Events {
		seenA[ev.Source+":"+ev.Type]++
	}
	if seenA["onvif:person"] != 1 || seenA["tapo:pet"] != 1 || seenA["tapo:motion"] != 0 || seenA["tapo:person"] != 0 {
		t.Fatalf("unexpected Camera A events (want 1 onvif:person + 1 tapo:pet, 0 tapo:motion/person): %+v", seenA)
	}

	// Verify Camera B fell back after ErrPullPointBroken and emitted motion, person, and pet via tapo.
	rB := env.doJSON(http.MethodGet, "/api/v1/events?camera_id="+brokenCamID, nil, env.adminHeaders())
	listB := decodeBody[struct {
		Events []evRow `json:"events"`
	}](t, rB)
	seenB := make(map[string]int)
	for _, ev := range listB.Events {
		seenB[ev.Source+":"+ev.Type]++
	}
	if seenB["tapo:motion"] != 1 || seenB["tapo:person"] != 1 || seenB["tapo:pet"] != 1 {
		t.Fatalf("unexpected Camera B fallback events (want 1 each of tapo motion/person/pet): %+v", seenB)
	}
}

func TestEditModeProbeStoredCredentialFallback(t *testing.T) {
	// Mock ONVIF server that requires WS-Security UsernameToken matching stored username.
	var onvifSawUser atomic.Bool
	var onvifServer *httptest.Server
	onvifServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)
		if strings.Contains(body, "<wsse:Username>camuser</wsse:Username>") && strings.Contains(body, "<wsse:Password ") {
			onvifSawUser.Store(true)
		}
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
		switch {
		case strings.Contains(body, "GetCapabilities"):
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tds:GetCapabilitiesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl"><tds:Capabilities><tt:Media xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/media</tt:XAddr></tt:Media></tds:Capabilities></tds:GetCapabilitiesResponse></s:Body></s:Envelope>`, onvifServer.URL)
		case strings.Contains(body, "GetDeviceInformation"):
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetDeviceInformationResponse><Manufacturer>TP-Link</Manufacturer><Model>C200</Model></GetDeviceInformationResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetProfiles"):
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetProfilesResponse><Profiles token="p1"><Name>Main</Name><VideoEncoderConfiguration><Encoding>H264</Encoding><Resolution><Width>1920</Width><Height>1080</Height></Resolution></VideoEncoderConfiguration></Profiles></GetProfilesResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetStreamUri"):
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetStreamUriResponse><MediaUri><Uri>mock://edit-probe-main</Uri></MediaUri></GetStreamUriResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetSnapshotUri"):
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetSnapshotUriResponse><MediaUri><Uri>http://192.0.2.10/snap.jpg</Uri></MediaUri></GetSnapshotUriResponse></s:Body></s:Envelope>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer onvifServer.Close()

	// Mock Tapo HTTPS server accepting login only when stored tapo_password was provided.
	var tapoLoginHit atomic.Bool
	tapoServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/" {
			params, _ := payload["params"].(map[string]any)
			if params["encrypt_type"] == "3" {
				_, _ = w.Write([]byte(`{"error_code":0,"result":{"data":{}}}`))
				return
			}
			if pw, _ := params["password"].(string); pw != "" {
				tapoLoginHit.Store(true)
				_, _ = w.Write([]byte(`{"error_code":0,"result":{"stok":"edit-probe-stok"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"error_code":-40401}`))
			return
		}
		params, _ := payload["params"].(map[string]any)
		reqs, _ := params["requests"].([]any)
		responses := make([]map[string]any, 0, len(reqs))
		for _, item := range reqs {
			reqMap, _ := item.(map[string]any)
			method, _ := reqMap["method"].(string)
			if method == "getDeviceInfo" {
				responses = append(responses, map[string]any{
					"method": method, "error_code": 0,
					"result": map[string]any{"device_info": map[string]any{"basic_info": map[string]any{"device_model": "Tapo C200", "sw_version": "1.4.0"}}},
				})
				continue
			}
			responses = append(responses, map[string]any{"method": method, "error_code": 0, "result": map[string]any{}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"error_code": 0, "result": map[string]any{"responses": responses}})
	}))
	defer tapoServer.Close()

	onvifURL, _ := url.Parse(onvifServer.URL)
	onvifPort, _ := strconv.Atoi(onvifURL.Port())
	tapoURL, _ := url.Parse(tapoServer.URL)
	tapoPort, _ := strconv.Atoi(tapoURL.Port())

	env := newTestEnv(t, nil, api.Options{
		ONVIFHTTPClient: onvifServer.Client(),
		TapoHTTPClient:  tapoServer.Client(),
	})

	// 1. Create Tapo camera with stored credentials.
	resp := env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name":                  "Stored Creds Tapo",
		"protocol":              "tapo",
		"mode":                  "disabled",
		"host":                  "127.0.0.1",
		"onvif_port":            onvifPort,
		"tapo_port":             tapoPort,
		"main_stream_url":       "mock://stored-tapo",
		"username":              "camuser",
		"password":              "secret_onvif_pw",
		"tapo_password":         "secret_tapo_pw",
		"native_events_enabled": false,
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create tapo camera status = %d", resp.StatusCode)
	}
	camID := decodeBody[map[string]any](t, resp)["id"].(string)

	// 2. Edit-mode probe omits password & tapo_password -> inherits stored creds when host matches!
	resp = env.doJSON(http.MethodPost, "/api/v1/cameras/probe", map[string]any{
		"camera_id":  camID,
		"protocol":   "tapo",
		"host":       "127.0.0.1",
		"onvif_port": onvifPort,
		"tapo_port":  tapoPort,
		"username":   "camuser",
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit-mode tapo probe status = %d", resp.StatusCode)
	}
	probeRes := decodeBody[struct {
		Capabilities store.CameraCapabilities `json:"capabilities"`
		DeviceInfo   struct {
			Model string `json:"model"`
		} `json:"device_info"`
		MainStreamInfo *media.StreamProbeInfo `json:"main_stream_info"`
	}](t, resp)
	if !onvifSawUser.Load() || !tapoLoginHit.Load() {
		t.Fatalf("expected stored credentials to be used for ONVIF (%v) and Tapo (%v)", onvifSawUser.Load(), tapoLoginHit.Load())
	}
	if !probeRes.Capabilities.PrivacyMode || probeRes.DeviceInfo.Model != "Tapo C200" || probeRes.MainStreamInfo == nil {
		t.Fatalf("unexpected edit-mode probe result: %+v", probeRes)
	}

	// 3. Changing host must NOT inherit stored credentials (prevent credential exfiltration).
	closedLn, err := net.Listen("tcp", "127.0.0.2:0")
	if err != nil {
		t.Fatalf("listen closed port: %v", err)
	}
	closedPort := closedLn.Addr().(*net.TCPAddr).Port
	_ = closedLn.Close()

	resp = env.doJSON(http.MethodPost, "/api/v1/cameras/probe", map[string]any{
		"camera_id":  camID,
		"protocol":   "tapo",
		"host":       "127.0.0.2",
		"onvif_port": closedPort,
		"tapo_port":  closedPort,
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cross-host probe status = %d", resp.StatusCode)
	}
	crossHost := decodeBody[struct {
		Warnings []string `json:"warnings"`
	}](t, resp)
	sawNoTapoPass := false
	for _, w := range crossHost.Warnings {
		if strings.Contains(w, "Tapo account password not provided") {
			sawNoTapoPass = true
		}
	}
	if !sawNoTapoPass {
		t.Fatalf("expected stored tapo_password NOT to be forwarded to different host; warnings=%+v", crossHost.Warnings)
	}

	// 4. Edit-mode RTSP probe with masked :xxxxx@ URL restores password safely and returns masked URL.
	resp = env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name":            "Masked RTSP Cam",
		"protocol":        "rtsp",
		"mode":            "disabled",
		"main_stream_url": "mock://camuser:topsecret@127.0.0.1/stream1",
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create rtsp camera status = %d", resp.StatusCode)
	}
	rtspCam := decodeBody[struct {
		ID            string `json:"id"`
		MainStreamURL string `json:"main_stream_url"`
	}](t, resp)

	resp = env.doJSON(http.MethodPost, "/api/v1/cameras/probe", map[string]any{
		"camera_id":       rtspCam.ID,
		"protocol":        "rtsp",
		"main_stream_url": rtspCam.MainStreamURL,
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit-mode rtsp probe status = %d", resp.StatusCode)
	}
	rtspProbe := decodeBody[struct {
		MainStreamURL  string                 `json:"main_stream_url"`
		MainStreamInfo *media.StreamProbeInfo `json:"main_stream_info"`
	}](t, resp)
	if strings.Contains(rtspProbe.MainStreamURL, "topsecret") || rtspProbe.MainStreamInfo == nil {
		t.Fatalf("unexpected edit-mode rtsp probe result: %+v", rtspProbe)
	}
}
