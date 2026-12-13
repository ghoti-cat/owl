package onvif

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ghoti-cat/owl/internal/cryptoutil"
)

const (
	wsseNamespace         = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd"
	wsuNamespace          = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd"
	wssePasswordDigestURI = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-username-token-profile-1.0#PasswordDigest"
	wsseBase64EncodingURI = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-soap-message-security-1.0#Base64Binary"
)

// buildSOAPHeader builds a SOAP <s:Header> containing an optional WS-Security
// UsernameToken (stamped with createdAt) and any extra header XML elements
// (such as WS-Addressing ReferenceParameters).
func buildSOAPHeader(username, password string, createdAt time.Time, extraHeaderXML string) (string, error) {
	extra := strings.TrimSpace(extraHeaderXML)
	if username == "" && extra == "" {
		return "", nil
	}

	var b strings.Builder
	b.WriteString(`<s:Header>`)
	if username != "" {
		wsse, err := buildWSSecurityElement(username, password, createdAt)
		if err != nil {
			return "", err
		}
		b.WriteString(wsse)
	}
	if extra != "" {
		b.WriteString(extra)
	}
	b.WriteString(`</s:Header>`)
	return b.String(), nil
}

// buildWSSecurityElement builds a WS-Security UsernameToken XML element with
// PasswordDigest = Base64(SHA1(rawNonce + createdUTC + password)).
func buildWSSecurityElement(username, password string, createdAt time.Time) (string, error) {
	rawNonce := cryptoutil.RandomBytes(16)
	created := createdAt.UTC().Format("2006-01-02T15:04:05.000Z")

	h := sha1.New()
	_, _ = h.Write(rawNonce)
	_, _ = io.WriteString(h, created)
	_, _ = io.WriteString(h, password)
	digest := base64.StdEncoding.EncodeToString(h.Sum(nil))
	nonceB64 := base64.StdEncoding.EncodeToString(rawNonce)

	escapedUser, err := escapeXML(username)
	if err != nil {
		return "", fmt.Errorf("escape ws-security username: %w", err)
	}

	var b strings.Builder
	b.WriteString(`<wsse:Security s:mustUnderstand="1" xmlns:wsse="` + wsseNamespace + `" xmlns:wsu="` + wsuNamespace + `">`)
	b.WriteString(`<wsse:UsernameToken>`)
	b.WriteString(`<wsse:Username>` + escapedUser + `</wsse:Username>`)
	b.WriteString(`<wsse:Password Type="` + wssePasswordDigestURI + `">` + digest + `</wsse:Password>`)
	b.WriteString(`<wsse:Nonce EncodingType="` + wsseBase64EncodingURI + `">` + nonceB64 + `</wsse:Nonce>`)
	b.WriteString(`<wsu:Created>` + created + `</wsu:Created>`)
	b.WriteString(`</wsse:UsernameToken>`)
	b.WriteString(`</wsse:Security>`)
	return b.String(), nil
}

func escapeXML(s string) (string, error) {
	var b strings.Builder
	if err := xml.EscapeText(&b, []byte(s)); err != nil {
		return "", err
	}
	return b.String(), nil
}
