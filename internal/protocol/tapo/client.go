// Package tapo implements a pure-Go local HTTPS controller for TP-Link Tapo
// cameras supporting Auth V3 AES-128-CBC securePassthrough sessions, legacy
// stok fallback, PTZ motor and preset controls, privacy mask, LED, night
// vision, and reboot commands.
package tapo

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ghoti-cat/owl/internal/cryptoutil"
	"github.com/ghoti-cat/owl/internal/httputil"
)

const (
	defaultTapoPort    = 443
	defaultTapoUser    = "admin"
	defaultHTTPTimeout = 10 * time.Second
	maxTapoBodyBytes   = 2 << 20 // 2 MiB
	maxBodyDrainBytes  = 64 << 10

	errCodeUnsupported        = -40101
	errCodeThirdPartyDisabled = -40211
	errCodeSessionExpired     = -40401
	errCodeInvalidNonce       = -40413
)

// ErrAuthFailed indicates that Tapo camera authentication failed.
var ErrAuthFailed = errors.New("tapo authentication failed")

// ErrThirdPartyDisabled indicates the camera rejected local control with code
// -40211 (Third-Party Compatibility disabled or newer handshake required).
var ErrThirdPartyDisabled = errors.New("tapo third-party compatibility disabled or protocol unsupported")

// ErrUnsupported indicates the camera model does not support the requested command (-40101).
var ErrUnsupported = errors.New("tapo command unsupported by camera")

// APIError represents a non-zero error_code returned by the Tapo camera API.
type APIError struct {
	Method string
	Code   int
}

// Error implements the error interface.
func (e *APIError) Error() string {
	if e.Method != "" {
		return fmt.Sprintf("tapo api error on %s: code %d", e.Method, e.Code)
	}
	return fmt.Sprintf("tapo api error: code %d", e.Code)
}

// ClientConfig configures a local HTTPS TP-Link Tapo camera controller.
// Tapo HTTPS local control authenticates as username "admin" using the
// TP-Link account password (Password, or CloudPassword if Password is empty).
type ClientConfig struct {
	Host          string
	Port          int
	Username      string
	Password      string
	CloudPassword string
	HTTPClient    *http.Client
}

type sessionState struct {
	authenticated bool
	encrypted     bool
	stok          string
	cnonce        string
	passwordHash  string
	lsk           []byte
	ivb           []byte
	seq           int
}

// Client communicates with a TP-Link Tapo camera over local HTTPS.
type Client struct {
	baseURL    string
	hostHeader string
	username   string
	password   string
	httpClient *http.Client

	mu      sync.Mutex
	session sessionState
}

// NewClient creates a Tapo local HTTPS controller.
func NewClient(cfg ClientConfig) (*Client, error) {
	host := strings.TrimSpace(cfg.Host)
	if host == "" {
		return nil, errors.New("tapo client requires Host")
	}

	port := cfg.Port
	if port <= 0 {
		port = defaultTapoPort
	}

	username := strings.TrimSpace(cfg.Username)
	if username == "" {
		username = defaultTapoUser
	}

	hostPort := net.JoinHostPort(host, strconv.Itoa(port))
	baseURL := "https://" + hostPort

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		transport := &http.Transport{}
		if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
			transport = base.Clone()
		}
		transport.TLSClientConfig = &tls.Config{
			InsecureSkipVerify: true, // Tapo cameras serve self-signed local device certificates.
			MinVersion:         tls.VersionTLS12,
		}
		transport.TLSHandshakeTimeout = 10 * time.Second
		transport.IdleConnTimeout = 60 * time.Second
		transport.MaxIdleConns = 32
		transport.MaxIdleConnsPerHost = 4

		httpClient = &http.Client{
			Timeout:   defaultHTTPTimeout,
			Transport: transport,
		}
	}

	password := cfg.Password
	if password == "" {
		password = cfg.CloudPassword
	}

	return &Client{
		baseURL:    baseURL,
		hostHeader: hostPort,
		username:   username,
		password:   password,
		httpClient: httpClient,
	}, nil
}

type subRequest struct {
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

type subResponse struct {
	Method    string          `json:"method"`
	ErrorCode int             `json:"error_code"`
	Result    json.RawMessage `json:"result"`
}

type multipleRequestEnvelope struct {
	Method string `json:"method"`
	Params struct {
		Requests []subRequest `json:"requests"`
	} `json:"params"`
}

type multipleResponseEnvelope struct {
	ErrorCode int `json:"error_code"`
	Result    struct {
		Responses []subResponse `json:"responses"`
	} `json:"result"`
}

type securePassthroughRequest struct {
	Method string `json:"method"`
	Params struct {
		Request string `json:"request"`
	} `json:"params"`
}

type securePassthroughResponse struct {
	ErrorCode int `json:"error_code"`
	Result    struct {
		Response string `json:"response"`
	} `json:"result"`
}

func (c *Client) executeSingle(ctx context.Context, req subRequest) (subResponse, error) {
	responses, err := c.executeBatch(ctx, []subRequest{req})
	if err != nil {
		return subResponse{}, err
	}
	if len(responses) == 0 {
		return subResponse{}, fmt.Errorf("tapo empty response for %s", req.Method)
	}
	resp := responses[0]
	if resp.ErrorCode != 0 {
		apiErr := &APIError{Method: req.Method, Code: resp.ErrorCode}
		if resp.ErrorCode == errCodeUnsupported {
			return resp, fmt.Errorf("%w: %w", ErrUnsupported, apiErr)
		}
		return resp, apiErr
	}
	return resp, nil
}

// executeBatch runs a multipleRequest batch, authenticating if needed and
// re-authenticating once if the camera reports an expired session (-40401 / 401).
func (c *Client) executeBatch(ctx context.Context, requests []subRequest) ([]subResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	for attempt := range 2 {
		if !c.session.authenticated {
			if err := c.authenticateLocked(ctx); err != nil {
				return nil, err
			}
		}

		responses, expired, err := c.sendBatchLocked(ctx, requests)
		if expired && attempt == 0 {
			c.session = sessionState{}
			continue
		}
		if err != nil {
			return nil, err
		}
		return responses, nil
	}

	return nil, ErrAuthFailed
}

func (c *Client) sendBatchLocked(ctx context.Context, requests []subRequest) ([]subResponse, bool, error) {
	var multi multipleRequestEnvelope
	multi.Method = "multipleRequest"
	multi.Params.Requests = requests

	innerPayload, err := json.Marshal(multi)
	if err != nil {
		return nil, false, fmt.Errorf("marshal tapo request: %w", err)
	}

	endpoint := c.baseURL + "/stok=" + c.session.stok + "/ds"

	var rawBody []byte
	var extraHeaders map[string]string
	if c.session.encrypted {
		encStr, encErr := encryptAES128CBC(innerPayload, c.session.lsk, c.session.ivb)
		if encErr != nil {
			return nil, false, encErr
		}
		var wrapper securePassthroughRequest
		wrapper.Method = "securePassthrough"
		wrapper.Params.Request = encStr
		rawBody, err = json.Marshal(wrapper)
		if err != nil {
			return nil, false, fmt.Errorf("marshal securePassthrough: %w", err)
		}

		seq := c.session.seq
		c.session.seq++
		tag := computeTapoTag(c.session.passwordHash, c.session.cnonce, string(rawBody), seq)
		extraHeaders = map[string]string{
			"Seq":      strconv.Itoa(seq),
			"Tapo_tag": tag,
		}
	} else {
		rawBody = innerPayload
	}

	respBytes, statusCode, err := c.postJSON(ctx, endpoint, rawBody, extraHeaders)
	if err != nil {
		return nil, false, err
	}
	if statusCode == http.StatusUnauthorized {
		return nil, true, ErrAuthFailed
	}
	if statusCode < 200 || statusCode >= 300 {
		return nil, false, fmt.Errorf("tapo http error: status %d", statusCode)
	}

	innerRespBytes := respBytes
	if c.session.encrypted {
		var outer securePassthroughResponse
		if err := json.Unmarshal(respBytes, &outer); err != nil {
			return nil, false, fmt.Errorf("decode securePassthrough response: %w", err)
		}
		if isSessionExpiredCode(outer.ErrorCode) {
			return nil, true, &APIError{Method: "securePassthrough", Code: outer.ErrorCode}
		}
		if outer.ErrorCode != 0 {
			return nil, false, &APIError{Method: "securePassthrough", Code: outer.ErrorCode}
		}
		innerRespBytes, err = decryptAES128CBC(outer.Result.Response, c.session.lsk, c.session.ivb)
		if err != nil {
			return nil, false, fmt.Errorf("decrypt tapo response: %w", err)
		}
	}

	var multiResp multipleResponseEnvelope
	if err := json.Unmarshal(innerRespBytes, &multiResp); err != nil {
		return nil, false, fmt.Errorf("decode multipleRequest response: %w", err)
	}
	if isSessionExpiredCode(multiResp.ErrorCode) {
		return nil, true, &APIError{Method: "multipleRequest", Code: multiResp.ErrorCode}
	}
	if multiResp.ErrorCode != 0 {
		return nil, false, &APIError{Method: "multipleRequest", Code: multiResp.ErrorCode}
	}
	for _, r := range multiResp.Result.Responses {
		if isSessionExpiredCode(r.ErrorCode) {
			return nil, true, &APIError{Method: r.Method, Code: r.ErrorCode}
		}
	}

	return multiResp.Result.Responses, false, nil
}

func isSessionExpiredCode(code int) bool {
	return code == errCodeSessionExpired || code == errCodeInvalidNonce
}

type loginChallengeResponse struct {
	ErrorCode int `json:"error_code"`
	Result    struct {
		Data struct {
			Nonce         string `json:"nonce"`
			DeviceConfirm string `json:"device_confirm"`
		} `json:"data"`
	} `json:"result"`
}

type loginTokenResponse struct {
	ErrorCode int `json:"error_code"`
	Result    struct {
		Stok     string `json:"stok"`
		StartSeq int    `json:"start_seq"`
		Data     struct {
			Stok     string `json:"stok"`
			StartSeq int    `json:"start_seq"`
		} `json:"data"`
	} `json:"result"`
}

func (c *Client) authenticateLocked(ctx context.Context) error {
	cnonce := strings.ToUpper(cryptoutil.RandomHex(4))

	challengeReq := map[string]any{
		"method": "login",
		"params": map[string]any{
			"cnonce":       cnonce,
			"encrypt_type": "3",
			"username":     c.username,
		},
	}
	body, err := json.Marshal(challengeReq)
	if err != nil {
		return fmt.Errorf("marshal login challenge: %w", err)
	}

	respBytes, statusCode, err := c.postJSON(ctx, c.baseURL+"/", body, nil)
	if err != nil {
		return err
	}
	if statusCode < 200 || statusCode >= 300 {
		return fmt.Errorf("tapo login challenge http status %d", statusCode)
	}

	var challenge loginChallengeResponse
	if err := json.Unmarshal(respBytes, &challenge); err != nil {
		return fmt.Errorf("decode login challenge: %w", err)
	}
	if challenge.ErrorCode == errCodeThirdPartyDisabled {
		return fmt.Errorf("%w: %w", ErrThirdPartyDisabled, &APIError{Method: "login", Code: challenge.ErrorCode})
	}

	// Older firmware without encrypt_type 3 returns no nonce -> fallback to legacy stok login.
	if challenge.Result.Data.Nonce == "" {
		return c.authenticateLegacyLocked(ctx)
	}

	return c.authenticateEncryptedLocked(ctx, cnonce, challenge.Result.Data.Nonce, challenge.Result.Data.DeviceConfirm)
}

func (c *Client) authenticateEncryptedLocked(ctx context.Context, cnonce, nonce, deviceConfirm string) error {
	shaHash := cryptoutil.SHA256UpperHex(c.password)
	md5Hash := cryptoutil.MD5UpperHex(c.password)

	passwordHash := shaHash
	hashedKey, ok := verifyDeviceConfirm(deviceConfirm, cnonce, nonce, shaHash)
	if !ok {
		hashedKey, ok = verifyDeviceConfirm(deviceConfirm, cnonce, nonce, md5Hash)
		if !ok {
			return fmt.Errorf("%w: device_confirm verification failed", ErrAuthFailed)
		}
		passwordHash = md5Hash
	}

	digestPasswd := computeDigestPassword(passwordHash, cnonce, nonce)
	loginReq := map[string]any{
		"method": "login",
		"params": map[string]any{
			"cnonce":        cnonce,
			"digest_passwd": digestPasswd,
			"encrypt_type":  "3",
			"username":      c.username,
		},
	}
	body, err := json.Marshal(loginReq)
	if err != nil {
		return fmt.Errorf("marshal encrypted login: %w", err)
	}

	respBytes, statusCode, err := c.postJSON(ctx, c.baseURL+"/", body, nil)
	if err != nil {
		return err
	}
	if statusCode == http.StatusUnauthorized {
		return ErrAuthFailed
	}
	if statusCode < 200 || statusCode >= 300 {
		return fmt.Errorf("tapo login http status %d", statusCode)
	}

	var loginResp loginTokenResponse
	if err := json.Unmarshal(respBytes, &loginResp); err != nil {
		return fmt.Errorf("decode login response: %w", err)
	}
	if loginResp.ErrorCode != 0 {
		return fmt.Errorf("%w: code %d", ErrAuthFailed, loginResp.ErrorCode)
	}

	stok := loginResp.Result.Stok
	startSeq := loginResp.Result.StartSeq
	if stok == "" {
		stok = loginResp.Result.Data.Stok
		startSeq = loginResp.Result.Data.StartSeq
	}
	if stok == "" {
		return fmt.Errorf("%w: empty stok", ErrAuthFailed)
	}

	lsk, ivb := deriveSessionKeys(cnonce, nonce, hashedKey)
	c.session = sessionState{
		authenticated: true,
		encrypted:     true,
		stok:          stok,
		cnonce:        cnonce,
		passwordHash:  passwordHash,
		lsk:           lsk,
		ivb:           ivb,
		seq:           startSeq,
	}
	return nil
}

func (c *Client) authenticateLegacyLocked(ctx context.Context) error {
	loginReq := map[string]any{
		"method": "login",
		"params": map[string]any{
			"hashed":   true,
			"password": cryptoutil.MD5UpperHex(c.password),
			"username": c.username,
		},
	}
	body, err := json.Marshal(loginReq)
	if err != nil {
		return fmt.Errorf("marshal legacy login: %w", err)
	}

	respBytes, statusCode, err := c.postJSON(ctx, c.baseURL+"/", body, nil)
	if err != nil {
		return err
	}
	if statusCode == http.StatusUnauthorized {
		return ErrAuthFailed
	}
	if statusCode < 200 || statusCode >= 300 {
		return fmt.Errorf("tapo legacy login http status %d", statusCode)
	}

	var loginResp loginTokenResponse
	if err := json.Unmarshal(respBytes, &loginResp); err != nil {
		return fmt.Errorf("decode legacy login response: %w", err)
	}
	if loginResp.ErrorCode != 0 {
		return fmt.Errorf("%w: legacy code %d", ErrAuthFailed, loginResp.ErrorCode)
	}
	stok := loginResp.Result.Stok
	if stok == "" {
		stok = loginResp.Result.Data.Stok
	}
	if stok == "" {
		return fmt.Errorf("%w: empty legacy stok", ErrAuthFailed)
	}

	c.session = sessionState{
		authenticated: true,
		encrypted:     false,
		stok:          stok,
	}
	return nil
}

func (c *Client) postJSON(ctx context.Context, endpoint string, payload []byte, extraHeaders map[string]string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, 0, fmt.Errorf("create tapo request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Referer", c.baseURL)
	req.Host = c.hostHeader
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}

	resp, err := c.httpClient.Do(req) //nolint:bodyclose // closed by httputil.DrainAndClose
	if err != nil {
		return nil, 0, fmt.Errorf("send tapo request: %w", err)
	}
	defer httputil.DrainAndClose(resp.Body, maxBodyDrainBytes)

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxTapoBodyBytes))
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("read tapo response: %w", err)
	}
	return data, resp.StatusCode, nil
}
