// Package onvif implements a pure-Go ONVIF Profile S/T camera client supporting
// WS-Discovery, WS-Security UsernameToken and HTTP Digest/Basic authentication,
// device/media probing, PTZ control, and PullPoint motion event subscriptions.
package onvif

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ghoti-cat/owl/internal/httputil"
)

const (
	defaultHTTPTimeout = 15 * time.Second
	defaultONVIFPort   = 80

	nsDevice = "http://www.onvif.org/ver10/device/wsdl"
	nsMedia  = "http://www.onvif.org/ver10/media/wsdl"
	nsPTZ    = "http://www.onvif.org/ver20/ptz/wsdl"
	nsEvents = "http://www.onvif.org/ver10/events/wsdl"
	nsSchema = "http://www.onvif.org/ver10/schema"
)

// ClientConfig configures an ONVIF Profile S/T client.
type ClientConfig struct {
	Host       string
	Port       int
	Endpoint   string
	Username   string
	Password   string
	HTTPClient *http.Client
}

// DeviceProfile describes an ONVIF media profile with resolved URIs.
type DeviceProfile struct {
	Token         string
	Name          string
	VideoEncoding string
	Width         int
	Height        int
	StreamURI     string
	SnapshotURI   string
}

// ProbeResult summarizes device metadata, media profiles, and capabilities.
type ProbeResult struct {
	Manufacturer    string
	Model           string
	FirmwareVersion string
	SerialNumber    string
	Profiles        []DeviceProfile
	MainStreamURI   string
	SubStreamURI    string
	SnapshotURI     string
	HasPTZ          bool
	HasEvents       bool
}

// Client communicates with an ONVIF-compatible IP camera over SOAP/HTTP.
type Client struct {
	deviceEndpoint string
	username       string
	password       string
	httpClient     *http.Client
	nowFn          func() time.Time
	renewInterval  time.Duration

	clockOffsetNano atomic.Int64
	clockSyncedAt   atomic.Int64

	mu        sync.RWMutex
	resolved  bool
	mediaURL  string
	ptzURL    string
	eventsURL string
}

// NewClient constructs a new ONVIF Client from cfg.
func NewClient(cfg ClientConfig) (*Client, error) {
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		host := strings.TrimSpace(cfg.Host)
		if host == "" {
			return nil, errors.New("onvif client requires Host or Endpoint")
		}
		port := cfg.Port
		if port <= 0 {
			port = defaultONVIFPort
		}
		endpoint = "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + "/onvif/device_service"
	}

	var httpClient http.Client
	if cfg.HTTPClient != nil {
		httpClient = *cfg.HTTPClient
	} else {
		httpClient = http.Client{Timeout: defaultHTTPTimeout}
	}
	if cfg.Username != "" || cfg.Password != "" {
		httpClient.Transport = httputil.NewDigestOrBasicTransport(httpClient.Transport, cfg.Username, cfg.Password)
	}

	return &Client{
		deviceEndpoint: endpoint,
		username:       cfg.Username,
		password:       cfg.Password,
		httpClient:     &httpClient,
	}, nil
}

// Endpoint returns the configured ONVIF device service URL.
func (c *Client) Endpoint() string {
	return c.deviceEndpoint
}

// ClockOffset returns the last measured difference between the camera's UTC
// clock and the local host clock (cameraUTC - hostUTC).
func (c *Client) ClockOffset() time.Duration {
	return time.Duration(c.clockOffsetNano.Load())
}

func (c *Client) recentlySyncedClock() bool {
	last := c.clockSyncedAt.Load()
	if last == 0 {
		return false
	}
	elapsed := c.now().UTC().Sub(time.Unix(0, last).UTC())
	return elapsed >= 0 && elapsed < clockSyncCooldown
}

type onvifDateTime struct {
	Time struct {
		Hour   int `xml:"Hour"`
		Minute int `xml:"Minute"`
		Second int `xml:"Second"`
	} `xml:"Time"`
	Date struct {
		Year  int `xml:"Year"`
		Month int `xml:"Month"`
		Day   int `xml:"Day"`
	} `xml:"Date"`
}

func parseONVIFDateTime(dt *onvifDateTime) (time.Time, bool) {
	if dt == nil {
		return time.Time{}, false
	}
	if dt.Date.Year < 1970 || dt.Date.Month < 1 || dt.Date.Month > 12 || dt.Date.Day < 1 || dt.Date.Day > 31 {
		return time.Time{}, false
	}
	if dt.Time.Hour < 0 || dt.Time.Hour > 23 || dt.Time.Minute < 0 || dt.Time.Minute > 59 || dt.Time.Second < 0 || dt.Time.Second > 60 {
		return time.Time{}, false
	}
	return time.Date(
		dt.Date.Year, time.Month(dt.Date.Month), dt.Date.Day,
		dt.Time.Hour, dt.Time.Minute, dt.Time.Second, 0, time.UTC,
	), true
}

type getSystemDateAndTimeEnvelope struct {
	Body struct {
		Response struct {
			SystemDateAndTime struct {
				UTCDateTime   *onvifDateTime `xml:"UTCDateTime"`
				LocalDateTime *onvifDateTime `xml:"LocalDateTime"`
			} `xml:"SystemDateAndTime"`
		} `xml:"GetSystemDateAndTimeResponse"`
	} `xml:"Body"`
}

// SyncSystemDateAndTime queries the unauthenticated ONVIF GetSystemDateAndTime
// device operation to measure camera clock skew relative to the local host and
// stores the resulting offset for WS-Security UsernameToken timestamps and
// PullPoint event timestamp normalization.
func (c *Client) SyncSystemDateAndTime(ctx context.Context) (time.Duration, error) {
	body := `<tds:GetSystemDateAndTime xmlns:tds="` + nsDevice + `"/>`
	var resp getSystemDateAndTimeEnvelope
	err := c.callSOAPUnauthenticated(ctx, c.deviceEndpoint, nsDevice+"/GetSystemDateAndTime", body, &resp)
	if ctx.Err() == nil {
		c.clockSyncedAt.Store(c.now().UTC().UnixNano())
	}
	if err != nil {
		return 0, err
	}

	sdt := resp.Body.Response.SystemDateAndTime
	camTime, ok := parseONVIFDateTime(sdt.UTCDateTime)
	if !ok {
		camTime, ok = parseONVIFDateTime(sdt.LocalDateTime)
	}
	if !ok {
		return 0, errors.New("onvif GetSystemDateAndTime returned no valid UTCDateTime or LocalDateTime")
	}

	offset := camTime.Sub(c.now().UTC())
	c.clockOffsetNano.Store(int64(offset))
	return offset, nil
}

// rewriteEndpointURL normalizes camera-advertised service XAddrs and PullPoint
// SubscriptionReference addresses against the client's configured endpoint.
// Same-host addresses preserve the camera-specified port; mismatched hosts are
// rewritten to the configured host (and configured host:port when the camera
// advertises an unreachable loopback, link-local, or wrong-subnet private IP).
func (c *Client) rewriteEndpointURL(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	baseURL, err := url.Parse(c.deviceEndpoint)
	if err != nil || baseURL.Host == "" {
		return trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	if u.Host == "" {
		return baseURL.ResolveReference(u).String()
	}
	if u.Scheme == "" {
		u.Scheme = baseURL.Scheme
	}

	baseHost := baseURL.Hostname()
	advHost := u.Hostname()
	if strings.EqualFold(advHost, baseHost) {
		return u.String()
	}

	if isUnreachableOrPrivateHost(advHost) {
		u.Host = baseURL.Host
		return u.String()
	}

	advPort := u.Port()
	if advPort != "" && advPort != "80" && advPort != "443" {
		u.Host = net.JoinHostPort(baseHost, advPort)
	} else {
		u.Host = baseURL.Host
	}
	return u.String()
}

func isUnreachableOrPrivateHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return addr.IsLoopback() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsUnspecified() ||
		addr.IsPrivate()
}

type serviceEndpoints struct {
	media  string
	ptz    string
	events string
}

// Probe resolves ONVIF service endpoints, device info, media profiles, RTSP
// stream URIs, and snapshot URIs.
func (c *Client) Probe(ctx context.Context) (ProbeResult, error) {
	// Proactively measure camera clock drift (non-fatal if unsupported) so
	// offline cameras booted at 1970/2000 accept WS-Security on the first call.
	_, _ = c.SyncSystemDateAndTime(ctx)

	endpoints, err := c.resolveServices(ctx)
	if err != nil {
		return ProbeResult{}, err
	}

	info, err := c.getDeviceInformation(ctx)
	if err != nil {
		return ProbeResult{}, err
	}

	mediaURL := endpoints.media
	if mediaURL == "" {
		mediaURL = c.deviceEndpoint
	}

	profiles, err := c.getProfiles(ctx, mediaURL)
	if err != nil {
		return ProbeResult{}, err
	}

	for i := range profiles {
		if uri, uriErr := c.getStreamURI(ctx, mediaURL, profiles[i].Token); uriErr == nil {
			profiles[i].StreamURI = uri
		}
		if snap, snapErr := c.getSnapshotURI(ctx, mediaURL, profiles[i].Token); snapErr == nil {
			profiles[i].SnapshotURI = snap
		}
	}

	mainURI, subURI, snapURI := selectProfileURIs(profiles)

	return ProbeResult{
		Manufacturer:    info.Manufacturer,
		Model:           info.Model,
		FirmwareVersion: info.FirmwareVersion,
		SerialNumber:    info.SerialNumber,
		Profiles:        profiles,
		MainStreamURI:   mainURI,
		SubStreamURI:    subURI,
		SnapshotURI:     snapURI,
		HasPTZ:          endpoints.ptz != "",
		HasEvents:       endpoints.events != "",
	}, nil
}

func selectProfileURIs(profiles []DeviceProfile) (mainURI, subURI, snapURI string) {
	if len(profiles) == 0 {
		return "", "", ""
	}

	ranked := make([]int, len(profiles))
	for i := range profiles {
		ranked[i] = i
	}
	slices.SortStableFunc(ranked, func(a, b int) int {
		prioA := videoEncodingPriority(profiles[a].VideoEncoding)
		prioB := videoEncodingPriority(profiles[b].VideoEncoding)
		if prioA != prioB {
			if prioA > prioB {
				return -1
			}
			return 1
		}
		areaA := profiles[a].Width * profiles[a].Height
		areaB := profiles[b].Width * profiles[b].Height
		if areaA > areaB {
			return -1
		}
		if areaA < areaB {
			return 1
		}
		return 0
	})

	for _, idx := range ranked {
		p := profiles[idx]
		if p.StreamURI != "" {
			if mainURI == "" {
				mainURI = p.StreamURI
			} else if subURI == "" {
				subURI = p.StreamURI
			}
		}
		if snapURI == "" && p.SnapshotURI != "" {
			snapURI = p.SnapshotURI
		}
	}
	return mainURI, subURI, snapURI
}

func videoEncodingPriority(encoding string) int {
	switch strings.ToUpper(strings.TrimSpace(encoding)) {
	case "H264", "H265", "HEVC", "MPEG4":
		return 2
	case "JPEG", "MJPEG":
		return 0
	default:
		return 1
	}
}

func (c *Client) ensureServices(ctx context.Context) (serviceEndpoints, error) {
	c.mu.RLock()
	if c.resolved {
		ep := serviceEndpoints{
			media:  c.mediaURL,
			ptz:    c.ptzURL,
			events: c.eventsURL,
		}
		c.mu.RUnlock()
		return ep, nil
	}
	c.mu.RUnlock()

	return c.resolveServices(ctx)
}

func (c *Client) resolveServices(ctx context.Context) (serviceEndpoints, error) {
	ep, capErr := c.getCapabilities(ctx)

	if capErr != nil || ep.media == "" || ep.ptz == "" || ep.events == "" {
		svcEp, svcErr := c.getServices(ctx)
		if svcErr == nil {
			if ep.media == "" {
				ep.media = svcEp.media
			}
			if ep.ptz == "" {
				ep.ptz = svcEp.ptz
			}
			if ep.events == "" {
				ep.events = svcEp.events
			}
		} else if capErr != nil {
			return serviceEndpoints{}, fmt.Errorf("resolve onvif services: %w", capErr)
		}
	}

	ep.media = c.rewriteEndpointURL(ep.media)
	ep.ptz = c.rewriteEndpointURL(ep.ptz)
	ep.events = c.rewriteEndpointURL(ep.events)

	c.mu.Lock()
	c.resolved = true
	c.mediaURL = ep.media
	c.ptzURL = ep.ptz
	c.eventsURL = ep.events
	c.mu.Unlock()

	return ep, nil
}

type getCapabilitiesEnvelope struct {
	Body struct {
		Response struct {
			Capabilities struct {
				Media struct {
					XAddr string `xml:"XAddr"`
				} `xml:"Media"`
				PTZ struct {
					XAddr string `xml:"XAddr"`
				} `xml:"PTZ"`
				Events struct {
					XAddr string `xml:"XAddr"`
				} `xml:"Events"`
			} `xml:"Capabilities"`
		} `xml:"GetCapabilitiesResponse"`
	} `xml:"Body"`
}

func (c *Client) getCapabilities(ctx context.Context) (serviceEndpoints, error) {
	body := `<tds:GetCapabilities xmlns:tds="` + nsDevice + `"><tds:Category>All</tds:Category></tds:GetCapabilities>`
	var resp getCapabilitiesEnvelope
	if err := c.callSOAP(ctx, c.deviceEndpoint, nsDevice+"/GetCapabilities", body, &resp); err != nil {
		return serviceEndpoints{}, err
	}
	caps := resp.Body.Response.Capabilities
	return serviceEndpoints{
		media:  strings.TrimSpace(caps.Media.XAddr),
		ptz:    strings.TrimSpace(caps.PTZ.XAddr),
		events: strings.TrimSpace(caps.Events.XAddr),
	}, nil
}

type getServicesEnvelope struct {
	Body struct {
		Response struct {
			Services []struct {
				Namespace string `xml:"Namespace"`
				XAddr     string `xml:"XAddr"`
			} `xml:"Service"`
		} `xml:"GetServicesResponse"`
	} `xml:"Body"`
}

func (c *Client) getServices(ctx context.Context) (serviceEndpoints, error) {
	body := `<tds:GetServices xmlns:tds="` + nsDevice + `"><tds:IncludeCapability>false</tds:IncludeCapability></tds:GetServices>`
	var resp getServicesEnvelope
	if err := c.callSOAP(ctx, c.deviceEndpoint, nsDevice+"/GetServices", body, &resp); err != nil {
		return serviceEndpoints{}, err
	}
	var ep serviceEndpoints
	for _, svc := range resp.Body.Response.Services {
		xaddr := strings.TrimSpace(svc.XAddr)
		if xaddr == "" {
			continue
		}
		ns := strings.ToLower(strings.TrimSpace(svc.Namespace))
		switch {
		case strings.Contains(ns, "/media/") && ep.media == "":
			ep.media = xaddr
		case strings.Contains(ns, "/ptz/") && ep.ptz == "":
			ep.ptz = xaddr
		case strings.Contains(ns, "/events/") && ep.events == "":
			ep.events = xaddr
		}
	}
	return ep, nil
}

type getDeviceInfoEnvelope struct {
	Body struct {
		Response struct {
			Manufacturer    string `xml:"Manufacturer"`
			Model           string `xml:"Model"`
			FirmwareVersion string `xml:"FirmwareVersion"`
			SerialNumber    string `xml:"SerialNumber"`
		} `xml:"GetDeviceInformationResponse"`
	} `xml:"Body"`
}

type deviceInfo struct {
	Manufacturer    string
	Model           string
	FirmwareVersion string
	SerialNumber    string
}

func (c *Client) getDeviceInformation(ctx context.Context) (deviceInfo, error) {
	body := `<tds:GetDeviceInformation xmlns:tds="` + nsDevice + `"/>`
	var resp getDeviceInfoEnvelope
	if err := c.callSOAP(ctx, c.deviceEndpoint, nsDevice+"/GetDeviceInformation", body, &resp); err != nil {
		return deviceInfo{}, err
	}
	r := resp.Body.Response
	return deviceInfo{
		Manufacturer:    strings.TrimSpace(r.Manufacturer),
		Model:           strings.TrimSpace(r.Model),
		FirmwareVersion: strings.TrimSpace(r.FirmwareVersion),
		SerialNumber:    strings.TrimSpace(r.SerialNumber),
	}, nil
}

type getProfilesEnvelope struct {
	Body struct {
		Response struct {
			Profiles []struct {
				Token string `xml:"token,attr"`
				Name  string `xml:"Name"`
				Video struct {
					Encoding   string `xml:"Encoding"`
					Resolution struct {
						Width  int `xml:"Width"`
						Height int `xml:"Height"`
					} `xml:"Resolution"`
				} `xml:"VideoEncoderConfiguration"`
			} `xml:"Profiles"`
		} `xml:"GetProfilesResponse"`
	} `xml:"Body"`
}

func (c *Client) getProfiles(ctx context.Context, mediaURL string) ([]DeviceProfile, error) {
	body := `<trt:GetProfiles xmlns:trt="` + nsMedia + `"/>`
	var resp getProfilesEnvelope
	if err := c.callSOAP(ctx, mediaURL, nsMedia+"/GetProfiles", body, &resp); err != nil {
		return nil, err
	}

	profiles := make([]DeviceProfile, 0, len(resp.Body.Response.Profiles))
	for _, p := range resp.Body.Response.Profiles {
		profiles = append(profiles, DeviceProfile{
			Token:         strings.TrimSpace(p.Token),
			Name:          strings.TrimSpace(p.Name),
			VideoEncoding: strings.TrimSpace(p.Video.Encoding),
			Width:         p.Video.Resolution.Width,
			Height:        p.Video.Resolution.Height,
		})
	}
	return profiles, nil
}

type getStreamURIEnvelope struct {
	Body struct {
		Response struct {
			MediaURI struct {
				URI string `xml:"Uri"`
			} `xml:"MediaUri"`
		} `xml:"GetStreamUriResponse"`
	} `xml:"Body"`
}

func (c *Client) getStreamURI(ctx context.Context, mediaURL, profileToken string) (string, error) {
	escapedToken, err := escapeXML(profileToken)
	if err != nil {
		return "", err
	}
	body := `<trt:GetStreamUri xmlns:trt="` + nsMedia + `" xmlns:tt="` + nsSchema + `">` +
		`<trt:StreamSetup>` +
		`<tt:Stream>RTP-Unicast</tt:Stream>` +
		`<tt:Transport><tt:Protocol>RTSP</tt:Protocol></tt:Transport>` +
		`</trt:StreamSetup>` +
		`<trt:ProfileToken>` + escapedToken + `</trt:ProfileToken>` +
		`</trt:GetStreamUri>`
	var resp getStreamURIEnvelope
	if err := c.callSOAP(ctx, mediaURL, nsMedia+"/GetStreamUri", body, &resp); err != nil {
		return "", err
	}
	return strings.TrimSpace(resp.Body.Response.MediaURI.URI), nil
}

type getSnapshotURIEnvelope struct {
	Body struct {
		Response struct {
			MediaURI struct {
				URI string `xml:"Uri"`
			} `xml:"MediaUri"`
		} `xml:"GetSnapshotUriResponse"`
	} `xml:"Body"`
}

func (c *Client) getSnapshotURI(ctx context.Context, mediaURL, profileToken string) (string, error) {
	escapedToken, err := escapeXML(profileToken)
	if err != nil {
		return "", err
	}
	body := `<trt:GetSnapshotUri xmlns:trt="` + nsMedia + `">` +
		`<trt:ProfileToken>` + escapedToken + `</trt:ProfileToken>` +
		`</trt:GetSnapshotUri>`
	var resp getSnapshotURIEnvelope
	if err := c.callSOAP(ctx, mediaURL, nsMedia+"/GetSnapshotUri", body, &resp); err != nil {
		return "", err
	}
	return strings.TrimSpace(resp.Body.Response.MediaURI.URI), nil
}
