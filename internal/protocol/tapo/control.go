package tapo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/ghoti-cat/owl/internal/strutil"
)

// DeviceInfo holds basic hardware and firmware metadata from a Tapo camera.
type DeviceInfo struct {
	Model           string
	Alias           string
	DeviceID        string
	MAC             string
	FirmwareVersion string
	HardwareVersion string
}

// CameraStatus summarizes current Tapo camera operational switches.
type CameraStatus struct {
	PrivacyEnabled  bool
	LEDEnabled      bool
	NightVisionMode string
}

// Preset represents a saved Tapo motor preset position.
type Preset struct {
	ID   string
	Name string
}

type deviceInfoResult struct {
	DeviceInfo struct {
		BasicInfo struct {
			DeviceModel     string `json:"device_model"`
			Model           string `json:"model"`
			DeviceAlias     string `json:"device_alias"`
			Alias           string `json:"alias"`
			DevID           string `json:"dev_id"`
			DeviceID        string `json:"device_id"`
			MAC             string `json:"mac"`
			SWVersion       string `json:"sw_version"`
			FirmwareVersion string `json:"firmware_version"`
			HWVersion       string `json:"hw_version"`
			HardwareVersion string `json:"hardware_version"`
		} `json:"basic_info"`
	} `json:"device_info"`
}

// GetDeviceInfo fetches hardware, firmware, and identity info via getDeviceInfo.
func (c *Client) GetDeviceInfo(ctx context.Context) (DeviceInfo, error) {
	resp, err := c.executeSingle(ctx, subRequest{
		Method: "getDeviceInfo",
		Params: map[string]any{
			"device_info": map[string]any{
				"name": []string{"basic_info"},
			},
		},
	})
	if err != nil {
		return DeviceInfo{}, err
	}

	var parsed deviceInfoResult
	if err := json.Unmarshal(resp.Result, &parsed); err != nil {
		return DeviceInfo{}, fmt.Errorf("decode tapo device info: %w", err)
	}
	b := parsed.DeviceInfo.BasicInfo
	return DeviceInfo{
		Model:           strutil.FirstNonEmptyTrimmed(b.DeviceModel, b.Model),
		Alias:           strutil.FirstNonEmptyTrimmed(b.DeviceAlias, b.Alias),
		DeviceID:        strutil.FirstNonEmptyTrimmed(b.DevID, b.DeviceID),
		MAC:             strings.TrimSpace(b.MAC),
		FirmwareVersion: strutil.FirstNonEmptyTrimmed(b.SWVersion, b.FirmwareVersion),
		HardwareVersion: strutil.FirstNonEmptyTrimmed(b.HWVersion, b.HardwareVersion),
	}, nil
}

type lensMaskResult struct {
	LensMask struct {
		Info struct {
			Enabled string `json:"enabled"`
		} `json:"lens_mask_info"`
	} `json:"lens_mask"`
}

type ledStatusResult struct {
	LED struct {
		Config struct {
			Enabled string `json:"enabled"`
		} `json:"config"`
	} `json:"led"`
}

type imageCommonResult struct {
	Image struct {
		Common struct {
			InfType string `json:"inf_type"`
		} `json:"common"`
	} `json:"image"`
	Common struct {
		InfType string `json:"inf_type"`
	} `json:"common"`
}

// GetStatus queries privacy mode, status LED, and night vision settings in one batch.
func (c *Client) GetStatus(ctx context.Context) (CameraStatus, error) {
	responses, err := c.executeBatch(ctx, []subRequest{
		{
			Method: "getLensMaskConfig",
			Params: map[string]any{
				"lens_mask": map[string]any{"name": []string{"lens_mask_info"}},
			},
		},
		{
			Method: "getLedStatus",
			Params: map[string]any{
				"led": map[string]any{"name": []string{"config"}},
			},
		},
		{
			Method: "getDayNightModeConfig",
			Params: map[string]any{
				"image": map[string]any{"name": []string{"common"}},
			},
		},
	})
	if err != nil {
		return CameraStatus{}, err
	}

	var status CameraStatus
	var okCount int
	var firstErr error

	for _, r := range responses {
		if r.ErrorCode != 0 {
			if firstErr == nil {
				firstErr = &APIError{Method: r.Method, Code: r.ErrorCode}
			}
			continue
		}
		okCount++
		switch r.Method {
		case "getLensMaskConfig":
			var lm lensMaskResult
			if json.Unmarshal(r.Result, &lm) == nil {
				status.PrivacyEnabled = strings.EqualFold(lm.LensMask.Info.Enabled, "on")
			}
		case "getLedStatus":
			var led ledStatusResult
			if json.Unmarshal(r.Result, &led) == nil {
				status.LEDEnabled = strings.EqualFold(led.LED.Config.Enabled, "on")
			}
		case "getDayNightModeConfig", "get", "getLdc":
			var img imageCommonResult
			if json.Unmarshal(r.Result, &img) == nil {
				status.NightVisionMode = strutil.FirstNonEmptyTrimmed(img.Image.Common.InfType, img.Common.InfType)
			}
		}
	}

	if okCount == 0 && firstErr != nil {
		return CameraStatus{}, firstErr
	}
	return status, nil
}

// MoveMotor pans and tilts the camera motor by relative deltaX and deltaY degrees.
func (c *Client) MoveMotor(ctx context.Context, deltaX, deltaY int) error {
	_, err := c.executeSingle(ctx, subRequest{
		Method: "do",
		Params: map[string]any{
			"motor": map[string]any{
				"move": map[string]any{
					"x_coord": strconv.Itoa(deltaX),
					"y_coord": strconv.Itoa(deltaY),
				},
			},
		},
	})
	return err
}

// MoveStep nudges the camera motor in directionDeg (typically 0, 90, 180, or 270).
func (c *Client) MoveStep(ctx context.Context, directionDeg int) error {
	if directionDeg < 0 || directionDeg >= 360 {
		return fmt.Errorf("invalid motor step direction %d: must be in [0, 359]", directionDeg)
	}
	_, err := c.executeSingle(ctx, subRequest{
		Method: "do",
		Params: map[string]any{
			"motor": map[string]any{
				"movestep": map[string]any{
					"direction": strconv.Itoa(directionDeg),
				},
			},
		},
	})
	return err
}

// CalibrateMotor triggers a full pan/tilt motor calibration sweep.
func (c *Client) CalibrateMotor(ctx context.Context) error {
	_, err := c.executeSingle(ctx, subRequest{
		Method: "do",
		Params: map[string]any{
			"motor": map[string]any{
				"manual_cali": "",
			},
		},
	})
	return err
}

type presetConfigResult struct {
	Preset struct {
		Preset struct {
			ID   []string `json:"id"`
			Name []string `json:"name"`
		} `json:"preset"`
	} `json:"preset"`
}

// GetPresets lists saved motor presets on the Tapo camera.
func (c *Client) GetPresets(ctx context.Context) ([]Preset, error) {
	resp, err := c.executeSingle(ctx, subRequest{
		Method: "getPresetConfig",
		Params: map[string]any{
			"preset": map[string]any{
				"name": []string{"preset"},
			},
		},
	})
	if err != nil {
		return nil, err
	}

	var parsed presetConfigResult
	if err := json.Unmarshal(resp.Result, &parsed); err != nil {
		return nil, fmt.Errorf("decode tapo presets: %w", err)
	}

	ids := parsed.Preset.Preset.ID
	names := parsed.Preset.Preset.Name
	presets := make([]Preset, 0, len(ids))
	for i, id := range ids {
		var name string
		if i < len(names) {
			name = names[i]
		}
		presets = append(presets, Preset{ID: id, Name: name})
	}
	return presets, nil
}

// GotoPreset moves the camera motor to the saved preset ID.
func (c *Client) GotoPreset(ctx context.Context, id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("tapo preset id is required")
	}
	_, err := c.executeSingle(ctx, subRequest{
		Method: "do",
		Params: map[string]any{
			"preset": map[string]any{
				"goto_preset": map[string]any{"id": id},
			},
		},
	})
	return err
}

// SetPreset saves the current motor position as a named preset.
func (c *Client) SetPreset(ctx context.Context, name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("tapo preset name is required")
	}
	_, err := c.executeSingle(ctx, subRequest{
		Method: "do",
		Params: map[string]any{
			"preset": map[string]any{
				"set_preset": map[string]any{
					"name":     name,
					"save_ptz": "1",
				},
			},
		},
	})
	return err
}

// SetPrivacyMode toggles the Tapo camera physical/software lens mask.
func (c *Client) SetPrivacyMode(ctx context.Context, enabled bool) error {
	_, err := c.executeSingle(ctx, subRequest{
		Method: "setLensMaskConfig",
		Params: map[string]any{
			"lens_mask": map[string]any{
				"lens_mask_info": map[string]any{
					"enabled": onOff(enabled),
				},
			},
		},
	})
	return err
}

// SetLED toggles the camera status indicator LED.
func (c *Client) SetLED(ctx context.Context, enabled bool) error {
	_, err := c.executeSingle(ctx, subRequest{
		Method: "setLedStatus",
		Params: map[string]any{
			"led": map[string]any{
				"config": map[string]any{
					"enabled": onOff(enabled),
				},
			},
		},
	})
	return err
}

// SetNightVision configures infrared night vision mode ("auto", "on", or "off").
func (c *Client) SetNightVision(ctx context.Context, mode string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case "auto", "on", "off":
	default:
		return fmt.Errorf("invalid tapo night vision mode %q: expected auto, on, or off", mode)
	}

	_, err := c.executeSingle(ctx, subRequest{
		Method: "setDayNightModeConfig",
		Params: map[string]any{
			"image": map[string]any{
				"common": map[string]any{
					"inf_type": mode,
				},
			},
		},
	})
	return err
}

// Reboot restarts the Tapo camera.
func (c *Client) Reboot(ctx context.Context) error {
	_, err := c.executeSingle(ctx, subRequest{
		Method: "do",
		Params: map[string]any{
			"system": map[string]any{
				"reboot": "null",
			},
		},
	})
	return err
}

func onOff(v bool) string {
	if v {
		return "on"
	}
	return "off"
}
