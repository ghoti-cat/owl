package tapo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	errCodeMethodUnsupported = -40210
	errCodeNoRecordings      = -71105
)

// SmartDetectionCapabilities summarizes which smart-detection features and SD
// recording storage are enabled on a Tapo camera.
type SmartDetectionCapabilities struct {
	Motion      bool
	Person      bool
	Pet         bool
	Vehicle     bool
	BabyCry     bool
	Bark        bool
	Meow        bool
	GlassBreak  bool
	LineCross   bool
	SDCardReady bool
}

// DetectionRecord represents a single timestamped smart-detection event entry
// returned by Tapo's playback searchDetectionList RPC.
type DetectionRecord struct {
	StartTime   time.Time
	EndTime     time.Time
	AlarmType   int
	EventsMask  int
	PrimaryKind string   // "motion" | "person" | "pet" | "vehicle" | "tamper" | "line_cross" | "intrusion" | "baby_cry" | "bark" | "meow"
	Labels      []string // e.g. ["person", "motion"] or ["pet", "motion"]
}

type flexibleInt64 int64

func (f *flexibleInt64) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*f = 0
		return nil
	}
	if strings.HasPrefix(trimmed, `"`) && strings.HasSuffix(trimmed, `"`) {
		unquoted, err := strconv.Unquote(trimmed)
		if err != nil {
			return err
		}
		trimmed = strings.TrimSpace(unquoted)
		if trimmed == "" {
			*f = 0
			return nil
		}
	}
	v, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil {
		return err
	}
	*f = flexibleInt64(v)
	return nil
}

type motionDetectionConfigResult struct {
	MotionDetection struct {
		MotionDet struct {
			Enabled string `json:"enabled"`
		} `json:"motion_det"`
	} `json:"motion_detection"`
}

type smartSwitchConfigResult struct {
	PeopleDetection struct {
		Detection struct {
			Enabled string `json:"enabled"`
		} `json:"detection"`
	} `json:"people_detection"`
	PetDetection struct {
		Detection struct {
			Enabled string `json:"enabled"`
		} `json:"detection"`
	} `json:"pet_detection"`
	VehicleDetection struct {
		Detection struct {
			Enabled string `json:"enabled"`
		} `json:"detection"`
	} `json:"vehicle_detection"`
	SoundDetection struct {
		BCD struct {
			Enabled string `json:"enabled"`
		} `json:"bcd"`
	} `json:"sound_detection"`
	BarkDetection struct {
		Detection struct {
			Enabled string `json:"enabled"`
		} `json:"detection"`
	} `json:"bark_detection"`
	MeowDetection struct {
		Detection struct {
			Enabled string `json:"enabled"`
		} `json:"detection"`
	} `json:"meow_detection"`
	GlassDetection struct {
		Detection struct {
			Enabled string `json:"enabled"`
		} `json:"detection"`
	} `json:"glass_detection"`
	LinecrossingDetection struct {
		Detection struct {
			Enabled string `json:"enabled"`
		} `json:"detection"`
	} `json:"linecrossing_detection"`
}

type sdCardStatusResult struct {
	HarddiskManage struct {
		HDInfo json.RawMessage `json:"hd_info"`
	} `json:"harddisk_manage"`
}

type sdDiskInfo struct {
	Status          string        `json:"status"`
	DetectStatus    string        `json:"detect_status"`
	RecordStartTime flexibleInt64 `json:"record_start_time"`
}

// GetSmartDetectionCapabilities queries motion, smart-AI detection switches,
// and SD card readiness in a single multipleRequest batch, tolerating
// unsupported-method errors (-40101 / -40210) on individual sub-requests.
func (c *Client) GetSmartDetectionCapabilities(ctx context.Context) (SmartDetectionCapabilities, error) {
	responses, err := c.executeBatch(ctx, []subRequest{
		{
			Method: "getDetectionConfig",
			Params: map[string]any{"motion_detection": map[string]any{"name": []string{"motion_det"}}},
		},
		{
			Method: "getPersonDetectionConfig",
			Params: map[string]any{"people_detection": map[string]any{"name": []string{"detection"}}},
		},
		{
			Method: "getPetDetectionConfig",
			Params: map[string]any{"pet_detection": map[string]any{"name": []string{"detection"}}},
		},
		{
			Method: "getVehicleDetectionConfig",
			Params: map[string]any{"vehicle_detection": map[string]any{"name": []string{"detection"}}},
		},
		{
			Method: "getSoundDetectionConfig",
			Params: map[string]any{"sound_detection": map[string]any{"name": []string{"bcd"}}},
		},
		{
			Method: "getBarkDetectionConfig",
			Params: map[string]any{"bark_detection": map[string]any{"name": []string{"detection"}}},
		},
		{
			Method: "getMeowDetectionConfig",
			Params: map[string]any{"meow_detection": map[string]any{"name": []string{"detection"}}},
		},
		{
			Method: "getGlassDetectionConfig",
			Params: map[string]any{"glass_detection": map[string]any{"name": []string{"detection"}}},
		},
		{
			Method: "getLinecrossingDetectionConfig",
			Params: map[string]any{"linecrossing_detection": map[string]any{"name": []string{"detection"}}},
		},
		{
			Method: "getSdCardStatus",
			Params: map[string]any{"harddisk_manage": map[string]any{"table": []string{"hd_info"}}},
		},
	})
	if err != nil {
		return SmartDetectionCapabilities{}, err
	}

	var caps SmartDetectionCapabilities
	var okOrTolerated int
	var firstHardErr error

	for _, r := range responses {
		if r.ErrorCode != 0 {
			if r.ErrorCode == errCodeUnsupported || r.ErrorCode == errCodeMethodUnsupported {
				okOrTolerated++
				continue
			}
			if firstHardErr == nil {
				firstHardErr = &APIError{Method: r.Method, Code: r.ErrorCode}
			}
			continue
		}
		okOrTolerated++
		applySmartCapabilityResponse(&caps, r)
	}

	if okOrTolerated == 0 && firstHardErr != nil {
		return SmartDetectionCapabilities{}, firstHardErr
	}
	return caps, nil
}

func applySmartCapabilityResponse(caps *SmartDetectionCapabilities, r subResponse) {
	switch r.Method {
	case "getDetectionConfig":
		var parsed motionDetectionConfigResult
		if json.Unmarshal(r.Result, &parsed) == nil {
			caps.Motion = strings.EqualFold(parsed.MotionDetection.MotionDet.Enabled, "on")
		}
	case "getSdCardStatus":
		var parsed sdCardStatusResult
		if json.Unmarshal(r.Result, &parsed) == nil {
			caps.SDCardReady = parseSDCardReady(parsed.HarddiskManage.HDInfo)
		}
	default:
		var parsed smartSwitchConfigResult
		if json.Unmarshal(r.Result, &parsed) != nil {
			return
		}
		switch r.Method {
		case "getPersonDetectionConfig":
			caps.Person = strings.EqualFold(parsed.PeopleDetection.Detection.Enabled, "on")
		case "getPetDetectionConfig":
			caps.Pet = strings.EqualFold(parsed.PetDetection.Detection.Enabled, "on")
		case "getVehicleDetectionConfig":
			caps.Vehicle = strings.EqualFold(parsed.VehicleDetection.Detection.Enabled, "on")
		case "getSoundDetectionConfig":
			caps.BabyCry = strings.EqualFold(parsed.SoundDetection.BCD.Enabled, "on")
		case "getBarkDetectionConfig":
			caps.Bark = strings.EqualFold(parsed.BarkDetection.Detection.Enabled, "on")
		case "getMeowDetectionConfig":
			caps.Meow = strings.EqualFold(parsed.MeowDetection.Detection.Enabled, "on")
		case "getGlassDetectionConfig":
			caps.GlassBreak = strings.EqualFold(parsed.GlassDetection.Detection.Enabled, "on")
		case "getLinecrossingDetectionConfig":
			caps.LineCross = strings.EqualFold(parsed.LinecrossingDetection.Detection.Enabled, "on")
		}
	}
}

func parseSDCardReady(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}

	var wrappedList []map[string]sdDiskInfo
	if json.Unmarshal(raw, &wrappedList) == nil {
		for _, entry := range wrappedList {
			for _, disk := range entry {
				if isDiskReady(disk) {
					return true
				}
			}
		}
	}

	var directList []sdDiskInfo
	if json.Unmarshal(raw, &directList) == nil {
		if slices.ContainsFunc(directList, isDiskReady) {
			return true
		}
	}

	var wrappedMap map[string]sdDiskInfo
	if json.Unmarshal(raw, &wrappedMap) == nil {
		for _, disk := range wrappedMap {
			if isDiskReady(disk) {
				return true
			}
		}
	}

	return false
}

func isDiskReady(disk sdDiskInfo) bool {
	status := strings.ToLower(strings.TrimSpace(disk.Status))
	if status == "normal" {
		return true
	}
	if status == "" && strings.EqualFold(strings.TrimSpace(disk.DetectStatus), "normal") {
		return true
	}
	return status == "" && disk.RecordStartTime > 0
}

type clockStatusResult struct {
	System struct {
		ClockStatus struct {
			SecondsFrom1970 flexibleInt64 `json:"seconds_from_1970"`
		} `json:"clock_status"`
	} `json:"system"`
}

// GetClockTime queries the camera's current Unix clock time via getClockStatus
// so detection polling windows align even when the camera clock drifts.
func (c *Client) GetClockTime(ctx context.Context) (time.Time, error) {
	resp, err := c.executeSingle(ctx, subRequest{
		Method: "getClockStatus",
		Params: map[string]any{
			"system": map[string]any{
				"name": []string{"clock_status"},
			},
		},
	})
	if err != nil {
		return time.Time{}, err
	}

	var parsed clockStatusResult
	if err := json.Unmarshal(resp.Result, &parsed); err != nil {
		return time.Time{}, fmt.Errorf("decode tapo clock status: %w", err)
	}
	sec := int64(parsed.System.ClockStatus.SecondsFrom1970)
	if sec <= 0 {
		return time.Time{}, errors.New("tapo clock status missing seconds_from_1970")
	}
	return time.Unix(sec, 0).UTC(), nil
}

type searchDetectionListResult struct {
	Playback struct {
		SearchDetectionList []struct {
			StartTime flexibleInt64 `json:"start_time"`
			EndTime   flexibleInt64 `json:"end_time"`
			AlarmType flexibleInt64 `json:"alarm_type"`
			Events1   flexibleInt64 `json:"events_1"`
		} `json:"search_detection_list"`
	} `json:"playback"`
}

// SearchDetectionList queries Tapo's SD-backed playback detection index for
// smart events in [startUnix, endUnix]. Returns an empty slice cleanly when
// the camera reports -71105 (no recordings in window / empty SD).
func (c *Client) SearchDetectionList(ctx context.Context, startUnix, endUnix int64) ([]DetectionRecord, error) {
	resp, err := c.executeSingle(ctx, subRequest{
		Method: "searchDetectionList",
		Params: map[string]any{
			"playback": map[string]any{
				"search_detection_list": map[string]any{
					"channel":     0,
					"start_time":  startUnix,
					"end_time":    endUnix,
					"start_index": 0,
					"end_index":   29,
				},
			},
		},
	})
	if err != nil {
		if apiErr, ok := errors.AsType[*APIError](err); ok && apiErr.Code == errCodeNoRecordings {
			return []DetectionRecord{}, nil
		}
		return nil, err
	}

	var parsed searchDetectionListResult
	if err := json.Unmarshal(resp.Result, &parsed); err != nil {
		return nil, fmt.Errorf("decode tapo searchDetectionList: %w", err)
	}

	items := parsed.Playback.SearchDetectionList
	records := make([]DetectionRecord, 0, len(items))
	for _, item := range items {
		alarmType := int(item.AlarmType)
		eventsMask := int(item.Events1)
		primary, labels := decodeTapoAlarmLabels(alarmType, eventsMask)
		records = append(records, DetectionRecord{
			StartTime:   time.Unix(int64(item.StartTime), 0).UTC(),
			EndTime:     time.Unix(int64(item.EndTime), 0).UTC(),
			AlarmType:   alarmType,
			EventsMask:  eventsMask,
			PrimaryKind: primary,
			Labels:      labels,
		})
	}
	return records, nil
}

type tapoAlarmSpec struct {
	code  int
	label string
}

// Ordered from highest specificity to lowest so PrimaryKind picks specific
// smart-AI classifications ahead of generic motion.
var tapoAlarmPriority = []tapoAlarmSpec{
	{code: 6, label: "person"},
	{code: 9, label: "pet"},
	{code: 8, label: "vehicle"},
	{code: 7, label: "baby_cry"},
	{code: 11, label: "bark"},
	{code: 12, label: "meow"},
	{code: 5, label: "intrusion"},
	{code: 4, label: "line_cross"},
	{code: 3, label: "tamper"},
	{code: 2, label: "motion"},
}

func decodeTapoAlarmLabels(alarmType, eventsMask int) (string, []string) {
	labels := make([]string, 0, 3)
	for _, spec := range tapoAlarmPriority {
		bit := 1 << (spec.code - 1)
		if alarmType == spec.code || (eventsMask > 0 && eventsMask&bit != 0) {
			labels = append(labels, spec.label)
		}
	}
	if len(labels) == 0 {
		return "motion", []string{"motion"}
	}
	return labels[0], labels
}
