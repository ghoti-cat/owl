package api

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/ghoti-cat/owl/internal/backup"
	"github.com/ghoti-cat/owl/internal/store"
)

const recentBackupJobsLimit = 50

type backupTargetCreateRequest struct {
	Name           string `json:"name"`
	Type           string `json:"type"`
	Enabled        *bool  `json:"enabled"`
	Endpoint       string `json:"endpoint"`
	Prefix         string `json:"prefix"`
	S3Region       string `json:"s3_region"`
	S3Bucket       string `json:"s3_bucket"`
	S3AccessKey    string `json:"s3_access_key"`
	S3SecretKey    string `json:"s3_secret_key"`
	S3UsePathStyle bool   `json:"s3_use_path_style"`
	OctopusPool    string `json:"octopus_pool"`
	OctopusAPIKey  string `json:"octopus_api_key"`
}

type backupTargetUpdateRequest struct {
	Name           *string `json:"name"`
	Enabled        *bool   `json:"enabled"`
	Endpoint       *string `json:"endpoint"`
	Prefix         *string `json:"prefix"`
	S3Region       *string `json:"s3_region"`
	S3Bucket       *string `json:"s3_bucket"`
	S3AccessKey    *string `json:"s3_access_key"`
	S3SecretKey    *string `json:"s3_secret_key"`
	S3UsePathStyle *bool   `json:"s3_use_path_style"`
	OctopusPool    *string `json:"octopus_pool"`
	OctopusAPIKey  *string `json:"octopus_api_key"`
}

type backupJobDTO struct {
	ID          string     `json:"id"`
	RecordingID string     `json:"recording_id"`
	CameraName  string     `json:"camera_name,omitempty"`
	TargetID    string     `json:"target_id"`
	TargetName  string     `json:"target_name"`
	TargetType  string     `json:"target_type"`
	RemoteKey   string     `json:"remote_key"`
	Status      string     `json:"status"`
	Attempts    int        `json:"attempts"`
	SizeBytes   int64      `json:"size_bytes"`
	LastError   string     `json:"last_error,omitempty"`
	UploadedAt  *time.Time `json:"uploaded_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

type backupTargetsListResponse struct {
	Targets    []store.BackupTarget     `json:"targets"`
	Summary    store.BackupQueueSummary `json:"summary"`
	RecentJobs []backupJobDTO           `json:"recent_jobs"`
}

type backupTargetTestResponse struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

type backupRetryRequest struct {
	TargetID string `json:"target_id"`
}

type backupRetryResponse struct {
	Requeued int `json:"requeued"`
}

func (s *Server) handleListBackupTargets(w http.ResponseWriter, r *http.Request, _ authIdentity) error {
	ctx := r.Context()
	rawTargets, err := s.store.ListBackupTargets(ctx)
	if err != nil {
		return err
	}
	targets := make([]store.BackupTarget, 0, len(rawTargets))
	for _, t := range rawTargets {
		targets = append(targets, t.Redacted())
	}

	summary, err := s.store.GetBackupSummary(ctx)
	if err != nil {
		return err
	}

	rawJobs, _, err := s.store.ListBackupJobs(ctx, store.BackupJobFilter{
		Limit: recentBackupJobsLimit,
	})
	if err != nil {
		return err
	}
	jobs := make([]backupJobDTO, 0, len(rawJobs))
	for _, jb := range rawJobs {
		jobs = append(jobs, backupJobDTO{
			ID:          jb.ID,
			RecordingID: jb.RecordingID,
			CameraName:  jb.CameraName,
			TargetID:    jb.TargetID,
			TargetName:  jb.TargetName,
			TargetType:  jb.TargetType,
			RemoteKey:   jb.RemoteKey,
			Status:      jb.Status,
			Attempts:    jb.Attempts,
			SizeBytes:   jb.SizeBytes,
			LastError:   jb.LastError,
			UploadedAt:  jb.UploadedAt,
			UpdatedAt:   jb.UpdatedAt,
		})
	}

	writeJSON(w, http.StatusOK, backupTargetsListResponse{
		Targets:    targets,
		Summary:    summary,
		RecentJobs: jobs,
	})
	return nil
}

func (s *Server) handleCreateBackupTarget(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	var req backupTargetCreateRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	target, err := s.store.CreateBackupTarget(r.Context(), store.BackupTargetInput{
		Name:           req.Name,
		Type:           req.Type,
		Enabled:        req.Enabled,
		Endpoint:       req.Endpoint,
		Prefix:         req.Prefix,
		S3Region:       req.S3Region,
		S3Bucket:       req.S3Bucket,
		S3AccessKey:    req.S3AccessKey,
		S3SecretKey:    req.S3SecretKey,
		S3UsePathStyle: req.S3UsePathStyle,
		OctopusPool:    req.OctopusPool,
		OctopusAPIKey:  req.OctopusAPIKey,
	})
	if err != nil {
		return err
	}
	if s.backup != nil {
		s.backup.Notify()
	}
	s.NotifyUpdate(TopicBackups, TopicOverview)
	s.auditLog(r.Context(), id.principal, "backup.target_create", "backup_target", target.ID, "succeeded", target.Name)
	writeJSON(w, http.StatusCreated, target.Redacted())
	return nil
}

func (s *Server) handleUpdateBackupTarget(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	targetID := r.PathValue("id")
	var req backupTargetUpdateRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	target, err := s.store.UpdateBackupTarget(r.Context(), targetID, store.BackupTargetUpdate{
		Name:           req.Name,
		Enabled:        req.Enabled,
		Endpoint:       req.Endpoint,
		Prefix:         req.Prefix,
		S3Region:       req.S3Region,
		S3Bucket:       req.S3Bucket,
		S3AccessKey:    req.S3AccessKey,
		S3SecretKey:    req.S3SecretKey,
		S3UsePathStyle: req.S3UsePathStyle,
		OctopusPool:    req.OctopusPool,
		OctopusAPIKey:  req.OctopusAPIKey,
	})
	if err != nil {
		return err
	}
	if s.backup != nil {
		s.backup.Notify()
	}
	s.NotifyUpdate(TopicBackups, TopicOverview)
	s.auditLog(r.Context(), id.principal, "backup.target_update", "backup_target", target.ID, "succeeded", target.Name)
	writeJSON(w, http.StatusOK, target.Redacted())
	return nil
}

func (s *Server) handleDeleteBackupTarget(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	targetID := r.PathValue("id")
	if err := s.store.DeleteBackupTarget(r.Context(), targetID); err != nil {
		return err
	}
	s.NotifyUpdate(TopicBackups, TopicOverview)
	s.auditLog(r.Context(), id.principal, "backup.target_delete", "backup_target", targetID, "succeeded", "")
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleTestBackupTarget(w http.ResponseWriter, r *http.Request, _ authIdentity) error {
	target, err := s.store.GetBackupTarget(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	res := backupTargetTestResponse{
		OK:      true,
		Message: "Connected successfully",
	}
	if testErr := s.testBackupTarget(r.Context(), target); testErr != nil {
		res.OK = false
		res.Message = testErr.Error()
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

func (s *Server) testBackupTarget(ctx context.Context, target store.BackupTarget) error {
	if s.backup != nil {
		return s.backup.TestTarget(ctx, target)
	}
	return backup.NewManager(s.store, backup.Options{Logger: s.logger}).TestTarget(ctx, target)
}

func (s *Server) handleRetryBackupJobs(w http.ResponseWriter, r *http.Request, id authIdentity) error {
	var req backupRetryRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	requeued, err := s.store.RetryFailedBackups(r.Context(), req.TargetID)
	if err != nil {
		return err
	}
	if s.backup != nil {
		s.backup.Notify()
	}
	s.NotifyUpdate(TopicBackups, TopicRecordings, TopicOverview)
	detail := fmt.Sprintf("requeued=%d", requeued)
	s.auditLog(r.Context(), id.principal, "backup.retry", "backup", req.TargetID, "succeeded", detail)
	writeJSON(w, http.StatusOK, backupRetryResponse{Requeued: requeued})
	return nil
}
