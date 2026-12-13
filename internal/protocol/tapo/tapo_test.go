package tapo

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ghoti-cat/owl/internal/cryptoutil"
)

func TestNewClientValidation(t *testing.T) {
	t.Parallel()

	if _, err := NewClient(ClientConfig{}); err == nil {
		t.Fatal("expected error for empty Host")
	}

	c, err := NewClient(ClientConfig{Host: "127.0.0.1", CloudPassword: "cloud-secret"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if c.baseURL != "https://127.0.0.1:443" {
		t.Fatalf("baseURL = %q, want https://127.0.0.1:443", c.baseURL)
	}
	if c.username != "admin" {
		t.Fatalf("username = %q, want admin", c.username)
	}
	if c.password != "cloud-secret" {
		t.Fatalf("password = %q, want cloud-secret", c.password)
	}
	tr, ok := c.httpClient.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("expected *http.Transport, got %T", c.httpClient.Transport)
	}
	if tr.TLSHandshakeTimeout != 10*time.Second || tr.IdleConnTimeout != 60*time.Second || tr.MaxIdleConns != 32 || tr.MaxIdleConnsPerHost != 4 {
		t.Fatalf("unexpected transport defaults: %+v", tr)
	}
	if tr.TLSClientConfig == nil || !tr.TLSClientConfig.InsecureSkipVerify || tr.TLSClientConfig.MinVersion != tls.VersionTLS12 {
		t.Fatalf("unexpected TLSClientConfig: %+v", tr.TLSClientConfig)
	}
}

func TestCryptoRoundTripAndPadding(t *testing.T) {
	t.Parallel()

	lsk, ivb := deriveSessionKeys("AABBCCDD", "11223344", cryptoutil.SHA256UpperHex("AABBCCDD"+cryptoutil.SHA256UpperHex("pw")+"11223344"))
	if len(lsk) != 16 || len(ivb) != 16 {
		t.Fatalf("unexpected key/iv sizes: %d/%d", len(lsk), len(ivb))
	}

	samples := []string{
		"",
		"a",
		"0123456789abcdef", // exact 16-byte block
		`{"method":"multipleRequest","params":{"requests":[]}}`,
	}
	for _, plain := range samples {
		enc, err := encryptAES128CBC([]byte(plain), lsk, ivb)
		if err != nil {
			t.Fatalf("encrypt(%q): %v", plain, err)
		}
		dec, err := decryptAES128CBC(enc, lsk, ivb)
		if err != nil {
			t.Fatalf("decrypt(%q): %v", plain, err)
		}
		if string(dec) != plain {
			t.Fatalf("roundtrip mismatch: got %q, want %q", string(dec), plain)
		}
	}

	if _, err := pkcs7Unpad([]byte{1, 2, 3}, 16); err == nil {
		t.Fatal("expected error for non-block-aligned input")
	}
	if _, err := pkcs7Unpad(make([]byte, 16), 16); err == nil {
		t.Fatal("expected error for zero padding byte")
	}
}

type mockTapoCamera struct {
	mu                 sync.Mutex
	password           string
	useMD5Hash         bool
	legacyOnly         bool
	thirdPartyDisabled bool
	noPresets          bool
	nonce              string
	cnonce             string
	stok               string
	lsk                []byte
	ivb                []byte
	passwordHash       string
	expectedSeq        int
	loginCount         int

	expireNextCode int
	expireNextHTTP int

	privacyOn   bool
	ledOn       bool
	nightVision string
	presets     []Preset
	lastMove    [2]int
	lastStep    int
	calibrated  bool
	rebooted    bool

	clockUnix        int64
	clockAsString    bool
	noRecordings     bool
	detectionList    []map[string]any
	customSubHandler func(method string, params json.RawMessage) (map[string]any, bool)
}

func newMockTapoCamera(password string) *mockTapoCamera {
	return &mockTapoCamera{
		password:    password,
		ledOn:       true,
		nightVision: "auto",
		presets:     []Preset{{ID: "1", Name: "Front"}},
	}
}

func (m *mockTapoCamera) handler(t *testing.T) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")

		if r.URL.Path == "/" {
			m.handleLogin(t, w, body)
			return
		}
		m.handleDS(t, w, r, body)
	})
}

func (m *mockTapoCamera) handleLogin(t *testing.T, w http.ResponseWriter, body []byte) {
	t.Helper()

	var req struct {
		Method string `json:"method"`
		Params struct {
			Cnonce       string `json:"cnonce"`
			EncryptType  string `json:"encrypt_type"`
			DigestPasswd string `json:"digest_passwd"`
			Hashed       bool   `json:"hashed"`
			Password     string `json:"password"`
			Username     string `json:"username"`
		} `json:"params"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.thirdPartyDisabled {
		_ = json.NewEncoder(w).Encode(map[string]any{"error_code": errCodeThirdPartyDisabled})
		return
	}

	if m.legacyOnly {
		if req.Params.EncryptType == "3" {
			// Signal older firmware without nonce.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error_code": -40401,
				"result":     map[string]any{},
			})
			return
		}
		if req.Params.Hashed && req.Params.Password == cryptoutil.MD5UpperHex(m.password) {
			m.loginCount++
			m.stok = "LEGACYSTOK" + strconv.Itoa(m.loginCount)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error_code": 0,
				"result":     map[string]any{"stok": m.stok},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"error_code": -40401})
		return
	}

	pwHash := cryptoutil.SHA256UpperHex(m.password)
	if m.useMD5Hash {
		pwHash = cryptoutil.MD5UpperHex(m.password)
	}

	// Challenge step.
	if req.Params.DigestPasswd == "" {
		m.cnonce = req.Params.Cnonce
		m.nonce = "DEADBEEF" + strconv.Itoa(m.loginCount+1)
		hashedKey := cryptoutil.SHA256UpperHex(m.cnonce + pwHash + m.nonce)
		confirm := hashedKey + m.nonce + m.cnonce
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error_code": -40413,
			"result": map[string]any{
				"data": map[string]any{
					"nonce":          m.nonce,
					"device_confirm": confirm,
					"encrypt_type":   []string{"3"},
				},
			},
		})
		return
	}

	// Step 2 digest verification.
	wantDigest := computeDigestPassword(pwHash, m.cnonce, m.nonce)
	if req.Params.DigestPasswd != wantDigest {
		_ = json.NewEncoder(w).Encode(map[string]any{"error_code": -40401})
		return
	}

	m.loginCount++
	m.stok = "STOK" + strconv.Itoa(m.loginCount)
	m.passwordHash = pwHash
	hashedKey := cryptoutil.SHA256UpperHex(m.cnonce + pwHash + m.nonce)
	m.lsk, m.ivb = deriveSessionKeys(m.cnonce, m.nonce, hashedKey)
	m.expectedSeq = 100 * m.loginCount

	_ = json.NewEncoder(w).Encode(map[string]any{
		"error_code": 0,
		"result": map[string]any{
			"stok":      m.stok,
			"start_seq": m.expectedSeq,
		},
	})
}

func (m *mockTapoCamera) handleDS(t *testing.T, w http.ResponseWriter, r *http.Request, body []byte) {
	t.Helper()

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.thirdPartyDisabled {
		_ = json.NewEncoder(w).Encode(map[string]any{"error_code": errCodeThirdPartyDisabled})
		return
	}

	if m.expireNextHTTP != 0 {
		code := m.expireNextHTTP
		m.expireNextHTTP = 0
		w.WriteHeader(code)
		return
	}
	if m.expireNextCode != 0 {
		code := m.expireNextCode
		m.expireNextCode = 0
		_ = json.NewEncoder(w).Encode(map[string]any{"error_code": code})
		return
	}

	wantPath := "/stok=" + m.stok + "/ds"
	if r.URL.Path != wantPath {
		_ = json.NewEncoder(w).Encode(map[string]any{"error_code": errCodeSessionExpired})
		return
	}

	innerBytes := body
	if !m.legacyOnly {
		seqStr := r.Header.Get("Seq")
		seq, err := strconv.Atoi(seqStr)
		if err != nil || seq != m.expectedSeq {
			t.Errorf("Seq header = %q, want %d", seqStr, m.expectedSeq)
			_ = json.NewEncoder(w).Encode(map[string]any{"error_code": errCodeInvalidNonce})
			return
		}
		wantTag := computeTapoTag(m.passwordHash, m.cnonce, string(body), seq)
		if gotTag := r.Header.Get("Tapo_tag"); gotTag != wantTag {
			t.Errorf("Tapo_tag mismatch: got %q, want %q", gotTag, wantTag)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		m.expectedSeq++

		var outer securePassthroughRequest
		if err := json.Unmarshal(body, &outer); err != nil || outer.Method != "securePassthrough" {
			t.Errorf("invalid securePassthrough envelope: %s", string(body))
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		innerBytes, err = decryptAES128CBC(outer.Params.Request, m.lsk, m.ivb)
		if err != nil {
			t.Errorf("decrypt request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	}

	var multi struct {
		Method string `json:"method"`
		Params struct {
			Requests []struct {
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			} `json:"requests"`
		} `json:"params"`
	}
	if err := json.Unmarshal(innerBytes, &multi); err != nil {
		t.Errorf("unmarshal multipleRequest: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	responses := make([]map[string]any, 0, len(multi.Params.Requests))
	for _, req := range multi.Params.Requests {
		responses = append(responses, m.dispatchSubRequest(req.Method, req.Params))
	}

	innerResp, _ := json.Marshal(map[string]any{
		"error_code": 0,
		"result":     map[string]any{"responses": responses},
	})

	if m.legacyOnly {
		_, _ = w.Write(innerResp)
		return
	}

	encResp, err := encryptAES128CBC(innerResp, m.lsk, m.ivb)
	if err != nil {
		t.Errorf("encrypt response: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error_code": 0,
		"result":     map[string]any{"response": encResp},
	})
}

func (m *mockTapoCamera) dispatchSubRequest(method string, params json.RawMessage) map[string]any {
	switch method {
	case "getDeviceInfo":
		return map[string]any{
			"method":     method,
			"error_code": 0,
			"result": map[string]any{
				"device_info": map[string]any{
					"basic_info": map[string]any{
						"device_model": "C210",
						"device_alias": "Living Room",
						"dev_id":       "DEV-1234",
						"mac":          "00-11-22-33-44-55",
						"sw_version":   "1.3.10 Build 20260101",
						"hw_version":   "2.0",
					},
				},
			},
		}

	case "getLensMaskConfig":
		return map[string]any{
			"method":     method,
			"error_code": 0,
			"result": map[string]any{
				"lens_mask": map[string]any{
					"lens_mask_info": map[string]any{"enabled": onOff(m.privacyOn)},
				},
			},
		}

	case "getLedStatus":
		return map[string]any{
			"method":     method,
			"error_code": 0,
			"result": map[string]any{
				"led": map[string]any{
					"config": map[string]any{"enabled": onOff(m.ledOn)},
				},
			},
		}

	case "getDayNightModeConfig":
		return map[string]any{
			"method":     method,
			"error_code": 0,
			"result": map[string]any{
				"image": map[string]any{
					"common": map[string]any{"inf_type": m.nightVision},
				},
			},
		}

	case "setLensMaskConfig":
		var p struct {
			LensMask struct {
				Info struct {
					Enabled string `json:"enabled"`
				} `json:"lens_mask_info"`
			} `json:"lens_mask"`
		}
		_ = json.Unmarshal(params, &p)
		m.privacyOn = p.LensMask.Info.Enabled == "on"
		return map[string]any{"method": method, "error_code": 0, "result": map[string]any{}}

	case "setLedStatus":
		var p struct {
			LED struct {
				Config struct {
					Enabled string `json:"enabled"`
				} `json:"config"`
			} `json:"led"`
		}
		_ = json.Unmarshal(params, &p)
		m.ledOn = p.LED.Config.Enabled == "on"
		return map[string]any{"method": method, "error_code": 0, "result": map[string]any{}}

	case "setDayNightModeConfig":
		var p struct {
			Image struct {
				Common struct {
					InfType string `json:"inf_type"`
				} `json:"common"`
			} `json:"image"`
		}
		_ = json.Unmarshal(params, &p)
		m.nightVision = p.Image.Common.InfType
		return map[string]any{"method": method, "error_code": 0, "result": map[string]any{}}

	case "getPresetConfig":
		if m.noPresets {
			return map[string]any{"method": method, "error_code": errCodeUnsupported, "result": map[string]any{}}
		}
		ids := make([]string, len(m.presets))
		names := make([]string, len(m.presets))
		for i, p := range m.presets {
			ids[i] = p.ID
			names[i] = p.Name
		}
		return map[string]any{
			"method":     method,
			"error_code": 0,
			"result": map[string]any{
				"preset": map[string]any{
					"preset": map[string]any{"id": ids, "name": names},
				},
			},
		}

	case "do":
		var raw map[string]json.RawMessage
		_ = json.Unmarshal(params, &raw)
		if motorRaw, ok := raw["motor"]; ok {
			m.handleMotorDo(motorRaw)
		}
		if presetRaw, ok := raw["preset"]; ok {
			m.handlePresetDo(presetRaw)
		}
		if _, ok := raw["system"]; ok {
			m.rebooted = true
		}
		return map[string]any{"method": method, "error_code": 0, "result": map[string]any{}}

	case "getClockStatus":
		var sec any = m.clockUnix
		if m.clockAsString {
			sec = strconv.FormatInt(m.clockUnix, 10)
		}
		return map[string]any{
			"method":     method,
			"error_code": 0,
			"result": map[string]any{
				"system": map[string]any{
					"clock_status": map[string]any{
						"seconds_from_1970": sec,
					},
				},
			},
		}

	case "searchDetectionList":
		if m.noRecordings {
			return map[string]any{"method": method, "error_code": errCodeNoRecordings, "result": map[string]any{}}
		}
		return map[string]any{
			"method":     method,
			"error_code": 0,
			"result": map[string]any{
				"playback": map[string]any{
					"snapshot_enable":       true,
					"search_detection_list": m.detectionList,
					"total_num":             len(m.detectionList),
				},
			},
		}

	default:
		if m.customSubHandler != nil {
			if resp, ok := m.customSubHandler(method, params); ok {
				return resp
			}
		}
		return map[string]any{"method": method, "error_code": -40101, "result": map[string]any{}}
	}
}

func (m *mockTapoCamera) handleMotorDo(raw json.RawMessage) {
	var p struct {
		Move *struct {
			X string `json:"x_coord"`
			Y string `json:"y_coord"`
		} `json:"move"`
		MoveStep *struct {
			Direction string `json:"direction"`
		} `json:"movestep"`
		ManualCali *string `json:"manual_cali"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.Move != nil {
		x, _ := strconv.Atoi(p.Move.X)
		y, _ := strconv.Atoi(p.Move.Y)
		m.lastMove = [2]int{x, y}
	}
	if p.MoveStep != nil {
		m.lastStep, _ = strconv.Atoi(p.MoveStep.Direction)
	}
	if p.ManualCali != nil {
		m.calibrated = true
	}
}

func (m *mockTapoCamera) handlePresetDo(raw json.RawMessage) {
	var p struct {
		SetPreset *struct {
			Name    string `json:"name"`
			SavePTZ string `json:"save_ptz"`
		} `json:"set_preset"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.SetPreset != nil && p.SetPreset.SavePTZ == "1" {
		m.presets = append(m.presets, Preset{
			ID:   strconv.Itoa(len(m.presets) + 1),
			Name: p.SetPreset.Name,
		})
	}
}

func clientForTLSServer(t *testing.T, srv *httptest.Server, password string) *Client {
	t.Helper()
	host, portStr, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("SplitHostPort: %v", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("Atoi port: %v", err)
	}
	c, err := NewClient(ClientConfig{
		Host:       host,
		Port:       port,
		Password:   password,
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return c
}

func TestEncryptedSessionAllControlsAndRelogin(t *testing.T) {
	t.Parallel()

	cam := newMockTapoCamera("tapo-test-password")
	srv := httptest.NewTLSServer(cam.handler(t))
	defer srv.Close()

	client := clientForTLSServer(t, srv, "tapo-test-password")
	ctx := context.Background()

	info, err := client.GetDeviceInfo(ctx)
	if err != nil {
		t.Fatalf("GetDeviceInfo: %v", err)
	}
	if info.Model != "C210" || info.Alias != "Living Room" || info.DeviceID != "DEV-1234" || info.MAC != "00-11-22-33-44-55" {
		t.Fatalf("unexpected DeviceInfo: %+v", info)
	}

	// Verify initial status.
	status, err := client.GetStatus(ctx)
	if err != nil {
		t.Fatalf("GetStatus: %v", err)
	}
	if status.PrivacyEnabled || !status.LEDEnabled || status.NightVisionMode != "auto" {
		t.Fatalf("unexpected initial status: %+v", status)
	}

	// Mutate privacy, LED, and night vision.
	if err := client.SetPrivacyMode(ctx, true); err != nil {
		t.Fatalf("SetPrivacyMode: %v", err)
	}
	if err := client.SetLED(ctx, false); err != nil {
		t.Fatalf("SetLED: %v", err)
	}
	if err := client.SetNightVision(ctx, "on"); err != nil {
		t.Fatalf("SetNightVision: %v", err)
	}
	if err := client.SetNightVision(ctx, "invalid"); err == nil {
		t.Fatal("expected error for invalid night vision mode")
	}

	status, err = client.GetStatus(ctx)
	if err != nil {
		t.Fatalf("GetStatus after mutations: %v", err)
	}
	if !status.PrivacyEnabled || status.LEDEnabled || status.NightVisionMode != "on" {
		t.Fatalf("unexpected mutated status: %+v", status)
	}

	// Motor controls & presets.
	if err := client.MoveMotor(ctx, 15, -10); err != nil {
		t.Fatalf("MoveMotor: %v", err)
	}
	if err := client.MoveStep(ctx, 90); err != nil {
		t.Fatalf("MoveStep: %v", err)
	}
	if err := client.MoveStep(ctx, 400); err == nil {
		t.Fatal("expected error for out-of-range MoveStep")
	}
	if err := client.CalibrateMotor(ctx); err != nil {
		t.Fatalf("CalibrateMotor: %v", err)
	}
	if err := client.SetPreset(ctx, "Balcony"); err != nil {
		t.Fatalf("SetPreset: %v", err)
	}
	presets, err := client.GetPresets(ctx)
	if err != nil {
		t.Fatalf("GetPresets: %v", err)
	}
	if len(presets) != 2 || presets[1].Name != "Balcony" {
		t.Fatalf("unexpected presets: %+v", presets)
	}
	if err := client.GotoPreset(ctx, "2"); err != nil {
		t.Fatalf("GotoPreset: %v", err)
	}
	if err := client.Reboot(ctx); err != nil {
		t.Fatalf("Reboot: %v", err)
	}

	cam.mu.Lock()
	if cam.lastMove != [2]int{15, -10} || cam.lastStep != 90 || !cam.calibrated || !cam.rebooted {
		cam.mu.Unlock()
		t.Fatalf("camera state mismatch: move=%v step=%d cali=%v reboot=%v", cam.lastMove, cam.lastStep, cam.calibrated, cam.rebooted)
	}
	// Force session expiration via Tapo -40401 error code.
	cam.expireNextCode = errCodeSessionExpired
	loginsBefore := cam.loginCount
	cam.mu.Unlock()

	if _, err := client.GetDeviceInfo(ctx); err != nil {
		t.Fatalf("GetDeviceInfo after -40401 reauth: %v", err)
	}
	cam.mu.Lock()
	if cam.loginCount != loginsBefore+1 {
		cam.mu.Unlock()
		t.Fatalf("expected relogin after -40401, loginCount=%d want %d", cam.loginCount, loginsBefore+1)
	}
	// Force session expiration via HTTP 401.
	cam.expireNextHTTP = http.StatusUnauthorized
	loginsBefore = cam.loginCount
	cam.mu.Unlock()

	if _, err := client.GetDeviceInfo(ctx); err != nil {
		t.Fatalf("GetDeviceInfo after HTTP 401 reauth: %v", err)
	}
	cam.mu.Lock()
	if cam.loginCount != loginsBefore+1 {
		cam.mu.Unlock()
		t.Fatalf("expected relogin after HTTP 401, loginCount=%d want %d", cam.loginCount, loginsBefore+1)
	}
	cam.mu.Unlock()
}

func TestEncryptedMD5FallbackAndWrongPassword(t *testing.T) {
	t.Parallel()

	cam := newMockTapoCamera("correct-pw")
	cam.useMD5Hash = true
	srv := httptest.NewTLSServer(cam.handler(t))
	defer srv.Close()

	client := clientForTLSServer(t, srv, "correct-pw")
	if _, err := client.GetDeviceInfo(context.Background()); err != nil {
		t.Fatalf("MD5-backed Auth V3 GetDeviceInfo failed: %v", err)
	}

	badClient := clientForTLSServer(t, srv, "wrong-pw")
	if _, err := badClient.GetDeviceInfo(context.Background()); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("expected ErrAuthFailed for wrong password, got %v", err)
	}
}

func TestLegacyStokFallback(t *testing.T) {
	t.Parallel()

	cam := newMockTapoCamera("legacy-pw")
	cam.legacyOnly = true
	srv := httptest.NewTLSServer(cam.handler(t))
	defer srv.Close()

	client := clientForTLSServer(t, srv, "legacy-pw")
	ctx := context.Background()

	info, err := client.GetDeviceInfo(ctx)
	if err != nil {
		t.Fatalf("legacy GetDeviceInfo: %v", err)
	}
	if info.Model != "C210" {
		t.Fatalf("unexpected model: %q", info.Model)
	}
	if err := client.SetPrivacyMode(ctx, true); err != nil {
		t.Fatalf("legacy SetPrivacyMode: %v", err)
	}
	status, err := client.GetStatus(ctx)
	if err != nil {
		t.Fatalf("legacy GetStatus: %v", err)
	}
	if !status.PrivacyEnabled {
		t.Fatal("expected PrivacyEnabled=true on legacy camera")
	}
}

func TestConcurrentSequenceOrdering(t *testing.T) {
	t.Parallel()

	cam := newMockTapoCamera("race-pw")
	srv := httptest.NewTLSServer(cam.handler(t))
	defer srv.Close()

	client := clientForTLSServer(t, srv, "race-pw")

	var wg sync.WaitGroup
	var errCount atomic.Int32
	for range 8 {
		wg.Go(func() {
			if _, err := client.GetDeviceInfo(context.Background()); err != nil {
				errCount.Add(1)
			}
		})
	}
	wg.Wait()

	if errCount.Load() != 0 {
		t.Fatalf("concurrent requests failed: %d errors", errCount.Load())
	}
}

func TestThirdPartyDisabledAndUnsupportedErrors(t *testing.T) {
	t.Parallel()

	t.Run("third-party compatibility disabled -40211", func(t *testing.T) {
		t.Parallel()
		cam := newMockTapoCamera("test-pw")
		cam.thirdPartyDisabled = true
		srv := httptest.NewTLSServer(cam.handler(t))
		defer srv.Close()

		client := clientForTLSServer(t, srv, "test-pw")
		_, err := client.GetDeviceInfo(context.Background())
		if !errors.Is(err, ErrThirdPartyDisabled) {
			t.Fatalf("expected ErrThirdPartyDisabled, got %v", err)
		}
	})

	t.Run("unsupported command -40101 on fixed camera", func(t *testing.T) {
		t.Parallel()
		cam := newMockTapoCamera("test-pw")
		cam.noPresets = true
		srv := httptest.NewTLSServer(cam.handler(t))
		defer srv.Close()

		client := clientForTLSServer(t, srv, "test-pw")
		_, err := client.GetPresets(context.Background())
		if !errors.Is(err, ErrUnsupported) {
			t.Fatalf("expected ErrUnsupported, got %v", err)
		}
	})
}

func TestSmartDetectionCapabilitiesAndClock(t *testing.T) {
	t.Parallel()

	cam := newMockTapoCamera("smart-pw")
	cam.clockUnix = 1770000123
	cam.clockAsString = true
	cam.customSubHandler = func(method string, _ json.RawMessage) (map[string]any, bool) {
		switch method {
		case "getDetectionConfig":
			return map[string]any{
				"method":     method,
				"error_code": 0,
				"result": map[string]any{
					"motion_detection": map[string]any{"motion_det": map[string]any{"enabled": "on"}},
				},
			}, true
		case "getPersonDetectionConfig":
			return map[string]any{
				"method":     method,
				"error_code": 0,
				"result": map[string]any{
					"people_detection": map[string]any{"detection": map[string]any{"enabled": "on"}},
				},
			}, true
		case "getPetDetectionConfig":
			return map[string]any{
				"method":     method,
				"error_code": 0,
				"result": map[string]any{
					"pet_detection": map[string]any{"detection": map[string]any{"enabled": "on"}},
				},
			}, true
		case "getVehicleDetectionConfig":
			return map[string]any{
				"method":     method,
				"error_code": 0,
				"result": map[string]any{
					"vehicle_detection": map[string]any{"detection": map[string]any{"enabled": "off"}},
				},
			}, true
		case "getMeowDetectionConfig":
			return map[string]any{
				"method":     method,
				"error_code": 0,
				"result": map[string]any{
					"meow_detection": map[string]any{"detection": map[string]any{"enabled": "on"}},
				},
			}, true
		case "getSoundDetectionConfig":
			// Simulate firmware returning -40210 for an unsupported smart sub-request.
			return map[string]any{"method": method, "error_code": errCodeMethodUnsupported, "result": map[string]any{}}, true
		case "getBarkDetectionConfig":
			// Simulate firmware returning -40101 for another unsupported sub-request.
			return map[string]any{"method": method, "error_code": errCodeUnsupported, "result": map[string]any{}}, true
		case "getGlassDetectionConfig":
			return map[string]any{
				"method":     method,
				"error_code": 0,
				"result": map[string]any{
					"glass_detection": map[string]any{"detection": map[string]any{"enabled": "off"}},
				},
			}, true
		case "getLinecrossingDetectionConfig":
			return map[string]any{
				"method":     method,
				"error_code": 0,
				"result": map[string]any{
					"linecrossing_detection": map[string]any{"detection": map[string]any{"enabled": "on"}},
				},
			}, true
		case "getSdCardStatus":
			return map[string]any{
				"method":     method,
				"error_code": 0,
				"result": map[string]any{
					"harddisk_manage": map[string]any{
						"hd_info": []map[string]any{
							{
								"hd_info_1": map[string]any{
									"status":            "normal",
									"detect_status":     "normal",
									"record_start_time": 1769990000,
								},
							},
						},
					},
				},
			}, true
		default:
			return nil, false
		}
	}

	srv := httptest.NewTLSServer(cam.handler(t))
	defer srv.Close()

	client := clientForTLSServer(t, srv, "smart-pw")
	ctx := context.Background()

	caps, err := client.GetSmartDetectionCapabilities(ctx)
	if err != nil {
		t.Fatalf("GetSmartDetectionCapabilities: %v", err)
	}
	want := SmartDetectionCapabilities{
		Motion:      true,
		Person:      true,
		Pet:         true,
		Vehicle:     false,
		BabyCry:     false,
		Bark:        false,
		Meow:        true,
		GlassBreak:  false,
		LineCross:   true,
		SDCardReady: true,
	}
	if caps != want {
		t.Fatalf("caps = %+v, want %+v", caps, want)
	}

	clk, err := client.GetClockTime(ctx)
	if err != nil {
		t.Fatalf("GetClockTime: %v", err)
	}
	if clk.Unix() != 1770000123 {
		t.Fatalf("clock = %d, want 1770000123", clk.Unix())
	}
}

func TestSearchDetectionListBitmaskAndEmptySD(t *testing.T) {
	t.Parallel()

	cam := newMockTapoCamera("detect-pw")
	cam.detectionList = []map[string]any{
		{
			"start_time": 1770000100,
			"end_time":   1770000115,
			"alarm_type": 2,
			"events_1":   2, // motion only
		},
		{
			"start_time": 1770000200,
			"end_time":   1770000220,
			"alarm_type": 6,
			"events_1":   34, // person (1<<5=32) + motion (1<<1=2)
		},
		{
			"start_time": 1770000300,
			"end_time":   1770000310,
			"alarm_type": 9,
			"events_1":   258, // pet (1<<8=256) + motion (1<<1=2)
		},
		{
			"start_time": 1770000400,
			"end_time":   1770000412,
			"alarm_type": 12,
			"events_1":   2050, // meow (1<<11=2048) + motion (2)
		},
		{
			"start_time": 1770000500,
			"end_time":   1770000525,
			"alarm_type": 8,
			"events_1":   140, // vehicle (1<<7=128) + line_cross (1<<3=8) + tamper (1<<2=4)
		},
	}

	srv := httptest.NewTLSServer(cam.handler(t))
	defer srv.Close()

	client := clientForTLSServer(t, srv, "detect-pw")
	ctx := context.Background()

	records, err := client.SearchDetectionList(ctx, 1770000000, 1770001000)
	if err != nil {
		t.Fatalf("SearchDetectionList: %v", err)
	}
	if len(records) != 5 {
		t.Fatalf("got %d records, want 5", len(records))
	}

	type wantRec struct {
		primary string
		labels  []string
		start   int64
		end     int64
	}
	wants := []wantRec{
		{primary: "motion", labels: []string{"motion"}, start: 1770000100, end: 1770000115},
		{primary: "person", labels: []string{"person", "motion"}, start: 1770000200, end: 1770000220},
		{primary: "pet", labels: []string{"pet", "motion"}, start: 1770000300, end: 1770000310},
		{primary: "meow", labels: []string{"meow", "motion"}, start: 1770000400, end: 1770000412},
		{primary: "vehicle", labels: []string{"vehicle", "line_cross", "tamper"}, start: 1770000500, end: 1770000525},
	}
	for i, w := range wants {
		got := records[i]
		if got.PrimaryKind != w.primary || !slices.Equal(got.Labels, w.labels) || got.StartTime.Unix() != w.start || got.EndTime.Unix() != w.end {
			t.Fatalf("record[%d] = %+v, want primary=%q labels=%v start=%d end=%d", i, got, w.primary, w.labels, w.start, w.end)
		}
	}

	// Verify -71105 (no recordings in window / empty SD) returns empty slice cleanly.
	cam.mu.Lock()
	cam.noRecordings = true
	cam.mu.Unlock()

	empty, err := client.SearchDetectionList(ctx, 1760000000, 1760000100)
	if err != nil {
		t.Fatalf("SearchDetectionList (-71105): unexpected error %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty slice for -71105, got %#v", empty)
	}
}
