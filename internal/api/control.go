package api

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strings"

	"github.com/ghoti-cat/owl/internal/protocol/onvif"
	"github.com/ghoti-cat/owl/internal/protocol/tapo"
	"github.com/ghoti-cat/owl/internal/store"
)

const tapoPTZMaxStepDeg = 15.0

type ptzRequest struct {
	Action string  `json:"action"` // "move" | "stop" | "calibrate"
	Pan    float64 `json:"pan"`
	Tilt   float64 `json:"tilt"`
	Zoom   float64 `json:"zoom"`
}

type presetDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type presetActionRequest struct {
	Action   string `json:"action"` // "goto" | "set"
	PresetID string `json:"preset_id"`
	Name     string `json:"name"`
}

type toggleRequest struct {
	Enabled bool `json:"enabled"`
}

type nightVisionRequest struct {
	Mode string `json:"mode"` // "auto" | "on" | "off"
}

func (s *Server) isPrivacyActive(cameraID string) bool {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	return s.privacyState[cameraID]
}

func (s *Server) setPrivacyState(cameraID string, active bool) {
	s.controlMu.Lock()
	s.privacyState[cameraID] = active
	s.controlMu.Unlock()
}

func (s *Server) invalidateTapoClient(cameraID string) {
	s.controlMu.Lock()
	delete(s.tapoClients, cameraID)
	s.controlMu.Unlock()
}

func (s *Server) clearCameraControlState(cameraID string) {
	s.controlMu.Lock()
	delete(s.tapoClients, cameraID)
	delete(s.privacyState, cameraID)
	s.controlMu.Unlock()
}

func (s *Server) getTapoClient(cam store.Camera) (*tapo.Client, error) {
	if cam.Protocol != store.ProtocolTapo {
		return nil, badRequest("camera does not use the Tapo protocol")
	}
	if cam.Host == "" {
		return nil, badRequest("camera host is not configured")
	}
	if cam.TapoPassword == "" {
		return nil, badRequest("camera tapo_password is not configured")
	}

	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	if existing, ok := s.tapoClients[cam.ID]; ok {
		return existing, nil
	}
	client, err := tapo.NewClient(tapo.ClientConfig{
		Host:       cam.Host,
		Port:       cam.TapoPort,
		Password:   cam.TapoPassword,
		HTTPClient: s.tapoHTTPClient,
	})
	if err != nil {
		return nil, badRequest(err.Error())
	}
	s.tapoClients[cam.ID] = client
	return client, nil
}

func (s *Server) newONVIFClient(cam store.Camera) (*onvif.Client, error) {
	if cam.Host == "" {
		return nil, badRequest("camera host is not configured")
	}
	port := cam.ONVIFPort
	if port <= 0 {
		if cam.Protocol == store.ProtocolTapo {
			port = 2020
		} else {
			port = 80
		}
	}
	client, err := onvif.NewClient(onvif.ClientConfig{
		Host:       cam.Host,
		Port:       port,
		Username:   cam.Username,
		Password:   cam.Password,
		HTTPClient: s.onvifHTTPClient,
	})
	if err != nil {
		return nil, badRequest(err.Error())
	}
	return client, nil
}

func onvifProfileToken(ctx context.Context, client *onvif.Client, cam store.Camera) string {
	if cam.ONVIFProfileMain != "" {
		return cam.ONVIFProfileMain
	}
	if pr, err := client.Probe(ctx); err == nil && len(pr.Profiles) > 0 {
		return pr.Profiles[0].Token
	}
	return "profile_1"
}

func shouldFallbackToONVIF(err error) bool {
	return errors.Is(err, tapo.ErrThirdPartyDisabled) || errors.Is(err, tapo.ErrUnsupported)
}

func (s *Server) handleCameraPTZ(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	cam, err := s.store.GetCamera(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	var req ptzRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	req.Action = strings.ToLower(strings.TrimSpace(req.Action))
	switch req.Action {
	case "move", "stop", "calibrate":
	default:
		return badRequest("invalid PTZ action: expected move, stop, or calibrate")
	}

	if err := s.executePTZ(r.Context(), cam, req); err != nil {
		return err
	}
	s.auditLog(r.Context(), id.principal, "camera.control.ptz", "camera", cam.ID, "succeeded", req.Action)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) executePTZ(ctx context.Context, cam store.Camera, req ptzRequest) error {
	switch cam.Protocol {
	case store.ProtocolTapo:
		if cam.TapoPassword != "" {
			if err := s.executeTapoPTZ(ctx, cam, req); err == nil {
				return nil
			} else if !shouldFallbackToONVIF(err) || req.Action == "calibrate" {
				return err
			}
		} else if req.Action == "calibrate" {
			return badRequest("motor calibration requires camera tapo_password")
		}
		return s.executeONVIFPTZ(ctx, cam, req)
	case store.ProtocolONVIF:
		return s.executeONVIFPTZ(ctx, cam, req)
	default:
		return badRequest("camera protocol does not support PTZ control")
	}
}

func (s *Server) executeTapoPTZ(ctx context.Context, cam store.Camera, req ptzRequest) error {
	tc, err := s.getTapoClient(cam)
	if err != nil {
		return err
	}
	switch req.Action {
	case "move":
		dx := int(math.Round(clampUnit(req.Pan) * tapoPTZMaxStepDeg))
		dy := int(math.Round(clampUnit(req.Tilt) * tapoPTZMaxStepDeg))
		return tc.MoveMotor(ctx, dx, dy)
	case "stop":
		// Tapo motor moves are finite relative steps and stop automatically.
		return nil
	case "calibrate":
		return tc.CalibrateMotor(ctx)
	default:
		return badRequest("unsupported PTZ action " + req.Action)
	}
}

func (s *Server) executeONVIFPTZ(ctx context.Context, cam store.Camera, req ptzRequest) error {
	if req.Action == "calibrate" {
		return badRequest("motor calibration is only supported on Tapo cameras")
	}
	oc, err := s.newONVIFClient(cam)
	if err != nil {
		return err
	}
	profile := onvifProfileToken(ctx, oc, cam)
	switch req.Action {
	case "move":
		if err := oc.ContinuousMove(ctx, profile, req.Pan, req.Tilt, req.Zoom); err != nil {
			return newError(http.StatusBadGateway, "onvif_ptz_failed", "ONVIF PTZ move failed: "+err.Error())
		}
	case "stop":
		if err := oc.Stop(ctx, profile); err != nil {
			return newError(http.StatusBadGateway, "onvif_ptz_failed", "ONVIF PTZ stop failed: "+err.Error())
		}
	}
	return nil
}

func (s *Server) handleListPresets(w http.ResponseWriter, r *http.Request, _ authIdentity) error {
	cam, err := s.store.GetCamera(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	presets, err := s.listCameraPresets(r.Context(), cam)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"presets": presets})
	return nil
}

func (s *Server) listCameraPresets(ctx context.Context, cam store.Camera) ([]presetDTO, error) {
	switch cam.Protocol {
	case store.ProtocolTapo:
		if cam.TapoPassword != "" {
			tc, err := s.getTapoClient(cam)
			if err != nil {
				return nil, err
			}
			raw, err := tc.GetPresets(ctx)
			if err == nil {
				out := make([]presetDTO, 0, len(raw))
				for _, p := range raw {
					out = append(out, presetDTO{ID: p.ID, Name: p.Name})
				}
				return out, nil
			}
			if !shouldFallbackToONVIF(err) {
				return nil, err
			}
		}
		return s.listONVIFPresets(ctx, cam)
	case store.ProtocolONVIF:
		return s.listONVIFPresets(ctx, cam)
	default:
		return nil, badRequest("camera protocol does not support PTZ presets")
	}
}

func (s *Server) listONVIFPresets(ctx context.Context, cam store.Camera) ([]presetDTO, error) {
	oc, err := s.newONVIFClient(cam)
	if err != nil {
		return nil, err
	}
	profile := onvifProfileToken(ctx, oc, cam)
	raw, err := oc.GetPresets(ctx, profile)
	if err != nil {
		return nil, newError(http.StatusBadGateway, "onvif_presets_failed", "ONVIF list presets failed: "+err.Error())
	}
	out := make([]presetDTO, 0, len(raw))
	for _, p := range raw {
		out = append(out, presetDTO{ID: p.Token, Name: p.Name})
	}
	return out, nil
}

func (s *Server) handlePresetAction(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	cam, err := s.store.GetCamera(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	var req presetActionRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	req.Action = strings.ToLower(strings.TrimSpace(req.Action))
	req.PresetID = strings.TrimSpace(req.PresetID)
	req.Name = strings.TrimSpace(req.Name)

	switch req.Action {
	case "goto":
		if req.PresetID == "" {
			return badRequest("preset_id is required for goto action")
		}
	case "set":
		if req.Name == "" {
			return badRequest("name is required for set action")
		}
	default:
		return badRequest("invalid preset action: expected goto or set")
	}

	if err := s.executePresetAction(r.Context(), cam, req); err != nil {
		return err
	}
	s.auditLog(r.Context(), id.principal, "camera.control.presets", "camera", cam.ID, "succeeded", req.Action)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) executePresetAction(ctx context.Context, cam store.Camera, req presetActionRequest) error {
	switch cam.Protocol {
	case store.ProtocolTapo:
		if cam.TapoPassword != "" {
			tc, err := s.getTapoClient(cam)
			if err != nil {
				return err
			}
			var callErr error
			if req.Action == "goto" {
				callErr = tc.GotoPreset(ctx, req.PresetID)
			} else {
				callErr = tc.SetPreset(ctx, req.Name)
			}
			if callErr == nil {
				return nil
			}
			if !shouldFallbackToONVIF(callErr) {
				return callErr
			}
		}
		return s.executeONVIFPresetAction(ctx, cam, req)
	case store.ProtocolONVIF:
		return s.executeONVIFPresetAction(ctx, cam, req)
	default:
		return badRequest("camera protocol does not support PTZ presets")
	}
}

func (s *Server) executeONVIFPresetAction(ctx context.Context, cam store.Camera, req presetActionRequest) error {
	oc, err := s.newONVIFClient(cam)
	if err != nil {
		return err
	}
	profile := onvifProfileToken(ctx, oc, cam)
	if req.Action == "goto" {
		if err := oc.GotoPreset(ctx, profile, req.PresetID); err != nil {
			return newError(http.StatusBadGateway, "onvif_presets_failed", "ONVIF goto preset failed: "+err.Error())
		}
		return nil
	}
	if _, err := oc.SetPreset(ctx, profile, req.Name); err != nil {
		return newError(http.StatusBadGateway, "onvif_presets_failed", "ONVIF set preset failed: "+err.Error())
	}
	return nil
}

func (s *Server) handleSetPrivacy(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	cam, err := s.store.GetCamera(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	var req toggleRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	tc, err := s.getTapoClient(cam)
	if err != nil {
		return err
	}
	if err := tc.SetPrivacyMode(r.Context(), req.Enabled); err != nil {
		return err
	}
	s.setPrivacyState(cam.ID, req.Enabled)
	s.syncCameraRuntime(cam)
	s.NotifyUpdate(TopicCameras, TopicOverview)

	detail := "off"
	if req.Enabled {
		detail = "on"
	}
	s.auditLog(r.Context(), id.principal, "camera.control.privacy", "camera", cam.ID, "succeeded", detail)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleSetLED(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	cam, err := s.store.GetCamera(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	var req toggleRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	tc, err := s.getTapoClient(cam)
	if err != nil {
		return err
	}
	if err := tc.SetLED(r.Context(), req.Enabled); err != nil {
		return err
	}
	detail := "off"
	if req.Enabled {
		detail = "on"
	}
	s.auditLog(r.Context(), id.principal, "camera.control.led", "camera", cam.ID, "succeeded", detail)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleSetNightVision(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	cam, err := s.store.GetCamera(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	var req nightVisionRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	switch mode {
	case "auto", "on", "off":
	default:
		return badRequest("invalid night vision mode: expected auto, on, or off")
	}
	tc, err := s.getTapoClient(cam)
	if err != nil {
		return err
	}
	if err := tc.SetNightVision(r.Context(), mode); err != nil {
		return err
	}
	s.auditLog(r.Context(), id.principal, "camera.control.night_vision", "camera", cam.ID, "succeeded", mode)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleReboot(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	cam, err := s.store.GetCamera(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	tc, err := s.getTapoClient(cam)
	if err != nil {
		return err
	}
	if err := tc.Reboot(r.Context()); err != nil {
		return err
	}
	s.invalidateTapoClient(cam.ID)
	s.auditLog(r.Context(), id.principal, "camera.control.reboot", "camera", cam.ID, "succeeded", cam.Name)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func clampUnit(v float64) float64 {
	if v < -1 {
		return -1
	}
	if v > 1 {
		return 1
	}
	return v
}
