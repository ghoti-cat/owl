package onvif

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Preset represents a saved PTZ preset position on an ONVIF camera.
type Preset struct {
	Token string
	Name  string
}

func clampUnit(v float64) float64 {
	if v < -1.0 {
		return -1.0
	}
	if v > 1.0 {
		return 1.0
	}
	return v
}

func formatFloat(v float64) string {
	return strconv.FormatFloat(clampUnit(v), 'f', -1, 64)
}

func (c *Client) ptzEndpoint(ctx context.Context) (string, error) {
	ep, err := c.ensureServices(ctx)
	if err != nil {
		return "", err
	}
	if ep.ptz == "" {
		return "", errors.New("onvif device does not advertise a PTZ service")
	}
	return ep.ptz, nil
}

// ContinuousMove starts continuous PTZ movement with pan, tilt, and zoom
// velocities clamped to [-1.0, 1.0].
func (c *Client) ContinuousMove(ctx context.Context, profileToken string, pan, tilt, zoom float64) error {
	ptzURL, err := c.ptzEndpoint(ctx)
	if err != nil {
		return err
	}
	escapedToken, err := escapeXML(profileToken)
	if err != nil {
		return err
	}

	body := `<tptz:ContinuousMove xmlns:tptz="` + nsPTZ + `" xmlns:tt="` + nsSchema + `">` +
		`<tptz:ProfileToken>` + escapedToken + `</tptz:ProfileToken>` +
		`<tptz:Velocity>` +
		`<tt:PanTilt x="` + formatFloat(pan) + `" y="` + formatFloat(tilt) + `"/>` +
		`<tt:Zoom x="` + formatFloat(zoom) + `"/>` +
		`</tptz:Velocity>` +
		`</tptz:ContinuousMove>`

	return c.callSOAP(ctx, ptzURL, nsPTZ+"/ContinuousMove", body, nil)
}

// RelativeMove performs a relative PTZ movement with pan, tilt, and zoom
// translations clamped to [-1.0, 1.0].
func (c *Client) RelativeMove(ctx context.Context, profileToken string, pan, tilt, zoom float64) error {
	ptzURL, err := c.ptzEndpoint(ctx)
	if err != nil {
		return err
	}
	escapedToken, err := escapeXML(profileToken)
	if err != nil {
		return err
	}

	body := `<tptz:RelativeMove xmlns:tptz="` + nsPTZ + `" xmlns:tt="` + nsSchema + `">` +
		`<tptz:ProfileToken>` + escapedToken + `</tptz:ProfileToken>` +
		`<tptz:Translation>` +
		`<tt:PanTilt x="` + formatFloat(pan) + `" y="` + formatFloat(tilt) + `"/>` +
		`<tt:Zoom x="` + formatFloat(zoom) + `"/>` +
		`</tptz:Translation>` +
		`</tptz:RelativeMove>`

	return c.callSOAP(ctx, ptzURL, nsPTZ+"/RelativeMove", body, nil)
}

// Stop halts ongoing PTZ pan, tilt, and zoom movements.
func (c *Client) Stop(ctx context.Context, profileToken string) error {
	ptzURL, err := c.ptzEndpoint(ctx)
	if err != nil {
		return err
	}
	escapedToken, err := escapeXML(profileToken)
	if err != nil {
		return err
	}

	body := `<tptz:Stop xmlns:tptz="` + nsPTZ + `">` +
		`<tptz:ProfileToken>` + escapedToken + `</tptz:ProfileToken>` +
		`<tptz:PanTilt>true</tptz:PanTilt>` +
		`<tptz:Zoom>true</tptz:Zoom>` +
		`</tptz:Stop>`

	return c.callSOAP(ctx, ptzURL, nsPTZ+"/Stop", body, nil)
}

type getPresetsEnvelope struct {
	Body struct {
		Response struct {
			Presets []struct {
				Token string `xml:"token,attr"`
				Name  string `xml:"Name"`
			} `xml:"Preset"`
		} `xml:"GetPresetsResponse"`
	} `xml:"Body"`
}

// GetPresets lists saved PTZ presets for profileToken.
func (c *Client) GetPresets(ctx context.Context, profileToken string) ([]Preset, error) {
	ptzURL, err := c.ptzEndpoint(ctx)
	if err != nil {
		return nil, err
	}
	escapedToken, err := escapeXML(profileToken)
	if err != nil {
		return nil, err
	}

	body := `<tptz:GetPresets xmlns:tptz="` + nsPTZ + `">` +
		`<tptz:ProfileToken>` + escapedToken + `</tptz:ProfileToken>` +
		`</tptz:GetPresets>`

	var resp getPresetsEnvelope
	if err := c.callSOAP(ctx, ptzURL, nsPTZ+"/GetPresets", body, &resp); err != nil {
		return nil, err
	}

	presets := make([]Preset, 0, len(resp.Body.Response.Presets))
	for _, p := range resp.Body.Response.Presets {
		presets = append(presets, Preset{
			Token: strings.TrimSpace(p.Token),
			Name:  strings.TrimSpace(p.Name),
		})
	}
	return presets, nil
}

// GotoPreset moves the camera to the specified PTZ preset token.
func (c *Client) GotoPreset(ctx context.Context, profileToken, presetToken string) error {
	ptzURL, err := c.ptzEndpoint(ctx)
	if err != nil {
		return err
	}
	escapedProfile, err := escapeXML(profileToken)
	if err != nil {
		return err
	}
	escapedPreset, err := escapeXML(presetToken)
	if err != nil {
		return err
	}

	body := `<tptz:GotoPreset xmlns:tptz="` + nsPTZ + `">` +
		`<tptz:ProfileToken>` + escapedProfile + `</tptz:ProfileToken>` +
		`<tptz:PresetToken>` + escapedPreset + `</tptz:PresetToken>` +
		`</tptz:GotoPreset>`

	return c.callSOAP(ctx, ptzURL, nsPTZ+"/GotoPreset", body, nil)
}

type setPresetEnvelope struct {
	Body struct {
		Response struct {
			PresetToken string `xml:"PresetToken"`
		} `xml:"SetPresetResponse"`
	} `xml:"Body"`
}

// SetPreset saves the camera's current PTZ position as a named preset.
func (c *Client) SetPreset(ctx context.Context, profileToken, name string) (Preset, error) {
	ptzURL, err := c.ptzEndpoint(ctx)
	if err != nil {
		return Preset{}, err
	}
	escapedProfile, err := escapeXML(profileToken)
	if err != nil {
		return Preset{}, err
	}
	escapedName, err := escapeXML(name)
	if err != nil {
		return Preset{}, err
	}

	var b strings.Builder
	b.WriteString(`<tptz:SetPreset xmlns:tptz="` + nsPTZ + `">`)
	b.WriteString(`<tptz:ProfileToken>` + escapedProfile + `</tptz:ProfileToken>`)
	if escapedName != "" {
		b.WriteString(`<tptz:PresetName>` + escapedName + `</tptz:PresetName>`)
	}
	b.WriteString(`</tptz:SetPreset>`)

	var resp setPresetEnvelope
	if err := c.callSOAP(ctx, ptzURL, nsPTZ+"/SetPreset", b.String(), &resp); err != nil {
		return Preset{}, err
	}

	token := strings.TrimSpace(resp.Body.Response.PresetToken)
	if token == "" {
		return Preset{}, fmt.Errorf("onvif set preset returned empty preset token")
	}
	return Preset{Token: token, Name: name}, nil
}
