package onvif

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ghoti-cat/owl/internal/httputil"
)

const (
	soap12EnvelopeNS   = "http://www.w3.org/2003/05/soap-envelope"
	maxSOAPBodyBytes   = 4 << 20 // 4 MiB
	maxBodyDrainBytes  = 64 << 10
	maxSOAPErrSnipSize = 512
	clockSyncCooldown  = 30 * time.Second
)

// ErrUnauthorized indicates that the camera rejected authentication credentials.
var ErrUnauthorized = errors.New("onvif unauthorized")

// SOAPFaultError represents a SOAP 1.1 or 1.2 fault returned by an ONVIF device.
type SOAPFaultError struct {
	Code    string
	Subcode string
	Reason  string
}

// Error implements the error interface.
func (e *SOAPFaultError) Error() string {
	if e.Subcode != "" {
		return fmt.Sprintf("onvif soap fault (%s / %s): %s", e.Code, e.Subcode, e.Reason)
	}
	if e.Code != "" {
		return fmt.Sprintf("onvif soap fault (%s): %s", e.Code, e.Reason)
	}
	return fmt.Sprintf("onvif soap fault: %s", e.Reason)
}

type soapFaultEnvelope struct {
	Body struct {
		Fault *soapFault `xml:"Fault"`
	} `xml:"Body"`
}

type soapFault struct {
	// SOAP 1.2 fields.
	Code struct {
		Value   string `xml:"Value"`
		Subcode struct {
			Value string `xml:"Value"`
		} `xml:"Subcode"`
	} `xml:"Code"`
	Reason struct {
		Text string `xml:"Text"`
	} `xml:"Reason"`
	// SOAP 1.1 fallback fields.
	FaultCode   string `xml:"faultcode"`
	FaultString string `xml:"faultstring"`
}

func (f *soapFault) toError() *SOAPFaultError {
	code := strings.TrimSpace(f.Code.Value)
	subcode := strings.TrimSpace(f.Code.Subcode.Value)
	reason := strings.TrimSpace(f.Reason.Text)
	if code == "" {
		code = strings.TrimSpace(f.FaultCode)
	}
	if reason == "" {
		reason = strings.TrimSpace(f.FaultString)
	}
	return &SOAPFaultError{
		Code:    code,
		Subcode: subcode,
		Reason:  reason,
	}
}

func buildSOAPEnvelope(headerXML, bodyXML string) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
	b.WriteString(`<s:Envelope xmlns:s="` + soap12EnvelopeNS + `">`)
	b.WriteString(headerXML)
	b.WriteString(`<s:Body>`)
	b.WriteString(bodyXML)
	b.WriteString(`</s:Body>`)
	b.WriteString(`</s:Envelope>`)
	return []byte(b.String())
}

// callSOAP posts a SOAP 1.2 request with WS-Security UsernameToken; HTTP 401
// Digest (MD5/SHA-256) and Basic challenges are handled and cached by the
// client's httputil.NewDigestOrBasicTransport. If an authenticated request
// fails due to camera clock drift (HTTP 400/401 or WS-Security SOAP fault),
// it queries GetSystemDateAndTime and retries once with the updated clock offset.
func (c *Client) callSOAP(ctx context.Context, endpoint, action, bodyXML string, out any) error {
	return c.callSOAPWithHeader(ctx, endpoint, action, "", bodyXML, out)
}

func (c *Client) callSOAPWithHeader(ctx context.Context, endpoint, action, extraHeaderXML, bodyXML string, out any) error {
	respBody, err := c.callSOAPRawWithOptions(ctx, endpoint, action, extraHeaderXML, bodyXML, true)
	if err != nil {
		return err
	}
	if out != nil {
		if err := xml.Unmarshal(respBody, out); err != nil {
			return fmt.Errorf("decode onvif soap response: %w", err)
		}
	}
	return nil
}

func (c *Client) callSOAPUnauthenticated(ctx context.Context, endpoint, action, bodyXML string, out any) error {
	respBody, err := c.callSOAPRawWithOptions(ctx, endpoint, action, "", bodyXML, false)
	if err != nil {
		return err
	}
	if out != nil {
		if err := xml.Unmarshal(respBody, out); err != nil {
			return fmt.Errorf("decode onvif soap response: %w", err)
		}
	}
	return nil
}

func (c *Client) callSOAPRawWithOptions(ctx context.Context, endpoint, action, extraHeaderXML, bodyXML string, allowAuth bool) ([]byte, error) {
	respBody, statusCode, fault, err := c.executeSOAPAttempt(ctx, endpoint, action, extraHeaderXML, bodyXML, allowAuth)
	if err == nil {
		return respBody, nil
	}

	if allowAuth && c.username != "" && ctx.Err() == nil && isClockDriftAuthFailure(statusCode, fault) && !c.recentlySyncedClock() {
		if _, syncErr := c.SyncSystemDateAndTime(ctx); syncErr == nil {
			retryBody, _, _, retryErr := c.executeSOAPAttempt(ctx, endpoint, action, extraHeaderXML, bodyXML, true)
			return retryBody, retryErr
		}
	}

	return nil, err
}

func (c *Client) executeSOAPAttempt(ctx context.Context, endpoint, action, extraHeaderXML, bodyXML string, allowAuth bool) ([]byte, int, *SOAPFaultError, error) {
	var (
		headerXML string
		err       error
	)
	if allowAuth {
		createdAt := c.now().UTC().Add(c.ClockOffset())
		headerXML, err = buildSOAPHeader(c.username, c.password, createdAt, extraHeaderXML)
	} else {
		headerXML, err = buildSOAPHeader("", "", time.Time{}, extraHeaderXML)
	}
	if err != nil {
		return nil, 0, nil, err
	}
	payload := buildSOAPEnvelope(headerXML, bodyXML)

	respBody, statusCode, err := c.doSOAPRequest(ctx, endpoint, action, payload)
	if err != nil {
		return nil, statusCode, nil, err
	}

	if statusCode == http.StatusUnauthorized {
		return nil, statusCode, nil, fmt.Errorf("%w: http status %d", ErrUnauthorized, statusCode)
	}

	if fault := extractSOAPFault(respBody); fault != nil {
		return nil, statusCode, fault, fault
	}

	if statusCode < 200 || statusCode >= 300 {
		snippet := httputil.ReadErrorSnippet(bytes.NewReader(respBody), maxSOAPErrSnipSize)
		if snippet != "" {
			return nil, statusCode, nil, fmt.Errorf("onvif http error: status %d: %s", statusCode, snippet)
		}
		return nil, statusCode, nil, fmt.Errorf("onvif http error: status %d", statusCode)
	}

	return respBody, statusCode, nil, nil
}

func isClockDriftAuthFailure(statusCode int, fault *SOAPFaultError) bool {
	if statusCode == http.StatusBadRequest || statusCode == http.StatusUnauthorized {
		return true
	}
	if fault == nil {
		return false
	}
	combined := strings.ToLower(fault.Code + " " + fault.Subcode + " " + fault.Reason)
	for _, needle := range []string{
		"notauthorized",
		"failedauthentication",
		"invalidsecurity",
		"securitytoken",
	} {
		if strings.Contains(combined, needle) {
			return true
		}
	}
	return false
}

func (c *Client) doSOAPRequest(
	ctx context.Context,
	endpoint, action string,
	payload []byte,
) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, 0, fmt.Errorf("create soap request: %w", err)
	}

	contentType := `application/soap+xml; charset=utf-8`
	if action != "" {
		contentType += `; action="` + action + `"`
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/soap+xml, text/xml")

	resp, err := c.httpClient.Do(req) //nolint:bodyclose // closed by httputil.DrainAndClose
	if err != nil {
		return nil, 0, fmt.Errorf("send soap request: %w", err)
	}
	defer httputil.DrainAndClose(resp.Body, maxBodyDrainBytes)

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSOAPBodyBytes))
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("read soap response: %w", err)
	}

	return body, resp.StatusCode, nil
}

func extractSOAPFault(body []byte) *SOAPFaultError {
	if len(body) == 0 {
		return nil
	}
	var env soapFaultEnvelope
	if xml.Unmarshal(body, &env) == nil && env.Body.Fault != nil {
		return env.Body.Fault.toError()
	}
	return nil
}

func (c *Client) now() time.Time {
	if c.nowFn != nil {
		return c.nowFn()
	}
	return time.Now()
}
