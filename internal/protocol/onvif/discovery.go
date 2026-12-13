package onvif

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	wsDiscoveryAddr          = "239.255.255.250:3702"
	defaultDiscoveryTimeout  = 3 * time.Second
	discoveryReadBufferBytes = 65536
	onvifScopeNamePrefix     = "onvif://www.onvif.org/name/"
	onvifScopeHardwarePrefix = "onvif://www.onvif.org/hardware/"
)

// DiscoveredDevice describes an ONVIF device found via WS-Discovery.
type DiscoveredDevice struct {
	Endpoint string
	Host     string
	Port     int
	Name     string
	Types    string
	Scopes   string
}

type probeMatchEnvelope struct {
	Body struct {
		ProbeMatches struct {
			Matches []probeMatch `xml:"ProbeMatch"`
		} `xml:"ProbeMatches"`
	} `xml:"Body"`
}

type probeMatch struct {
	Types  string `xml:"Types"`
	Scopes string `xml:"Scopes"`
	XAddrs string `xml:"XAddrs"`
}

// Discover broadcasts a WS-Discovery Probe to 239.255.255.250:3702 and returns
// deduplicated ONVIF devices that reply before timeout or context cancellation.
func Discover(ctx context.Context, timeout time.Duration) ([]DiscoveredDevice, error) {
	return DiscoverAt(ctx, wsDiscoveryAddr, timeout)
}

// DiscoverAt sends a WS-Discovery Probe to targetAddr (e.g. "239.255.255.250:3702"
// or a localhost UDP responder in tests) and collects deduplicated ProbeMatches.
func DiscoverAt(ctx context.Context, targetAddr string, timeout time.Duration) ([]DiscoveredDevice, error) {
	if timeout <= 0 {
		timeout = defaultDiscoveryTimeout
	}

	target, err := net.ResolveUDPAddr("udp", targetAddr)
	if err != nil {
		return nil, fmt.Errorf("resolve discovery target %q: %w", targetAddr, err)
	}

	network := "udp4"
	if target.IP != nil && target.IP.To4() == nil {
		network = "udp6"
	}

	conn, err := net.ListenUDP(network, &net.UDPAddr{Port: 0})
	if err != nil {
		return nil, fmt.Errorf("open discovery udp socket: %w", err)
	}
	defer func() {
		_ = conn.Close()
	}()

	probe := buildDiscoveryProbe(uuid.NewString())
	if _, err := conn.WriteToUDP(probe, target); err != nil {
		return nil, fmt.Errorf("send ws-discovery probe: %w", err)
	}

	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	if err := conn.SetReadDeadline(deadline); err != nil {
		return nil, fmt.Errorf("set discovery read deadline: %w", err)
	}

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.SetReadDeadline(time.Now())
		case <-done:
		}
	}()

	return collectProbeMatches(ctx, conn)
}

func collectProbeMatches(ctx context.Context, conn *net.UDPConn) ([]DiscoveredDevice, error) {
	seen := make(map[string]struct{})
	var devices []DiscoveredDevice
	buf := make([]byte, discoveryReadBufferBytes)

	for {
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil {
				return sortDiscovered(devices), ctx.Err()
			}
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				return sortDiscovered(devices), nil
			}
			return sortDiscovered(devices), fmt.Errorf("read discovery response: %w", err)
		}

		for _, dev := range parseProbeMatches(buf[:n]) {
			if _, exists := seen[dev.Endpoint]; exists {
				continue
			}
			seen[dev.Endpoint] = struct{}{}
			devices = append(devices, dev)
		}
	}
}

func sortDiscovered(devices []DiscoveredDevice) []DiscoveredDevice {
	slices.SortFunc(devices, func(a, b DiscoveredDevice) int {
		return strings.Compare(a.Endpoint, b.Endpoint)
	})
	return devices
}

func buildDiscoveryProbe(messageID string) []byte {
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>` +
		`<e:Envelope xmlns:e="http://www.w3.org/2003/05/soap-envelope"` +
		` xmlns:w="http://schemas.xmlsoap.org/ws/2004/08/addressing"` +
		` xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery"` +
		` xmlns:dn="http://www.onvif.org/ver10/network/wsdl">` +
		`<e:Header>` +
		`<w:MessageID>uuid:` + messageID + `</w:MessageID>` +
		`<w:To e:mustUnderstand="true">urn:schemas-xmlsoap-org:ws:2005:04:discovery</w:To>` +
		`<w:Action a:mustUnderstand="true" xmlns:a="http://www.w3.org/2003/05/soap-envelope">http://schemas.xmlsoap.org/ws/2005/04/discovery/Probe</w:Action>` +
		`</e:Header>` +
		`<e:Body><d:Probe><d:Types>dn:NetworkVideoTransmitter</d:Types></d:Probe></e:Body>` +
		`</e:Envelope>`)
}

func parseProbeMatches(packet []byte) []DiscoveredDevice {
	var env probeMatchEnvelope
	if err := xml.Unmarshal(packet, &env); err != nil {
		return nil
	}

	var out []DiscoveredDevice
	for _, match := range env.Body.ProbeMatches.Matches {
		types := normalizeWhitespace(match.Types)
		scopes := normalizeWhitespace(match.Scopes)
		name := extractDeviceName(scopes)

		for rawAddr := range strings.FieldsSeq(match.XAddrs) {
			u, err := url.Parse(rawAddr)
			if err != nil || u.Host == "" {
				continue
			}
			port := parseURLPort(u)
			out = append(out, DiscoveredDevice{
				Endpoint: u.String(),
				Host:     u.Hostname(),
				Port:     port,
				Name:     name,
				Types:    types,
				Scopes:   scopes,
			})
		}
	}
	return out
}

func parseURLPort(u *url.URL) int {
	if p := u.Port(); p != "" {
		if port, err := strconv.Atoi(p); err == nil && port > 0 {
			return port
		}
	}
	if strings.EqualFold(u.Scheme, "https") {
		return 443
	}
	return 80
}

func extractDeviceName(scopes string) string {
	var fallback string
	for scope := range strings.FieldsSeq(scopes) {
		if raw, ok := strings.CutPrefix(scope, onvifScopeNamePrefix); ok {
			if decoded, err := url.PathUnescape(raw); err == nil && decoded != "" {
				return decoded
			}
			if raw != "" {
				return raw
			}
		}
		if fallback == "" {
			if raw, ok := strings.CutPrefix(scope, onvifScopeHardwarePrefix); ok {
				if decoded, err := url.PathUnescape(raw); err == nil && decoded != "" {
					fallback = decoded
				} else if raw != "" {
					fallback = raw
				}
			}
		}
	}
	return fallback
}

func normalizeWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
