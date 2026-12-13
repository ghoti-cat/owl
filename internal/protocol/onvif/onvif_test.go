package onvif

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/icholy/digest"
)

func TestNewClientDefaults(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		cfg      ClientConfig
		wantURL  string
		wantFail bool
	}{
		{
			name:    "default port 80",
			cfg:     ClientConfig{Host: "127.0.0.1"},
			wantURL: "http://127.0.0.1:80/onvif/device_service",
		},
		{
			name:    "custom port 2020",
			cfg:     ClientConfig{Host: "127.0.0.1", Port: 2020},
			wantURL: "http://127.0.0.1:2020/onvif/device_service",
		},
		{
			name:    "explicit endpoint overrides host and port",
			cfg:     ClientConfig{Host: "127.0.0.1", Port: 2020, Endpoint: "http://127.0.0.1:9999/custom"},
			wantURL: "http://127.0.0.1:9999/custom",
		},
		{
			name:     "missing host and endpoint",
			cfg:      ClientConfig{},
			wantFail: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, err := NewClient(tc.cfg)
			if tc.wantFail {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if c.Endpoint() != tc.wantURL {
				t.Fatalf("endpoint = %q, want %q", c.Endpoint(), tc.wantURL)
			}
		})
	}
}

func TestDiscoverAtUDP(t *testing.T) {
	t.Parallel()

	responder, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	defer func() { _ = responder.Close() }()

	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 8192)
		_ = responder.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, peer, readErr := responder.ReadFromUDP(buf)
		if readErr != nil {
			return
		}
		if !strings.Contains(string(buf[:n]), "NetworkVideoTransmitter") {
			return
		}

		// Reply 1: two devices, one with percent-encoded name.
		reply1 := `<?xml version="1.0" encoding="UTF-8"?>
<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery">
  <s:Body>
    <d:ProbeMatches>
      <d:ProbeMatch>
        <d:Types>dn:NetworkVideoTransmitter tds:Device</d:Types>
        <d:Scopes>onvif://www.onvif.org/type/video_encoder onvif://www.onvif.org/name/Front%20Door</d:Scopes>
        <d:XAddrs>http://127.0.0.1:2020/onvif/device_service</d:XAddrs>
      </d:ProbeMatch>
      <d:ProbeMatch>
        <d:Types>dn:NetworkVideoTransmitter</d:Types>
        <d:Scopes>onvif://www.onvif.org/hardware/Model-X</d:Scopes>
        <d:XAddrs>http://127.0.0.1/onvif/device_service</d:XAddrs>
      </d:ProbeMatch>
    </d:ProbeMatches>
  </s:Body>
</s:Envelope>`
		_, _ = responder.WriteToUDP([]byte(reply1), peer)

		// Reply 2: duplicate XAddr should be deduplicated.
		reply2 := `<?xml version="1.0" encoding="UTF-8"?>
<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery">
  <s:Body>
    <d:ProbeMatches>
      <d:ProbeMatch>
        <d:Types>dn:NetworkVideoTransmitter</d:Types>
        <d:Scopes>onvif://www.onvif.org/name/Duplicate</d:Scopes>
        <d:XAddrs>http://127.0.0.1:2020/onvif/device_service</d:XAddrs>
      </d:ProbeMatch>
    </d:ProbeMatches>
  </s:Body>
</s:Envelope>`
		_, _ = responder.WriteToUDP([]byte(reply2), peer)
	}()

	devices, err := DiscoverAt(context.Background(), responder.LocalAddr().String(), 250*time.Millisecond)
	if err != nil {
		t.Fatalf("DiscoverAt error: %v", err)
	}
	<-done

	if len(devices) != 2 {
		t.Fatalf("got %d devices, want 2: %+v", len(devices), devices)
	}

	if devices[0].Endpoint != "http://127.0.0.1/onvif/device_service" || devices[0].Port != 80 || devices[0].Name != "Model-X" {
		t.Fatalf("unexpected device[0]: %+v", devices[0])
	}
	if devices[1].Endpoint != "http://127.0.0.1:2020/onvif/device_service" || devices[1].Port != 2020 || devices[1].Name != "Front Door" {
		t.Fatalf("unexpected device[1]: %+v", devices[1])
	}
}

type wsSecurityEnvelope struct {
	Header struct {
		Security struct {
			UsernameToken struct {
				Username string `xml:"Username"`
				Password string `xml:"Password"`
				Nonce    string `xml:"Nonce"`
				Created  string `xml:"Created"`
			} `xml:"UsernameToken"`
		} `xml:"Security"`
	} `xml:"Header"`
}

func verifyWSSecurityToken(body []byte, wantUser, wantPass string) error {
	var env wsSecurityEnvelope
	if err := xml.Unmarshal(body, &env); err != nil {
		return fmt.Errorf("unmarshal wsse header: %w", err)
	}
	tok := env.Header.Security.UsernameToken
	if tok.Username != wantUser {
		return fmt.Errorf("username = %q, want %q", tok.Username, wantUser)
	}
	rawNonce, err := base64.StdEncoding.DecodeString(tok.Nonce)
	if err != nil {
		return fmt.Errorf("decode nonce: %w", err)
	}
	h := sha1.New()
	_, _ = h.Write(rawNonce)
	_, _ = io.WriteString(h, tok.Created)
	_, _ = io.WriteString(h, wantPass)
	wantDigest := base64.StdEncoding.EncodeToString(h.Sum(nil))
	if tok.Password != wantDigest {
		return fmt.Errorf("password digest mismatch: got %q, want %q", tok.Password, wantDigest)
	}
	return nil
}

func verifyDigestAuthorization(headerVal, method, uri, user, pass, realm, nonce, alg string) bool {
	creds, err := digest.ParseCredentials(headerVal)
	if err != nil {
		return false
	}
	if creds.Username != user || creds.Realm != realm || creds.Nonce != nonce || creds.URI != uri {
		return false
	}

	hashHex := func(s string) string {
		if strings.EqualFold(alg, "SHA-256") {
			sum := sha256.Sum256([]byte(s))
			return hex.EncodeToString(sum[:])
		}
		sum := md5.Sum([]byte(s))
		return hex.EncodeToString(sum[:])
	}

	ha1 := hashHex(user + ":" + realm + ":" + pass)
	ha2 := hashHex(method + ":" + uri)
	nc := fmt.Sprintf("%08x", creds.Nc)
	expected := hashHex(ha1 + ":" + nonce + ":" + nc + ":" + creds.Cnonce + ":" + creds.QOP + ":" + ha2)
	return creds.Response == expected
}

func TestAuthDigestAndBasicAndSOAPFault(t *testing.T) {
	t.Parallel()

	const (
		testUser  = "camuser"
		testPass  = "campass-secret"
		testRealm = "ONVIF Test Realm"
		testNonce = "9a8b7c6d5e4f"
	)

	cases := []struct {
		name      string
		challenge string
		alg       string
		useBasic  bool
	}{
		{
			name:      "HTTP Digest SHA-256 + WS-UsernameToken",
			challenge: fmt.Sprintf(`Digest realm="%s", nonce="%s", qop="auth", algorithm=SHA-256, opaque="op123"`, testRealm, testNonce),
			alg:       "SHA-256",
		},
		{
			name:      "HTTP Digest MD5 + WS-UsernameToken",
			challenge: fmt.Sprintf(`Digest realm="%s", nonce="%s", qop="auth", algorithm=MD5`, testRealm, testNonce),
			alg:       "MD5",
		},
		{
			name:      "HTTP Basic fallback + WS-UsernameToken",
			challenge: fmt.Sprintf(`Basic realm="%s"`, testRealm),
			useBasic:  true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var challengesSent atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if err := verifyWSSecurityToken(body, testUser, testPass); err != nil {
					t.Errorf("WS-Security verification failed: %v", err)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}

				authHdr := r.Header.Get("Authorization")
				if authHdr == "" {
					challengesSent.Add(1)
					w.Header().Set("WWW-Authenticate", tc.challenge)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}

				if tc.useBasic {
					u, p, ok := r.BasicAuth()
					if !ok || u != testUser || p != testPass {
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
				} else if !verifyDigestAuthorization(authHdr, r.Method, r.URL.RequestURI(), testUser, testPass, testRealm, testNonce, tc.alg) {
					t.Errorf("digest verification failed: header=%q", authHdr)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}

				w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
				_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>
<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope">
  <s:Body>
    <tds:GetDeviceInformationResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl">
      <tds:Manufacturer>AcmeCam</tds:Manufacturer>
      <tds:Model>OwlCam-100</tds:Model>
      <tds:FirmwareVersion>1.2.3</tds:FirmwareVersion>
      <tds:SerialNumber>SN-001</tds:SerialNumber>
    </tds:GetDeviceInformationResponse>
  </s:Body>
</s:Envelope>`)
			}))
			defer srv.Close()

			client, err := NewClient(ClientConfig{
				Endpoint:   srv.URL + "/onvif/device_service",
				Username:   testUser,
				Password:   testPass,
				HTTPClient: srv.Client(),
			})
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}

			info, err := client.getDeviceInformation(context.Background())
			if err != nil {
				t.Fatalf("getDeviceInformation: %v", err)
			}
			if challengesSent.Load() != 1 {
				t.Fatalf("expected 1 auth challenge, got %d", challengesSent.Load())
			}
			if info.Manufacturer != "AcmeCam" || info.Model != "OwlCam-100" {
				t.Fatalf("unexpected info: %+v", info)
			}

			// Second request should reuse the cached Digest nonce / Basic host in 1 RTT.
			if _, err := client.getDeviceInformation(context.Background()); err != nil {
				t.Fatalf("second getDeviceInformation: %v", err)
			}
			if challengesSent.Load() != 1 {
				t.Fatalf("expected cached auth with 1 total challenge across 2 calls, got %d", challengesSent.Load())
			}
		})
	}

	t.Run("SOAP Fault and Unauthorized errors", func(t *testing.T) {
		t.Parallel()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/unauth" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope">
  <s:Body>
    <s:Fault>
      <s:Code><s:Value>s:Sender</s:Value><s:Subcode><s:Value>ter:NotAuthorized</s:Value></s:Subcode></s:Code>
      <s:Reason><s:Text xml:lang="en">Action denied</s:Text></s:Reason>
    </s:Fault>
  </s:Body>
</s:Envelope>`)
		}))
		defer srv.Close()

		c1, _ := NewClient(ClientConfig{Endpoint: srv.URL + "/unauth", HTTPClient: srv.Client()})
		if _, err := c1.getDeviceInformation(context.Background()); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized, got %v", err)
		}

		c2, _ := NewClient(ClientConfig{Endpoint: srv.URL + "/fault", HTTPClient: srv.Client()})
		_, err := c2.getDeviceInformation(context.Background())
		faultErr, ok := errors.AsType[*SOAPFaultError](err)
		if !ok {
			t.Fatalf("expected *SOAPFaultError, got %T (%v)", err, err)
		}
		if faultErr.Reason != "Action denied" || faultErr.Subcode != "ter:NotAuthorized" {
			t.Fatalf("unexpected fault: %+v", faultErr)
		}
	})
}

func TestProbeAndPTZ(t *testing.T) {
	t.Parallel()

	var (
		mu             sync.Mutex
		lastContinuous string
		lastRelative   string
		stoppedProfile string
		gotoPresetTok  string
		presets        = []Preset{{Token: "p1", Name: "Entryway"}}
	)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")

		switch {
		case strings.Contains(body, "GetSystemDateAndTime"):
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tds:GetSystemDateAndTimeResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema">
  <tds:SystemDateAndTime>
    <tt:UTCDateTime>
      <tt:Time><tt:Hour>10</tt:Hour><tt:Minute>0</tt:Minute><tt:Second>0</tt:Second></tt:Time>
      <tt:Date><tt:Year>2026</tt:Year><tt:Month>6</tt:Month><tt:Day>1</tt:Day></tt:Date>
    </tt:UTCDateTime>
  </tds:SystemDateAndTime>
</tds:GetSystemDateAndTimeResponse></s:Body></s:Envelope>`)

		case strings.Contains(body, "GetCapabilities"):
			// Intentionally return only Media from GetCapabilities so GetServices fallback populates PTZ & Events.
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tds:GetCapabilitiesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl">
  <tds:Capabilities>
    <tt:Media xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/onvif/media</tt:XAddr></tt:Media>
  </tds:Capabilities>
</tds:GetCapabilitiesResponse></s:Body></s:Envelope>`, srv.URL)

		case strings.Contains(body, "GetServices"):
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tds:GetServicesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl">
  <tds:Service><tds:Namespace>http://www.onvif.org/ver20/ptz/wsdl</tds:Namespace><tds:XAddr>%s/onvif/ptz</tds:XAddr></tds:Service>
  <tds:Service><tds:Namespace>http://www.onvif.org/ver10/events/wsdl</tds:Namespace><tds:XAddr>%s/onvif/events</tds:XAddr></tds:Service>
</tds:GetServicesResponse></s:Body></s:Envelope>`, srv.URL, srv.URL)

		case strings.Contains(body, "GetDeviceInformation"):
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tds:GetDeviceInformationResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl">
  <tds:Manufacturer>TestVendor</tds:Manufacturer>
  <tds:Model>CamPro-2K</tds:Model>
  <tds:FirmwareVersion>2.0.1</tds:FirmwareVersion>
  <tds:SerialNumber>TEST-9876</tds:SerialNumber>
</tds:GetDeviceInformationResponse></s:Body></s:Envelope>`)

		case strings.Contains(body, "GetProfiles"):
			// Return lower-res sub profile first to verify resolution-based Main/Sub selection.
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<trt:GetProfilesResponse xmlns:trt="http://www.onvif.org/ver10/media/wsdl">
  <trt:Profiles token="profile_sub">
    <tt:Name xmlns:tt="http://www.onvif.org/ver10/schema">SubStream</tt:Name>
    <tt:VideoEncoderConfiguration xmlns:tt="http://www.onvif.org/ver10/schema">
      <tt:Encoding>H264</tt:Encoding>
      <tt:Resolution><tt:Width>640</tt:Width><tt:Height>360</tt:Height></tt:Resolution>
    </tt:VideoEncoderConfiguration>
  </trt:Profiles>
  <trt:Profiles token="profile_main">
    <tt:Name xmlns:tt="http://www.onvif.org/ver10/schema">MainStream</tt:Name>
    <tt:VideoEncoderConfiguration xmlns:tt="http://www.onvif.org/ver10/schema">
      <tt:Encoding>H264</tt:Encoding>
      <tt:Resolution><tt:Width>2560</tt:Width><tt:Height>1440</tt:Height></tt:Resolution>
    </tt:VideoEncoderConfiguration>
  </trt:Profiles>
</trt:GetProfilesResponse></s:Body></s:Envelope>`)

		case strings.Contains(body, "GetStreamUri"):
			stream := "rtsp://127.0.0.1:554/stream2"
			if strings.Contains(body, "profile_main") {
				stream = "rtsp://127.0.0.1:554/stream1"
			}
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<trt:GetStreamUriResponse xmlns:trt="http://www.onvif.org/ver10/media/wsdl">
  <trt:MediaUri><tt:Uri xmlns:tt="http://www.onvif.org/ver10/schema">%s</tt:Uri></trt:MediaUri>
</trt:GetStreamUriResponse></s:Body></s:Envelope>`, stream)

		case strings.Contains(body, "GetSnapshotUri"):
			snap := "http://127.0.0.1/snap_sub.jpg"
			if strings.Contains(body, "profile_main") {
				snap = "http://127.0.0.1/snap_main.jpg"
			}
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<trt:GetSnapshotUriResponse xmlns:trt="http://www.onvif.org/ver10/media/wsdl">
  <trt:MediaUri><tt:Uri xmlns:tt="http://www.onvif.org/ver10/schema">%s</tt:Uri></trt:MediaUri>
</trt:GetSnapshotUriResponse></s:Body></s:Envelope>`, snap)

		case strings.Contains(body, "ContinuousMove"):
			mu.Lock()
			lastContinuous = body
			mu.Unlock()
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tptz:ContinuousMoveResponse xmlns:tptz="http://www.onvif.org/ver20/ptz/wsdl"/></s:Body></s:Envelope>`)

		case strings.Contains(body, "RelativeMove"):
			mu.Lock()
			lastRelative = body
			mu.Unlock()
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tptz:RelativeMoveResponse xmlns:tptz="http://www.onvif.org/ver20/ptz/wsdl"/></s:Body></s:Envelope>`)

		case strings.Contains(body, ":Stop"):
			mu.Lock()
			stoppedProfile = body
			mu.Unlock()
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tptz:StopResponse xmlns:tptz="http://www.onvif.org/ver20/ptz/wsdl"/></s:Body></s:Envelope>`)

		case strings.Contains(body, "GetPresets"):
			mu.Lock()
			var sb strings.Builder
			sb.WriteString(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tptz:GetPresetsResponse xmlns:tptz="http://www.onvif.org/ver20/ptz/wsdl">`)
			for _, p := range presets {
				_, _ = fmt.Fprintf(&sb, `<tptz:Preset token="%s"><tt:Name xmlns:tt="http://www.onvif.org/ver10/schema">%s</tt:Name></tptz:Preset>`, p.Token, p.Name)
			}
			sb.WriteString(`</tptz:GetPresetsResponse></s:Body></s:Envelope>`)
			mu.Unlock()
			_, _ = io.WriteString(w, sb.String())

		case strings.Contains(body, "SetPreset"):
			mu.Lock()
			presets = append(presets, Preset{Token: "p2", Name: "Driveway"})
			mu.Unlock()
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tptz:SetPresetResponse xmlns:tptz="http://www.onvif.org/ver20/ptz/wsdl"><tptz:PresetToken>p2</tptz:PresetToken></tptz:SetPresetResponse></s:Body></s:Envelope>`)

		case strings.Contains(body, "GotoPreset"):
			mu.Lock()
			gotoPresetTok = body
			mu.Unlock()
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tptz:GotoPresetResponse xmlns:tptz="http://www.onvif.org/ver20/ptz/wsdl"/></tptz:GotoPresetResponse></s:Body></s:Envelope>`)

		default:
			t.Errorf("unexpected SOAP action body: %s", body)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	client, err := NewClient(ClientConfig{
		Endpoint:   srv.URL + "/onvif/device_service",
		Username:   "admin",
		Password:   "pass",
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	ctx := context.Background()
	res, err := client.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}

	if res.Manufacturer != "TestVendor" || res.Model != "CamPro-2K" || res.FirmwareVersion != "2.0.1" || res.SerialNumber != "TEST-9876" {
		t.Fatalf("unexpected device metadata: %+v", res)
	}
	if res.MainStreamURI != "rtsp://127.0.0.1:554/stream1" {
		t.Fatalf("MainStreamURI = %q, want stream1", res.MainStreamURI)
	}
	if res.SubStreamURI != "rtsp://127.0.0.1:554/stream2" {
		t.Fatalf("SubStreamURI = %q, want stream2", res.SubStreamURI)
	}
	if res.SnapshotURI != "http://127.0.0.1/snap_main.jpg" {
		t.Fatalf("SnapshotURI = %q, want snap_main.jpg", res.SnapshotURI)
	}
	if !res.HasPTZ || !res.HasEvents {
		t.Fatalf("expected HasPTZ=true and HasEvents=true, got %+v", res)
	}

	// Test PTZ operations and clamping (-1.0..1.0).
	if err := client.ContinuousMove(ctx, "profile_main", 2.5, -3.0, 0.5); err != nil {
		t.Fatalf("ContinuousMove: %v", err)
	}
	mu.Lock()
	gotCont := lastContinuous
	mu.Unlock()
	if !strings.Contains(gotCont, `x="1" y="-1"`) || !strings.Contains(gotCont, `<tt:Zoom x="0.5"/>`) {
		t.Fatalf("ContinuousMove payload did not clamp properly: %s", gotCont)
	}

	if err := client.RelativeMove(ctx, "profile_main", -0.25, 0.75, -2.0); err != nil {
		t.Fatalf("RelativeMove: %v", err)
	}
	mu.Lock()
	gotRel := lastRelative
	mu.Unlock()
	if !strings.Contains(gotRel, `x="-0.25" y="0.75"`) || !strings.Contains(gotRel, `<tt:Zoom x="-1"/>`) {
		t.Fatalf("RelativeMove payload unexpected: %s", gotRel)
	}

	if err := client.Stop(ctx, "profile_main"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	mu.Lock()
	gotStop := stoppedProfile
	mu.Unlock()
	if !strings.Contains(gotStop, "<tptz:ProfileToken>profile_main</tptz:ProfileToken>") {
		t.Fatalf("Stop payload unexpected: %s", gotStop)
	}

	preset, err := client.SetPreset(ctx, "profile_main", "Driveway")
	if err != nil {
		t.Fatalf("SetPreset: %v", err)
	}
	if preset.Token != "p2" || preset.Name != "Driveway" {
		t.Fatalf("unexpected preset: %+v", preset)
	}

	gotPresets, err := client.GetPresets(ctx, "profile_main")
	if err != nil {
		t.Fatalf("GetPresets: %v", err)
	}
	if len(gotPresets) != 2 || gotPresets[0].Name != "Entryway" || gotPresets[1].Name != "Driveway" {
		t.Fatalf("unexpected presets: %+v", gotPresets)
	}

	if err := client.GotoPreset(ctx, "profile_main", "p2"); err != nil {
		t.Fatalf("GotoPreset: %v", err)
	}
	mu.Lock()
	gotGoto := gotoPresetTok
	mu.Unlock()
	if !strings.Contains(gotGoto, "<tptz:PresetToken>p2</tptz:PresetToken>") {
		t.Fatalf("GotoPreset payload unexpected: %s", gotGoto)
	}

	// Verify JPEG profiles do not beat H264 profiles for Main/Sub stream selection.
	t.Run("selectProfileURIs prefers H264 over JPEG", func(t *testing.T) {
		t.Parallel()
		profiles := []DeviceProfile{
			{Token: "p_jpeg", VideoEncoding: "JPEG", Width: 1280, Height: 720, StreamURI: "rtsp://127.0.0.1:554/stream8"},
			{Token: "p_sub", VideoEncoding: "H264", Width: 640, Height: 360, StreamURI: "rtsp://127.0.0.1:554/stream2"},
			{Token: "p_main", VideoEncoding: "H264", Width: 2560, Height: 1440, StreamURI: "rtsp://127.0.0.1:554/stream1"},
		}
		mainURI, subURI, _ := selectProfileURIs(profiles)
		if mainURI != "rtsp://127.0.0.1:554/stream1" || subURI != "rtsp://127.0.0.1:554/stream2" {
			t.Fatalf("got main=%q sub=%q, want stream1/stream2", mainURI, subURI)
		}
	})
}

func TestSubscribeMotionPullPoint(t *testing.T) {
	t.Parallel()

	var pullCount atomic.Int32
	var unsubscribed atomic.Bool

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")

		switch {
		case strings.Contains(body, "GetCapabilities"):
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tds:GetCapabilitiesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl">
  <tds:Capabilities>
    <tt:Media xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/onvif/media</tt:XAddr></tt:Media>
    <tt:PTZ xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/onvif/ptz</tt:XAddr></tt:PTZ>
    <tt:Events xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/onvif/events</tt:XAddr></tt:Events>
  </tds:Capabilities>
</tds:GetCapabilitiesResponse></s:Body></s:Envelope>`, srv.URL, srv.URL, srv.URL)

		case strings.Contains(body, "CreatePullPointSubscription"):
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tev:CreatePullPointSubscriptionResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl" xmlns:wsa="http://www.w3.org/2005/08/addressing">
  <tev:SubscriptionReference><wsa:Address>%s/onvif/pullpoint/1</wsa:Address></tev:SubscriptionReference>
</tev:CreatePullPointSubscriptionResponse></s:Body></s:Envelope>`, srv.URL)

		case strings.Contains(body, "PullMessages"):
			n := pullCount.Add(1)
			switch n {
			case 1:
				// Emits true, then duplicate true (should be deduplicated).
				_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tev:PullMessagesResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl" xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" xmlns:tt="http://www.onvif.org/ver10/schema">
  <wsnt:NotificationMessage>
    <wsnt:Topic>tns1:RuleEngine/CellMotionDetector/Motion</wsnt:Topic>
    <wsnt:Message><tt:Message UtcTime="2026-06-01T10:00:01Z"><tt:Data><tt:SimpleItem Name="IsMotion" Value="true"/></tt:Data></tt:Message></wsnt:Message>
  </wsnt:NotificationMessage>
  <wsnt:NotificationMessage>
    <wsnt:Topic>tns1:RuleEngine/CellMotionDetector/Motion</wsnt:Topic>
    <wsnt:Message><tt:Message UtcTime="2026-06-01T10:00:02Z"><tt:Data><tt:SimpleItem Name="IsMotion" Value="true"/></tt:Data></tt:Message></wsnt:Message>
  </wsnt:NotificationMessage>
</tev:PullMessagesResponse></s:Body></s:Envelope>`)
			case 2:
				// Emits false via State item, then cancels subscription from test callback.
				_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tev:PullMessagesResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl" xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" xmlns:tt="http://www.onvif.org/ver10/schema">
  <wsnt:NotificationMessage>
    <wsnt:Topic>tns1:VideoSource/MotionAlarm</wsnt:Topic>
    <wsnt:Message><tt:Message UtcTime="2026-06-01T10:00:05Z"><tt:Data><tt:SimpleItem Name="State" Value="false"/></tt:Data></tt:Message></wsnt:Message>
  </wsnt:NotificationMessage>
</tev:PullMessagesResponse></s:Body></s:Envelope>`)
			default:
				<-r.Context().Done()
			}

		case strings.Contains(body, "Unsubscribe"):
			unsubscribed.Store(true)
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><wsnt:UnsubscribeResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"/></s:Body></s:Envelope>`)

		default:
			t.Errorf("unexpected request: %s", body)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	client, err := NewClient(ClientConfig{
		Endpoint:   srv.URL + "/onvif/device_service",
		Username:   "admin",
		Password:   "pass",
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	client.nowFn = func() time.Time {
		return time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	}

	var events []MotionEvent
	err = client.SubscribeMotion(ctx, func(ev MotionEvent) {
		events = append(events, ev)
		if len(events) == 2 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("SubscribeMotion error = %v, want context.Canceled", err)
	}
	if !unsubscribed.Load() {
		t.Fatalf("expected Unsubscribe SOAP call on context cancellation")
	}
	if len(events) != 2 {
		t.Fatalf("got %d motion events, want 2: %+v", len(events), events)
	}
	if !events[0].Active || events[0].Topic != "tns1:RuleEngine/CellMotionDetector/Motion" {
		t.Fatalf("unexpected event[0]: %+v", events[0])
	}
	if events[1].Active || events[1].Topic != "tns1:VideoSource/MotionAlarm" {
		t.Fatalf("unexpected event[1]: %+v", events[1])
	}
	wantTime := time.Date(2026, 6, 1, 10, 0, 1, 0, time.UTC)
	if !events[0].OccurredAt.Equal(wantTime) {
		t.Fatalf("event[0].OccurredAt = %v, want %v", events[0].OccurredAt, wantTime)
	}
}

func TestSubscribeMotionPeriodicRenew(t *testing.T) {
	t.Parallel()

	var renewCount atomic.Int32
	var renewPath atomic.Value
	var renewBody atomic.Value
	var unsubscribed atomic.Bool

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")

		switch {
		case strings.Contains(body, "GetCapabilities"):
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tds:GetCapabilitiesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl">
  <tds:Capabilities>
    <tt:Media xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/onvif/media</tt:XAddr></tt:Media>
    <tt:PTZ xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/onvif/ptz</tt:XAddr></tt:PTZ>
    <tt:Events xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/onvif/events</tt:XAddr></tt:Events>
  </tds:Capabilities>
</tds:GetCapabilitiesResponse></s:Body></s:Envelope>`, srv.URL, srv.URL, srv.URL)

		case strings.Contains(body, "CreatePullPointSubscription"):
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tev:CreatePullPointSubscriptionResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl" xmlns:wsa="http://www.w3.org/2005/08/addressing">
  <tev:SubscriptionReference><wsa:Address>%s/onvif/pullpoint/renew-test</wsa:Address></tev:SubscriptionReference>
</tev:CreatePullPointSubscriptionResponse></s:Body></s:Envelope>`, srv.URL)

		case strings.Contains(body, ":Renew"):
			renewPath.Store(r.URL.Path)
			renewBody.Store(body)
			if renewCount.Add(1) >= 2 {
				cancel()
			}
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><wsnt:RenewResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"/></s:Body></s:Envelope>`)

		case strings.Contains(body, "PullMessages"):
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tev:PullMessagesResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl"/></s:Body></s:Envelope>`)

		case strings.Contains(body, "Unsubscribe"):
			unsubscribed.Store(true)
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><wsnt:UnsubscribeResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"/></s:Body></s:Envelope>`)

		default:
			t.Errorf("unexpected request: %s", body)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	client, err := NewClient(ClientConfig{
		Endpoint:   srv.URL + "/onvif/device_service",
		Username:   "admin",
		Password:   "pass",
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	var fakeNow atomic.Int64
	fakeNow.Store(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC).UnixNano())
	client.renewInterval = 25 * time.Second
	client.nowFn = func() time.Time {
		// Advance 15 seconds on each clock read so Renew fires deterministically without sleeping.
		return time.Unix(0, fakeNow.Add(int64(15*time.Second))).UTC()
	}

	err = client.SubscribeMotion(ctx, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("SubscribeMotion error = %v, want context.Canceled", err)
	}
	if renewCount.Load() < 2 {
		t.Fatalf("renewCount = %d, want >= 2", renewCount.Load())
	}
	if gotPath, _ := renewPath.Load().(string); gotPath != "/onvif/pullpoint/renew-test" {
		t.Fatalf("renew path = %q, want /onvif/pullpoint/renew-test", gotPath)
	}
	if gotBody, _ := renewBody.Load().(string); !strings.Contains(gotBody, "<wsnt:TerminationTime>PT60S</wsnt:TerminationTime>") {
		t.Fatalf("renew body missing PT60S termination time: %s", gotBody)
	}
	if !unsubscribed.Load() {
		t.Fatal("expected Unsubscribe after cancellation")
	}
}

func TestSubscribeMotionMultiTopicAndSmartEvents(t *testing.T) {
	t.Parallel()

	var pullCount atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")

		switch {
		case strings.Contains(body, "GetCapabilities"):
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tds:GetCapabilitiesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl">
  <tds:Capabilities>
    <tt:Media xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/onvif/media</tt:XAddr></tt:Media>
    <tt:PTZ xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/onvif/ptz</tt:XAddr></tt:PTZ>
    <tt:Events xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/onvif/events</tt:XAddr></tt:Events>
  </tds:Capabilities>
</tds:GetCapabilitiesResponse></s:Body></s:Envelope>`, srv.URL, srv.URL, srv.URL)

		case strings.Contains(body, "CreatePullPointSubscription"):
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tev:CreatePullPointSubscriptionResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl" xmlns:wsa="http://www.w3.org/2005/08/addressing">
  <tev:SubscriptionReference><wsa:Address>%s/onvif/pullpoint/multi</wsa:Address></tev:SubscriptionReference>
</tev:CreatePullPointSubscriptionResponse></s:Body></s:Envelope>`, srv.URL)

		case strings.Contains(body, "PullMessages"):
			if pullCount.Add(1) == 1 {
				_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tev:PullMessagesResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl" xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" xmlns:tt="http://www.onvif.org/ver10/schema">
  <wsnt:NotificationMessage>
    <wsnt:Topic>tns1:RuleEngine/CellMotionDetector/Motion</wsnt:Topic>
    <wsnt:Message><tt:Message UtcTime="2026-06-01T10:00:01Z"><tt:Source><tt:SimpleItem Name="Rule" Value="MotionRule1"/></tt:Source><tt:Data><tt:SimpleItem Name="IsMotion" Value="true"/></tt:Data></tt:Message></wsnt:Message>
  </wsnt:NotificationMessage>
  <wsnt:NotificationMessage>
    <wsnt:Topic>tns1:RuleEngine/PeopleDetector/People</wsnt:Topic>
    <wsnt:Message><tt:Message UtcTime="2026-06-01T10:00:01Z"><tt:Source><tt:SimpleItem Name="Rule" Value="PeopleRule"/></tt:Source><tt:Data><tt:SimpleItem Name="IsPeople" Value="true"/></tt:Data></tt:Message></wsnt:Message>
  </wsnt:NotificationMessage>
  <wsnt:NotificationMessage>
    <wsnt:Topic>tns1:RuleEngine/PeopleDetector/People</wsnt:Topic>
    <wsnt:Message><tt:Message UtcTime="2026-06-01T10:00:02Z"><tt:Source><tt:SimpleItem Name="Rule" Value="PeopleRule"/></tt:Source><tt:Data><tt:SimpleItem Name="IsPeople" Value="true"/></tt:Data></tt:Message></wsnt:Message>
  </wsnt:NotificationMessage>
  <wsnt:NotificationMessage>
    <wsnt:Topic>tns1:RuleEngine/TPSmartEventDetector/TPSmartEvent</wsnt:Topic>
    <wsnt:Message><tt:Message UtcTime="2026-06-01T10:00:03Z"><tt:Data><tt:SimpleItem Name="IsTPSmartEvent" Value="true"/></tt:Data></tt:Message></wsnt:Message>
  </wsnt:NotificationMessage>
  <wsnt:NotificationMessage>
    <wsnt:Topic>tns1:RuleEngine/LineCrossDetector/LineCross</wsnt:Topic>
    <wsnt:Message><tt:Message UtcTime="2026-06-01T10:00:04Z"><tt:Data><tt:SimpleItem Name="IsLineCross" Value="true"/></tt:Data></tt:Message></wsnt:Message>
  </wsnt:NotificationMessage>
  <wsnt:NotificationMessage>
    <wsnt:Topic>tns1:RuleEngine/IntrusionDetector/Intrusion</wsnt:Topic>
    <wsnt:Message><tt:Message UtcTime="2026-06-01T10:00:05Z"><tt:Data><tt:SimpleItem Name="IsIntrusion" Value="true"/></tt:Data></tt:Message></wsnt:Message>
  </wsnt:NotificationMessage>
  <wsnt:NotificationMessage>
    <wsnt:Topic>tns1:RuleEngine/TamperDetector/Tamper</wsnt:Topic>
    <wsnt:Message><tt:Message UtcTime="2026-06-01T10:00:06Z"><tt:Data><tt:SimpleItem Name="State" Value="true"/></tt:Data></tt:Message></wsnt:Message>
  </wsnt:NotificationMessage>
  <wsnt:NotificationMessage>
    <wsnt:Topic>tns1:RuleEngine/CellMotionDetector/Motion</wsnt:Topic>
    <wsnt:Message><tt:Message UtcTime="2026-06-01T10:00:07Z"><tt:Data><tt:SimpleItem Name="LogicalState" Value="false"/></tt:Data></tt:Message></wsnt:Message>
  </wsnt:NotificationMessage>
</tev:PullMessagesResponse></s:Body></s:Envelope>`)
			} else {
				<-r.Context().Done()
			}

		case strings.Contains(body, "Unsubscribe"):
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><wsnt:UnsubscribeResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"/></s:Body></s:Envelope>`)

		default:
			t.Errorf("unexpected request: %s", body)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	client, err := NewClient(ClientConfig{
		Endpoint:   srv.URL + "/onvif/device_service",
		Username:   "admin",
		Password:   "pass",
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	client.nowFn = func() time.Time {
		return time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	}

	var events []MotionEvent
	err = client.SubscribeMotion(ctx, func(ev MotionEvent) {
		events = append(events, ev)
		if len(events) == 7 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("SubscribeMotion error = %v, want context.Canceled", err)
	}

	type wantEv struct {
		kind   string
		active bool
		rule   string
	}
	want := []wantEv{
		{kind: "motion", active: true, rule: "MotionRule1"},
		{kind: "person", active: true, rule: "PeopleRule"},
		{kind: "smart", active: true},
		{kind: "line_cross", active: true},
		{kind: "intrusion", active: true},
		{kind: "tamper", active: true},
		{kind: "motion", active: false},
	}
	if len(events) != len(want) {
		t.Fatalf("got %d events, want %d: %+v", len(events), len(want), events)
	}
	for i, w := range want {
		if events[i].Kind != w.kind || events[i].Active != w.active || events[i].Rule != w.rule {
			t.Fatalf("event[%d] = %+v, want kind=%q active=%v rule=%q", i, events[i], w.kind, w.active, w.rule)
		}
	}
}

func TestSubscribeMotionEmptySubscriptionAddressRejected(t *testing.T) {
	t.Parallel()

	var pullCalled atomic.Bool
	var unsubCalled atomic.Bool

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")

		switch {
		case strings.Contains(body, "GetCapabilities"):
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tds:GetCapabilitiesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl">
  <tds:Capabilities>
    <tt:Media xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/onvif/media</tt:XAddr></tt:Media>
    <tt:PTZ xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/onvif/ptz</tt:XAddr></tt:PTZ>
    <tt:Events xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/onvif/events</tt:XAddr></tt:Events>
  </tds:Capabilities>
</tds:GetCapabilitiesResponse></s:Body></s:Envelope>`, srv.URL, srv.URL, srv.URL)
		case strings.Contains(body, "CreatePullPointSubscription"):
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tev:CreatePullPointSubscriptionResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl" xmlns:wsa="http://www.w3.org/2005/08/addressing">
  <tev:SubscriptionReference><wsa:Address>   </wsa:Address></tev:SubscriptionReference>
</tev:CreatePullPointSubscriptionResponse></s:Body></s:Envelope>`)
		case strings.Contains(body, "PullMessages"):
			pullCalled.Store(true)
			w.WriteHeader(http.StatusInternalServerError)
		case strings.Contains(body, "Unsubscribe"):
			unsubCalled.Store(true)
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	client, err := NewClient(ClientConfig{
		Endpoint:   srv.URL + "/onvif/device_service",
		Username:   "admin",
		Password:   "pass",
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	err = client.SubscribeMotion(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "empty pullpoint subscription address") {
		t.Fatalf("SubscribeMotion error = %v, want empty pullpoint subscription address", err)
	}
	if pullCalled.Load() || unsubCalled.Load() {
		t.Fatalf("must not call PullMessages (%v) or Unsubscribe (%v) on eventsURL", pullCalled.Load(), unsubCalled.Load())
	}
}

func TestSubscribeMotionBrokenPullPointEOF(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"tcp_close", "empty_body"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()

			var pullAttempts atomic.Int32
			var unsubCalled atomic.Bool

			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				bodyBytes, _ := io.ReadAll(r.Body)
				body := string(bodyBytes)

				switch {
				case strings.Contains(body, "GetCapabilities"):
					w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
					_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tds:GetCapabilitiesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl">
  <tds:Capabilities>
    <tt:Media xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/onvif/media</tt:XAddr></tt:Media>
    <tt:PTZ xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/onvif/ptz</tt:XAddr></tt:PTZ>
    <tt:Events xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/onvif/events</tt:XAddr></tt:Events>
  </tds:Capabilities>
</tds:GetCapabilitiesResponse></s:Body></s:Envelope>`, srv.URL, srv.URL, srv.URL)

				case strings.Contains(body, "CreatePullPointSubscription"):
					w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
					_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tev:CreatePullPointSubscriptionResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl" xmlns:wsa="http://www.w3.org/2005/08/addressing">
  <tev:SubscriptionReference><wsa:Address>%s/onvif/pullpoint/broken</wsa:Address></tev:SubscriptionReference>
</tev:CreatePullPointSubscriptionResponse></s:Body></s:Envelope>`, srv.URL)

				case strings.Contains(body, "PullMessages"):
					pullAttempts.Add(1)
					if mode == "tcp_close" {
						hj, ok := w.(http.Hijacker)
						if !ok {
							t.Error("ResponseWriter does not implement http.Hijacker")
							return
						}
						conn, _, err := hj.Hijack()
						if err == nil {
							_ = conn.Close()
						}
						return
					}
					w.WriteHeader(http.StatusOK)

				case strings.Contains(body, "Unsubscribe"):
					unsubCalled.Store(true)
					w.WriteHeader(http.StatusOK)

				default:
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer srv.Close()

			client, err := NewClient(ClientConfig{
				Endpoint:   srv.URL + "/onvif/device_service",
				Username:   "admin",
				Password:   "pass",
				HTTPClient: srv.Client(),
			})
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}

			err = client.SubscribeMotion(context.Background(), nil)
			if !errors.Is(err, ErrPullPointBroken) {
				t.Fatalf("SubscribeMotion error = %v, want ErrPullPointBroken", err)
			}
			if got := pullAttempts.Load(); got != brokenPullPointThreshold {
				t.Fatalf("pullAttempts = %d, want %d", got, brokenPullPointThreshold)
			}
			if unsubCalled.Load() {
				t.Fatal("expected Unsubscribe to be skipped when ErrPullPointBroken triggers")
			}
		})
	}
}

func TestClockDriftSync1970CameraAndRetry(t *testing.T) {
	t.Parallel()

	const (
		testUser = "admin"
		testPass = "offline-secret"
	)
	camTime := time.Date(1970, 1, 1, 0, 5, 0, 0, time.UTC)
	hostNow := time.Date(2026, 12, 10, 21, 0, 0, 0, time.UTC)

	var (
		dateTimeCalls atomic.Int32
		devInfoCalls  atomic.Int32
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")

		if strings.Contains(body, "GetSystemDateAndTime") {
			dateTimeCalls.Add(1)
			if strings.Contains(body, "UsernameToken") {
				t.Errorf("GetSystemDateAndTime must be unauthenticated, got WS-Security header: %s", body)
			}
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tds:GetSystemDateAndTimeResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema">
  <tds:SystemDateAndTime>
    <tt:UTCDateTime>
      <tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time>
      <tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date>
    </tt:UTCDateTime>
  </tds:SystemDateAndTime>
</tds:GetSystemDateAndTimeResponse></s:Body></s:Envelope>`,
				camTime.Hour(), camTime.Minute(), camTime.Second(),
				camTime.Year(), int(camTime.Month()), camTime.Day(),
			)
			return
		}

		if strings.Contains(body, "GetDeviceInformation") {
			devInfoCalls.Add(1)
			if err := verifyWSSecurityToken(bodyBytes, testUser, testPass); err != nil {
				t.Errorf("invalid WS-Security digest: %v", err)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			var env wsSecurityEnvelope
			if err := xml.Unmarshal(bodyBytes, &env); err != nil {
				t.Errorf("unmarshal wsse: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			created, err := time.Parse(time.RFC3339Nano, env.Header.Security.UsernameToken.Created)
			if err != nil {
				t.Errorf("parse wsu:Created %q: %v", env.Header.Security.UsernameToken.Created, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			drift := created.Sub(camTime)
			if drift < 0 {
				drift = -drift
			}
			if drift > 5*time.Second {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<s:Fault>
  <s:Code><s:Value>s:Sender</s:Value><s:Subcode><s:Value>ter:NotAuthorized</s:Value></s:Subcode></s:Code>
  <s:Reason><s:Text xml:lang="en">The action requested requires authorization and the sender is not authorized</s:Text></s:Reason>
</s:Fault></s:Body></s:Envelope>`)
				return
			}
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tds:GetDeviceInformationResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl">
  <tds:Manufacturer>OfflineCam</tds:Manufacturer>
  <tds:Model>NoRTC-1970</tds:Model>
  <tds:FirmwareVersion>1.0.0</tds:FirmwareVersion>
  <tds:SerialNumber>OFF-70</tds:SerialNumber>
</tds:GetDeviceInformationResponse></s:Body></s:Envelope>`)
			return
		}

		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()

	client, err := NewClient(ClientConfig{
		Endpoint:   srv.URL + "/onvif/device_service",
		Username:   testUser,
		Password:   testPass,
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	client.nowFn = func() time.Time { return hostNow }

	info, err := client.getDeviceInformation(context.Background())
	if err != nil {
		t.Fatalf("getDeviceInformation after 1970 clock-drift retry: %v", err)
	}
	if info.Model != "NoRTC-1970" {
		t.Fatalf("unexpected info: %+v", info)
	}
	if dateTimeCalls.Load() != 1 {
		t.Fatalf("expected 1 GetSystemDateAndTime sync call, got %d", dateTimeCalls.Load())
	}
	if devInfoCalls.Load() != 2 {
		t.Fatalf("expected 2 GetDeviceInformation calls (1 rejected + 1 retried), got %d", devInfoCalls.Load())
	}
	wantOffset := camTime.Sub(hostNow)
	if got := client.ClockOffset(); got != wantOffset {
		t.Fatalf("ClockOffset() = %v, want %v", got, wantOffset)
	}

	// LocalDateTime fallback when UTCDateTime is omitted.
	t.Run("LocalDateTime fallback", func(t *testing.T) {
		t.Parallel()
		localCamTime := time.Date(2000, 1, 1, 8, 30, 0, 0, time.UTC)
		localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tds:GetSystemDateAndTimeResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema">
  <tds:SystemDateAndTime>
    <tt:LocalDateTime>
      <tt:Time><tt:Hour>8</tt:Hour><tt:Minute>30</tt:Minute><tt:Second>0</tt:Second></tt:Time>
      <tt:Date><tt:Year>2000</tt:Year><tt:Month>1</tt:Month><tt:Day>1</tt:Day></tt:Date>
    </tt:LocalDateTime>
  </tds:SystemDateAndTime>
</tds:GetSystemDateAndTimeResponse></s:Body></s:Envelope>`)
		}))
		defer localSrv.Close()

		c, err := NewClient(ClientConfig{
			Endpoint:   localSrv.URL + "/onvif/device_service",
			HTTPClient: localSrv.Client(),
		})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		c.nowFn = func() time.Time { return hostNow }
		off, err := c.SyncSystemDateAndTime(context.Background())
		if err != nil {
			t.Fatalf("SyncSystemDateAndTime: %v", err)
		}
		if want := localCamTime.Sub(hostNow); off != want {
			t.Fatalf("offset = %v, want %v", off, want)
		}
	})
}

func TestSubscribeMotion1970ClockDriftRefParamsAndHostRewrite(t *testing.T) {
	t.Parallel()

	camClock := time.Date(1970, 1, 1, 0, 5, 10, 0, time.UTC)
	hostNow := time.Date(2026, 12, 10, 21, 0, 0, 0, time.UTC)

	var (
		pullCount      atomic.Int32
		renewCount     atomic.Int32
		unsubCalled    atomic.Bool
		mu             sync.Mutex
		pullHeaderXML  string
		renewHeaderXML string
		unsubHeaderXML string
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")

		switch {
		case strings.Contains(body, "GetSystemDateAndTime"):
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tds:GetSystemDateAndTimeResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema">
  <tds:SystemDateAndTime>
    <tt:UTCDateTime>
      <tt:Time><tt:Hour>0</tt:Hour><tt:Minute>5</tt:Minute><tt:Second>10</tt:Second></tt:Time>
      <tt:Date><tt:Year>1970</tt:Year><tt:Month>1</tt:Month><tt:Day>1</tt:Day></tt:Date>
    </tt:UTCDateTime>
  </tds:SystemDateAndTime>
</tds:GetSystemDateAndTimeResponse></s:Body></s:Envelope>`)

		case strings.Contains(body, "GetCapabilities"):
			// Require camera-clock WS-Security timestamp so automatic clock-sync retry runs.
			var env wsSecurityEnvelope
			if xml.Unmarshal(bodyBytes, &env) != nil || !strings.HasPrefix(env.Header.Security.UsernameToken.Created, "1970-01-01") {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<s:Fault><s:Code><s:Value>s:Sender</s:Value><s:Subcode><s:Value>ter:NotAuthorized</s:Value></s:Subcode></s:Code>
<s:Reason><s:Text>Clock skew</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`)
				return
			}
			// Advertise unreachable link-local IP 169.254.1.50 for all service XAddrs.
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tds:GetCapabilitiesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl">
  <tds:Capabilities>
    <tt:Media xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>http://169.254.1.50/onvif/media</tt:XAddr></tt:Media>
    <tt:PTZ xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>http://169.254.1.50/onvif/ptz</tt:XAddr></tt:PTZ>
    <tt:Events xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>http://169.254.1.50/onvif/events</tt:XAddr></tt:Events>
  </tds:Capabilities>
</tds:GetCapabilitiesResponse></s:Body></s:Envelope>`)

		case strings.Contains(body, "CreatePullPointSubscription"):
			if r.URL.Path != "/onvif/events" {
				t.Errorf("CreatePullPointSubscription path = %q, want /onvif/events", r.URL.Path)
			}
			// Advertise link-local 169.254.1.50:80 AND ReferenceParameters with ancestor namespace.
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:wsa="http://www.w3.org/2005/08/addressing" xmlns:dom0="http://www.example.com/onvif/event">
<s:Body>
  <tev:CreatePullPointSubscriptionResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl">
    <tev:SubscriptionReference>
      <wsa:Address>http://169.254.1.50:80/onvif/pullpoint/sub-42</wsa:Address>
      <wsa:ReferenceParameters>
        <dom0:SubscriptionId>sub-42-token</dom0:SubscriptionId>
      </wsa:ReferenceParameters>
    </tev:SubscriptionReference>
  </tev:CreatePullPointSubscriptionResponse>
</s:Body></s:Envelope>`)

		case strings.Contains(body, ":Renew"):
			if r.URL.Path != "/onvif/pullpoint/sub-42" {
				t.Errorf("Renew path = %q, want /onvif/pullpoint/sub-42", r.URL.Path)
			}
			mu.Lock()
			renewHeaderXML = body
			mu.Unlock()
			renewCount.Add(1)
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><wsnt:RenewResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"/></s:Body></s:Envelope>`)

		case strings.Contains(body, "PullMessages"):
			if r.URL.Path != "/onvif/pullpoint/sub-42" {
				t.Errorf("PullMessages path = %q, want /onvif/pullpoint/sub-42", r.URL.Path)
			}
			mu.Lock()
			pullHeaderXML = body
			mu.Unlock()
			switch pullCount.Add(1) {
			case 1:
				// Event 1: camera 1970 clock (3s before camClock) -> adjusted via ClockOffset to hostNow - 3s.
				// Event 2: bogus year-2000 timestamp (way off even after offset) -> clamped to hostNow.
				_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tev:PullMessagesResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl" xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" xmlns:tt="http://www.onvif.org/ver10/schema">
  <wsnt:NotificationMessage>
    <wsnt:Topic>tns1:RuleEngine/CellMotionDetector/Motion</wsnt:Topic>
    <wsnt:Message><tt:Message UtcTime="1970-01-01T00:05:07Z"><tt:Data><tt:SimpleItem Name="IsMotion" Value="true"/></tt:Data></tt:Message></wsnt:Message>
  </wsnt:NotificationMessage>
  <wsnt:NotificationMessage>
    <wsnt:Topic>tns1:RuleEngine/PeopleDetector/People</wsnt:Topic>
    <wsnt:Message><tt:Message UtcTime="2000-01-01T00:00:00Z"><tt:Data><tt:SimpleItem Name="IsPeople" Value="true"/></tt:Data></tt:Message></wsnt:Message>
  </wsnt:NotificationMessage>
</tev:PullMessagesResponse></s:Body></s:Envelope>`)
			default:
				cancel()
				_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tev:PullMessagesResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl"/></s:Body></s:Envelope>`)
			}

		case strings.Contains(body, "Unsubscribe"):
			if r.URL.Path != "/onvif/pullpoint/sub-42" {
				t.Errorf("Unsubscribe path = %q, want /onvif/pullpoint/sub-42", r.URL.Path)
			}
			mu.Lock()
			unsubHeaderXML = body
			mu.Unlock()
			unsubCalled.Store(true)
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><wsnt:UnsubscribeResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"/></s:Body></s:Envelope>`)

		default:
			t.Errorf("unexpected SOAP request: %s", body)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	client, err := NewClient(ClientConfig{
		Endpoint:   srv.URL + "/onvif/device_service",
		Username:   "admin",
		Password:   "pass",
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	var dispatched atomic.Bool
	client.renewInterval = 1 * time.Second
	client.nowFn = func() time.Time {
		// Keep hostNow constant through PullMessages #1 + event dispatch, then advance 2s to trigger Renew.
		if dispatched.Load() {
			return hostNow.Add(2 * time.Second)
		}
		return hostNow
	}

	var events []MotionEvent
	err = client.SubscribeMotion(ctx, func(ev MotionEvent) {
		events = append(events, ev)
		if len(events) == 2 {
			dispatched.Store(true)
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("SubscribeMotion error = %v, want context.Canceled", err)
	}
	if len(events) != 2 {
		t.Fatalf("got %d events, want 2: %+v", len(events), events)
	}

	// Event 1: 1970-01-01T00:05:07Z adjusted by -(camClock - hostNow) = hostNow - 3s.
	wantEv0 := hostNow.Add(-3 * time.Second)
	if !events[0].OccurredAt.Equal(wantEv0) {
		t.Fatalf("event[0].OccurredAt = %v, want %v (offset=%v camClock=%v)", events[0].OccurredAt, wantEv0, client.ClockOffset(), camClock)
	}
	// Event 2: bogus 2000 timestamp clamped to hostNow.
	if !events[1].OccurredAt.Equal(hostNow) {
		t.Fatalf("event[1].OccurredAt = %v, want clamped %v", events[1].OccurredAt, hostNow)
	}

	if renewCount.Load() < 1 {
		t.Fatalf("expected Renew to be called at least once, got %d", renewCount.Load())
	}
	if !unsubCalled.Load() {
		t.Fatal("expected Unsubscribe to be called")
	}

	// Verify ReferenceParameters echoed inside <s:Header> with wsa:IsReferenceParameter="true" on all 3 calls.
	mu.Lock()
	headers := map[string]string{
		"PullMessages": pullHeaderXML,
		"Renew":        renewHeaderXML,
		"Unsubscribe":  unsubHeaderXML,
	}
	mu.Unlock()
	for op, xmlBody := range headers {
		if !strings.Contains(xmlBody, "<dom0:SubscriptionId") ||
			!strings.Contains(xmlBody, `xmlns:dom0="http://www.example.com/onvif/event"`) ||
			!strings.Contains(xmlBody, `wsa:IsReferenceParameter="true"`) ||
			!strings.Contains(xmlBody, ">sub-42-token</dom0:SubscriptionId>") {
			t.Fatalf("%s missing echoed ReferenceParameters in SOAP Header: %s", op, xmlBody)
		}
		// Ensure the entire SOAP envelope parses as valid XML.
		var parsed struct {
			Header struct {
				SubscriptionID string `xml:"SubscriptionId"`
			} `xml:"Header"`
		}
		if err := xml.Unmarshal([]byte(xmlBody), &parsed); err != nil {
			t.Fatalf("%s SOAP envelope invalid XML: %v\n%s", op, err, xmlBody)
		}
		if parsed.Header.SubscriptionID != "sub-42-token" {
			t.Fatalf("%s parsed Header.SubscriptionId = %q, want sub-42-token", op, parsed.Header.SubscriptionID)
		}
	}
}

func TestSubscribeMotionRenewFailureReturnsError(t *testing.T) {
	t.Parallel()

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")

		switch {
		case strings.Contains(body, "GetCapabilities"):
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tds:GetCapabilitiesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl">
  <tds:Capabilities><tt:Events xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/onvif/events</tt:XAddr></tt:Events></tds:Capabilities>
</tds:GetCapabilitiesResponse></s:Body></s:Envelope>`, srv.URL)
		case strings.Contains(body, "CreatePullPointSubscription"):
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<tev:CreatePullPointSubscriptionResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl" xmlns:wsa="http://www.w3.org/2005/08/addressing">
  <tev:SubscriptionReference><wsa:Address>%s/onvif/pullpoint/expired</wsa:Address></tev:SubscriptionReference>
</tev:CreatePullPointSubscriptionResponse></s:Body></s:Envelope>`, srv.URL)
		case strings.Contains(body, ":Renew"):
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>
<s:Fault><s:Code><s:Value>s:Sender</s:Value><s:Subcode><s:Value>wsnt:ResourceUnknownFault</s:Value></s:Subcode></s:Code>
<s:Reason><s:Text>Subscription expired</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`)
		case strings.Contains(body, "PullMessages"):
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tev:PullMessagesResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl"/></s:Body></s:Envelope>`)
		case strings.Contains(body, "Unsubscribe"):
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><wsnt:UnsubscribeResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"/></s:Body></s:Envelope>`)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	client, err := NewClient(ClientConfig{
		Endpoint:   srv.URL + "/onvif/device_service",
		Username:   "admin",
		Password:   "pass",
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	var fakeNow atomic.Int64
	fakeNow.Store(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC).UnixNano())
	client.renewInterval = 10 * time.Second
	client.nowFn = func() time.Time {
		return time.Unix(0, fakeNow.Add(int64(15*time.Second))).UTC()
	}

	err = client.SubscribeMotion(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "pullpoint renew") {
		t.Fatalf("expected SubscribeMotion to return pullpoint renew error, got %v", err)
	}
}

func TestRewriteEndpointURL(t *testing.T) {
	t.Parallel()

	client, err := NewClient(ClientConfig{Host: "192.0.2.10", Port: 2020})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "same host preserves camera-specified port",
			in:   "http://192.0.2.10:8080/onvif/events",
			want: "http://192.0.2.10:8080/onvif/events",
		},
		{
			name: "link-local 169.254.x.x rewritten to configured host:port",
			in:   "http://169.254.1.50:80/onvif/pullpoint/1",
			want: "http://192.0.2.10:2020/onvif/pullpoint/1",
		},
		{
			name: "loopback 127.0.0.1 rewritten to configured host:port",
			in:   "http://127.0.0.1/onvif/media",
			want: "http://192.0.2.10:2020/onvif/media",
		},
		{
			name: "wrong-subnet private IP rewritten to configured host:port",
			in:   "http://192.168.99.5:8080/onvif/ptz",
			want: "http://192.0.2.10:2020/onvif/ptz",
		},
		{
			name: "relative path resolved against configured endpoint",
			in:   "/onvif/pullpoint/relative",
			want: "http://192.0.2.10:2020/onvif/pullpoint/relative",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := client.rewriteEndpointURL(tc.in); got != tc.want {
				t.Fatalf("rewriteEndpointURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
