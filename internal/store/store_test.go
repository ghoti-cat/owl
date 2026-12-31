package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "owl-test.db")
	st, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func fakeHash(raw string) (string, error) {
	return "hashed:" + raw, nil
}

func TestUsersAndLastAdminProtection(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	// Bootstrap generates a 20-char random password when none provided.
	admin1, genPw, err := st.EnsureBootstrapAdmin(ctx, "admin", "", fakeHash)
	if err != nil {
		t.Fatalf("EnsureBootstrapAdmin: %v", err)
	}
	if len(genPw) != bootstrapPasswordLen {
		t.Fatalf("expected generated password length %d, got %d", bootstrapPasswordLen, len(genPw))
	}
	if !admin1.IsLastAdmin || admin1.Role != RoleAdmin || admin1.AuthProvider != ProviderLocal {
		t.Fatalf("unexpected bootstrap admin: %+v", admin1)
	}

	// Calling EnsureBootstrapAdmin again is idempotent and returns empty password.
	again, genPw2, err := st.EnsureBootstrapAdmin(ctx, "admin", "ignored", fakeHash)
	if err != nil || genPw2 != "" || again.ID != admin1.ID {
		t.Fatalf("second EnsureBootstrapAdmin: user=%+v pw=%q err=%v", again, genPw2, err)
	}

	// An OAuth2 admin does NOT satisfy the active *local* admin invariant!
	oauthAdmin, err := st.UpsertOAuth2User(ctx, "oidc-admin-1", "sso@example.invalid", "ssoadmin", "SSO Admin", RoleAdmin)
	if err != nil {
		t.Fatalf("UpsertOAuth2User: %v", err)
	}
	if oauthAdmin.IsLastAdmin {
		t.Fatal("oauth2 admin must not be flagged as last local admin")
	}

	// Trying to delete, demote, or disable the sole active local admin must fail with ErrLastAdmin.
	if err := st.DeleteUser(ctx, admin1.ID); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("expected ErrLastAdmin deleting last local admin, got %v", err)
	}
	viewerRole := RoleViewer
	if _, err := st.UpdateUser(ctx, admin1.ID, UpdateUserInput{Role: &viewerRole}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("expected ErrLastAdmin demoting last local admin, got %v", err)
	}
	disabledTrue := true
	if _, err := st.UpdateUser(ctx, admin1.ID, UpdateUserInput{Disabled: &disabledTrue}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("expected ErrLastAdmin disabling last local admin, got %v", err)
	}

	// Adding a second active local admin unlocks demotion/deletion of the first.
	admin2, err := st.CreateUser(ctx, CreateUserInput{
		Username:     "admin2",
		DisplayName:  "Second Admin",
		Role:         RoleAdmin,
		AuthProvider: ProviderLocal,
		PasswordHash: "hashed:secret2",
	})
	if err != nil {
		t.Fatalf("CreateUser admin2: %v", err)
	}
	if admin2.IsLastAdmin {
		t.Fatal("with two local admins, IsLastAdmin should be false")
	}
	users, err := st.ListUsers(ctx)
	if err != nil || len(users) != 3 {
		t.Fatalf("ListUsers: len=%d err=%v", len(users), err)
	}
	for _, u := range users {
		if u.IsLastAdmin {
			t.Fatalf("expected IsLastAdmin=false when 2 local admins exist, got true for %s", u.Username)
		}
	}

	// Demoting admin1 now succeeds, making admin2 the last local admin.
	demoted, err := st.UpdateUser(ctx, admin1.ID, UpdateUserInput{Role: &viewerRole})
	if err != nil || demoted.Role != RoleViewer {
		t.Fatalf("demote admin1: %+v err=%v", demoted, err)
	}
	admin2Reloaded, err := st.GetUserByUsername(ctx, "ADMIN2")
	if err != nil || !admin2Reloaded.IsLastAdmin {
		t.Fatalf("expected admin2 to now be IsLastAdmin=true, got %+v err=%v", admin2Reloaded, err)
	}
	if err := st.TouchUserLastLogin(ctx, admin2.ID); err != nil {
		t.Fatalf("TouchUserLastLogin: %v", err)
	}
	// UpsertOAuth2User preserves existing admin/relay roles across subsequent logins
	// and upgrades viewer -> admin when admin_emails matches.
	updatedOAuth, err := st.UpsertOAuth2User(ctx, "oidc-admin-1", "new@example.invalid", "ssoadmin", "SSO Updated", RoleViewer)
	if err != nil || updatedOAuth.ID != oauthAdmin.ID || updatedOAuth.Role != RoleAdmin || updatedOAuth.DisplayName != "SSO Updated" || updatedOAuth.Email != "new@example.invalid" {
		t.Fatalf("UpsertOAuth2User should preserve admin role while updating profile: %+v err=%v", updatedOAuth, err)
	}
	oauthViewer, err := st.UpsertOAuth2User(ctx, "oidc-viewer-1", "viewer@example.invalid", "ssoviewer", "SSO Viewer", RoleViewer)
	if err != nil || oauthViewer.Role != RoleViewer {
		t.Fatalf("UpsertOAuth2User viewer: %+v err=%v", oauthViewer, err)
	}
	relayRole := RoleRelay
	if _, err := st.UpdateUser(ctx, oauthViewer.ID, UpdateUserInput{Role: &relayRole}); err != nil {
		t.Fatalf("promote oauth viewer to relay: %v", err)
	}
	reloggedRelay, err := st.UpsertOAuth2User(ctx, "oidc-viewer-1", "viewer@example.invalid", "ssoviewer", "SSO Relay", RoleViewer)
	if err != nil || reloggedRelay.Role != RoleRelay {
		t.Fatalf("UpsertOAuth2User must preserve admin-assigned relay role: %+v err=%v", reloggedRelay, err)
	}
	upgradedAdmin, err := st.UpsertOAuth2User(ctx, "oidc-viewer-1", "viewer@example.invalid", "ssoviewer", "SSO Promoted", RoleAdmin)
	if err != nil || upgradedAdmin.Role != RoleAdmin {
		t.Fatalf("UpsertOAuth2User should upgrade role when RoleAdmin is passed: %+v err=%v", upgradedAdmin, err)
	}
	// Deleting non-last-admin succeeds.
	if err := st.DeleteUser(ctx, admin1.ID); err != nil {
		t.Fatalf("DeleteUser admin1: %v", err)
	}
}

func TestSessionsAndAPIKeys(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return now }

	admin, _, err := st.EnsureBootstrapAdmin(ctx, "admin", "initialpass", fakeHash)
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := st.CreateUser(ctx, CreateUserInput{
		Username:     "viewer1",
		Role:         RoleViewer,
		AuthProvider: ProviderLocal,
		PasswordHash: "hashed:pw",
	})
	if err != nil {
		t.Fatal(err)
	}

	sess, rawTok, err := st.CreateSession(ctx, viewer.ID, 2*time.Hour)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if !strings.HasPrefix(rawTok, rawSessionPrefix) {
		t.Fatalf("unexpected session token prefix: %q", rawTok)
	}

	u, gotSess, err := st.AuthenticateSession(ctx, rawTok)
	if err != nil || u.ID != viewer.ID || gotSess.ID != sess.ID || gotSess.LastSeenAt == nil {
		t.Fatalf("AuthenticateSession: u=%+v sess=%+v err=%v", u, gotSess, err)
	}

	// Disabling viewer revokes sessions, evicts from lastSeen cache, and rejects auth.
	disabledTrue := true
	if _, err := st.UpdateUser(ctx, viewer.ID, UpdateUserInput{Disabled: &disabledTrue}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AuthenticateSession(ctx, rawTok); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized after user disabled, got %v", err)
	}
	if st.sessionSeen.contains(sess.ID) {
		t.Fatal("disabling user must evict session ID from sessionSeen cache")
	}

	// Deleting a user with active cached sessions must evict them from lastSeen.
	viewer2, err := st.CreateUser(ctx, CreateUserInput{
		Username:     "viewer2",
		Role:         RoleViewer,
		AuthProvider: ProviderLocal,
		PasswordHash: "hashed:pw2",
	})
	if err != nil {
		t.Fatal(err)
	}
	v2Sess, v2Tok, err := st.CreateSession(ctx, viewer2.ID, 2*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AuthenticateSession(ctx, v2Tok); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteUser(ctx, viewer2.ID); err != nil {
		t.Fatalf("DeleteUser viewer2: %v", err)
	}
	if st.sessionSeen.contains(v2Sess.ID) {
		t.Fatal("deleting user must evict cascaded session IDs from sessionSeen cache")
	}

	// Test expiration and pruning on admin session (including lastSeen eviction).
	_, adminTok, err := st.CreateSession(ctx, admin.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, adminTok2, err := st.CreateSession(ctx, admin.ID, 3*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Hour)
	if _, _, err := st.AuthenticateSession(ctx, adminTok); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for expired session, got %v", err)
	}
	if _, _, err := st.AuthenticateSession(ctx, adminTok2); err != nil {
		t.Fatalf("valid session rejected: %v", err)
	}
	if err := st.DeleteSession(ctx, adminTok2); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AuthenticateSession(ctx, adminTok2); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized after DeleteSession, got %v", err)
	}
	shortSess, shortTok, err := st.CreateSession(ctx, admin.ID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AuthenticateSession(ctx, shortTok); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	pruned, err := st.PruneExpiredSessions(ctx, now)
	if err != nil || pruned != 1 {
		t.Fatalf("PruneExpiredSessions: pruned=%d err=%v", pruned, err)
	}
	if st.sessionSeen.contains(shortSess.ID) {
		t.Fatal("PruneExpiredSessions must evict pruned session IDs from sessionSeen cache")
	}
	if err := st.DeleteUserSessions(ctx, admin.ID); err != nil {
		t.Fatal(err)
	}

	// API keys.
	created, err := st.EnsureBootstrapAPIKey(ctx, "")
	if err != nil || created {
		t.Fatalf("empty bootstrap key should be no-op: created=%v err=%v", created, err)
	}
	created, err = st.EnsureBootstrapAPIKey(ctx, "owl_bootstrap_secret_123")
	if err != nil || !created {
		t.Fatalf("EnsureBootstrapAPIKey first call: created=%v err=%v", created, err)
	}
	created, err = st.EnsureBootstrapAPIKey(ctx, "owl_bootstrap_secret_123")
	if err != nil || created {
		t.Fatalf("EnsureBootstrapAPIKey duplicate should be no-op: created=%v err=%v", created, err)
	}

	key, rawKey, err := st.CreateAPIKey(ctx, "relay-bot", RoleRelay)
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	if !strings.HasPrefix(rawKey, "owl_") || key.Role != RoleRelay {
		t.Fatalf("unexpected api key: %+v raw=%q", key, rawKey)
	}
	authed, err := st.AuthenticateAPIKey(ctx, rawKey)
	if err != nil || authed.ID != key.ID || authed.LastUsedAt == nil {
		t.Fatalf("AuthenticateAPIKey: %+v err=%v", authed, err)
	}
	if _, err := st.GetAPIKey(ctx, key.ID); err != nil {
		t.Fatalf("GetAPIKey: %v", err)
	}
	keys, err := st.ListAPIKeys(ctx)
	if err != nil || len(keys) != 2 {
		t.Fatalf("ListAPIKeys: len=%d err=%v", len(keys), err)
	}
	if err := st.DeleteAPIKey(ctx, key.ID); err != nil {
		t.Fatalf("DeleteAPIKey: %v", err)
	}
	if _, err := st.AuthenticateAPIKey(ctx, rawKey); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for deleted key, got %v", err)
	}
}

func TestMaskURLCredentials(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"no creds", "rtsp://192.0.2.10:554/stream1", "rtsp://192.0.2.10:554/stream1"},
		{"user only", "rtsp://viewer@192.0.2.10:554/stream1", "rtsp://viewer@192.0.2.10:554/stream1"},
		{"user and password", "rtsp://camuser:s3cr3t@192.0.2.10:554/stream1", "rtsp://camuser:xxxxx@192.0.2.10:554/stream1"},
		{"http snapshot with password", "http://admin:pass123@192.0.2.11/snap.jpg?ch=1", "http://admin:xxxxx@192.0.2.11/snap.jpg?ch=1"},
		{"malformed url with password", "rtsp://admin:pa%zz@192.0.2.12:554/live", "rtsp://admin:xxxxx@192.0.2.12:554/live"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := MaskURLCredentials(tc.in)
			if got != tc.want {
				t.Fatalf("MaskURLCredentials(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if strings.Contains(got, "s3cr3t") || strings.Contains(got, "pass123") || strings.Contains(got, "pa%zz") {
				t.Fatalf("password leaked in %q", got)
			}
		})
	}
}

func TestCamerasCRUDAndLookup(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	cam1, err := st.CreateCamera(ctx, CameraInput{
		Name:          "Front Porch Cam!",
		Protocol:      ProtocolTapo,
		Mode:          ModeContinuous,
		Host:          "192.0.2.20",
		MainStreamURL: "rtsp://cam:secret@192.0.2.20:554/stream1",
		SubStreamURL:  "rtsp://cam:secret@192.0.2.20:554/stream2",
		Username:      "cam",
		Password:      "secret",
		TapoPassword:  "tapo-secret",
		Capabilities:  CameraCapabilities{PTZ: true, PrivacyMode: true, LEDControl: true},
		DeviceInfo:    CameraDeviceInfo{Manufacturer: "TP-Link", Model: "C200"},
	})
	if err != nil {
		t.Fatalf("CreateCamera: %v", err)
	}
	if cam1.Slug != "front-porch-cam" || cam1.ONVIFPort != 2020 || cam1.TapoPort != 443 {
		t.Fatalf("unexpected camera defaults: %+v", cam1)
	}

	// Auto-derived slug collision appends -2.
	cam2, err := st.CreateCamera(ctx, CameraInput{
		Name:     "Front Porch Cam!",
		Protocol: ProtocolONVIF,
		Mode:     ModeWatchOnly,
	})
	if err != nil {
		t.Fatalf("CreateCamera duplicate name: %v", err)
	}
	if cam2.Slug != "front-porch-cam-2" || cam2.ONVIFPort != 80 {
		t.Fatalf("unexpected second camera slug/port: %+v", cam2)
	}

	// Lookup by both UUID and slug works.
	bySlug, err := st.GetCamera(ctx, "front-porch-cam")
	if err != nil || bySlug.ID != cam1.ID {
		t.Fatalf("GetCamera by slug: %+v err=%v", bySlug, err)
	}
	redacted := bySlug.Redacted()
	if redacted.Password != "" || redacted.TapoPassword != "" || strings.Contains(redacted.MainStreamURL, "secret") {
		t.Fatalf("Redacted leaked secrets: %+v", redacted)
	}

	newMode := ModeEvent
	newRet := 30
	updated, err := st.UpdateCamera(ctx, cam1.Slug, CameraUpdate{
		Mode:          &newMode,
		RetentionDays: &newRet,
	})
	if err != nil || updated.Mode != ModeEvent || updated.RetentionDays != 30 {
		t.Fatalf("UpdateCamera: %+v err=%v", updated, err)
	}

	cams, err := st.ListCameras(ctx)
	if err != nil || len(cams) != 2 {
		t.Fatalf("ListCameras: len=%d err=%v", len(cams), err)
	}

	if err := st.DeleteCamera(ctx, cam2.ID); err != nil {
		t.Fatalf("DeleteCamera: %v", err)
	}
	if _, err := st.GetCamera(ctx, cam2.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestRecordingsCrashRecoveryAndRetention(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	dir := t.TempDir()

	baseTime := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return baseTime }

	camDefault, err := st.CreateCamera(ctx, CameraInput{
		Name:          "Driveway",
		Protocol:      ProtocolRTSP,
		Mode:          ModeContinuous,
		RetentionDays: 0, // uses default retention (14d)
	})
	if err != nil {
		t.Fatal(err)
	}
	camShortRet, err := st.CreateCamera(ctx, CameraInput{
		Name:          "Lobby",
		Protocol:      ProtocolRTSP,
		Mode:          ModeContinuous,
		RetentionDays: 3, // per-camera 3-day override
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create 3 interrupted "recording" rows: 1 valid fMP4 file, 1 empty file, 1 missing file.
	validFMP4 := append(
		buildTestFMP4Init(testTrackSpec{trackID: 1, timescale: 90000, handler: "vide"}),
		buildTestFMP4Fragment(testFragSpec{
			seq:             1,
			trackID:         1,
			baseDecodeTime:  0,
			sampleDurations: []uint32{90000},
		})...,
	)
	validPath := filepath.Join(dir, "valid.mp4")
	if err := os.WriteFile(validPath, validFMP4, 0o600); err != nil {
		t.Fatal(err)
	}
	emptyPath := filepath.Join(dir, "empty.mp4")
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	missingPath := filepath.Join(dir, "missing.mp4")

	rValid, err := st.CreateRecordingSegment(ctx, Recording{
		CameraID:  camDefault.ID,
		Path:      validPath,
		StartedAt: baseTime.Add(-20 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	rEmpty, err := st.CreateRecordingSegment(ctx, Recording{
		CameraID:  camDefault.ID,
		Path:      emptyPath,
		StartedAt: baseTime.Add(-15 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	rMissing, err := st.CreateRecordingSegment(ctx, Recording{
		CameraID:  camDefault.ID,
		Path:      missingPath,
		StartedAt: baseTime.Add(-10 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}

	recovered, corrupted, err := st.RecoverInterruptedRecordings(ctx)
	if err != nil {
		t.Fatalf("RecoverInterruptedRecordings: %v", err)
	}
	if recovered != 1 || corrupted != 2 {
		t.Fatalf("got recovered=%d corrupted=%d, want 1 and 2", recovered, corrupted)
	}
	gotValid, err := st.GetRecording(ctx, rValid.ID)
	if err != nil || gotValid.Status != RecordingCompleted || gotValid.SizeBytes != int64(len(validFMP4)) {
		t.Fatalf("unexpected recovered recording: %+v err=%v", gotValid, err)
	}
	gotEmpty, _ := st.GetRecording(ctx, rEmpty.ID)
	gotMissing, _ := st.GetRecording(ctx, rMissing.ID)
	if gotEmpty.Status != RecordingCorrupted || gotMissing.Status != RecordingCorrupted {
		t.Fatalf("expected corrupted statuses, got %q and %q", gotEmpty.Status, gotMissing.Status)
	}

	// Clean up those 3 test rows before testing retention precisely.
	for _, id := range []string{rValid.ID, rEmpty.ID, rMissing.ID} {
		if _, err := st.DeleteRecording(ctx, id); err != nil {
			t.Fatal(err)
		}
	}

	// Insert segments for retention testing:
	// 1. camShortRet 5 days old -> expired (camera override = 3 days), 1000 bytes
	// 2. camDefault 20 days old -> expired (default = 14 days), 2000 bytes
	// 3. camDefault 2 days old -> not expired, 3000 bytes (oldest remaining)
	// 4. camDefault 1 day old -> not expired, 3000 bytes
	// 5. camDefault active recording -> MUST NEVER be selected for retention!
	addSeg := func(camID, name string, age time.Duration, size int64, active bool) Recording {
		rec, err := st.CreateRecordingSegment(ctx, Recording{
			CameraID:  camID,
			Path:      filepath.Join(dir, name),
			StartedAt: baseTime.Add(-age),
		})
		if err != nil {
			t.Fatal(err)
		}
		if !active {
			rec, err = st.FinalizeRecordingSegment(ctx, rec.ID, baseTime.Add(-age+15*time.Minute), 900_000, size, RecordingCompleted, nil)
			if err != nil {
				t.Fatal(err)
			}
		}
		return rec
	}

	segShortExpired := addSeg(camShortRet.ID, "s1.mp4", 5*24*time.Hour, 1000, false)
	segDefaultExpired := addSeg(camDefault.ID, "s2.mp4", 20*24*time.Hour, 2000, false)
	segOldRemaining := addSeg(camDefault.ID, "s3.mp4", 2*24*time.Hour, 3000, false)
	segNewest := addSeg(camDefault.ID, "s4.mp4", 1*24*time.Hour, 3000, false)
	segActive := addSeg(camDefault.ID, "s5.mp4", 10*time.Minute, 5000, true)

	// Remaining non-expired completed bytes = 6000. With maxStorageBytes = 4000,
	// we must evict both expired segments PLUS segOldRemaining (oldest remaining, 3000 bytes)
	// leaving 3000 <= 4000, while keeping segNewest and segActive untouched.
	toDelete, err := st.SelectRecordingsForRetention(ctx, baseTime, 14, 4000, 0)
	if err != nil {
		t.Fatalf("SelectRecordingsForRetention: %v", err)
	}
	if len(toDelete) != 3 {
		t.Fatalf("expected 3 segments to delete, got %d: %+v", len(toDelete), toDelete)
	}
	gotIDs := map[string]bool{}
	for _, r := range toDelete {
		gotIDs[r.ID] = true
	}
	for _, wantID := range []string{segShortExpired.ID, segDefaultExpired.ID, segOldRemaining.ID} {
		if !gotIDs[wantID] {
			t.Fatalf("expected segment %s to be selected for deletion", wantID)
		}
	}
	if gotIDs[segNewest.ID] || gotIDs[segActive.ID] {
		t.Fatalf("newest or active segment must not be evicted: %+v", gotIDs)
	}

	// Verify pagination, summary, and path listing.
	page, total, err := st.ListRecordings(ctx, RecordingFilter{CameraID: camDefault.Slug, Limit: 2, Offset: 0})
	if err != nil || total != 4 || len(page) != 2 || page[0].CameraName != "Driveway" {
		t.Fatalf("ListRecordings: len=%d total=%d err=%v", len(page), total, err)
	}
	summary, err := st.RecordingSummary(ctx)
	if err != nil || summary.SegmentCount != 5 || summary.TotalBytes != 9000 {
		t.Fatalf("RecordingSummary: %+v err=%v", summary, err)
	}
	paths, err := st.ListCameraRecordingPaths(ctx, camDefault.ID)
	if err != nil || len(paths) != 4 {
		t.Fatalf("ListCameraRecordingPaths: len=%d err=%v", len(paths), err)
	}
}

func TestEventsAndOperationLogs(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	baseTime := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return baseTime }

	cam, err := st.CreateCamera(ctx, CameraInput{
		Name:     "Backyard",
		Protocol: ProtocolONVIF,
		Mode:     ModeEvent,
	})
	if err != nil {
		t.Fatal(err)
	}

	ev1, err := st.CreateEvent(ctx, Event{
		CameraID:   cam.ID,
		Type:       "motion",
		Source:     EventSourceONVIF,
		Summary:    "Motion detected",
		OccurredAt: baseTime.Add(-2 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	ev2, err := st.CreateEvent(ctx, Event{
		CameraID:   cam.Slug,
		Type:       "webhook",
		Source:     EventSourceWebhook,
		Summary:    "Doorbell ring",
		OccurredAt: baseTime.Add(-10 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}

	gotEv, err := st.GetEvent(ctx, ev1.ID)
	if err != nil || gotEv.CameraName != "Backyard" {
		t.Fatalf("GetEvent: %+v err=%v", gotEv, err)
	}
	list, total, err := st.ListEvents(ctx, EventFilter{CameraID: cam.ID, Type: "motion"})
	if err != nil || total != 1 || len(list) != 1 || list[0].ID != ev1.ID {
		t.Fatalf("ListEvents filtered: len=%d total=%d err=%v", len(list), total, err)
	}
	cnt, err := st.CountEventsSince(ctx, baseTime.Add(-time.Hour))
	if err != nil || cnt != 1 {
		t.Fatalf("CountEventsSince: got %d err=%v", cnt, err)
	}
	if _, err := st.DeleteEvent(ctx, ev2.ID); err != nil {
		t.Fatal(err)
	}

	// Operation logs.
	if err := st.AppendLog(ctx, OperationLog{
		ActorID:    "u1",
		ActorName:  "admin",
		Action:     "camera.create",
		TargetType: "camera",
		TargetID:   cam.ID,
		Detail:     "created backyard camera",
		CreatedAt:  baseTime.Add(-100 * 24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.AppendLog(ctx, OperationLog{
		ActorID:    "u1",
		ActorName:  "admin",
		Action:     "camera.update",
		TargetType: "camera",
		TargetID:   cam.ID,
		Detail:     "updated mode",
		CreatedAt:  baseTime,
	}); err != nil {
		t.Fatal(err)
	}

	logs, err := st.ListLogs(ctx, LogFilter{Query: "backyard"})
	if err != nil || len(logs) != 1 || logs[0].Action != "camera.create" {
		t.Fatalf("ListLogs search: %+v err=%v", logs, err)
	}
	pruned, err := st.PruneLogs(ctx, baseTime.Add(-90*24*time.Hour))
	if err != nil || pruned != 1 {
		t.Fatalf("PruneLogs: pruned=%d err=%v", pruned, err)
	}
}

func TestSchemaUpgradeEnsureColumns(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "legacy.db")

	// Seed a legacy database with old cameras and events tables missing v2 columns.
	rawDB, err := sql.Open("sqlite", sqliteDSN(dbPath))
	if err != nil {
		t.Fatalf("open legacy sqlite: %v", err)
	}
	legacyDDL := `
	CREATE TABLE cameras (
		id TEXT PRIMARY KEY, name TEXT NOT NULL, slug TEXT NOT NULL UNIQUE,
		protocol TEXT NOT NULL, mode TEXT NOT NULL, host TEXT NOT NULL DEFAULT '',
		onvif_port INTEGER NOT NULL DEFAULT 0, tapo_port INTEGER NOT NULL DEFAULT 0,
		main_stream_url TEXT NOT NULL DEFAULT '', sub_stream_url TEXT NOT NULL DEFAULT '',
		snapshot_url TEXT NOT NULL DEFAULT '', rtsp_transport TEXT NOT NULL DEFAULT 'tcp',
		username TEXT NOT NULL DEFAULT '', password TEXT NOT NULL DEFAULT '',
		tapo_password TEXT NOT NULL DEFAULT '', onvif_profile_main TEXT NOT NULL DEFAULT '',
		onvif_profile_sub TEXT NOT NULL DEFAULT '', retention_days INTEGER NOT NULL DEFAULT 0,
		capabilities_json TEXT NOT NULL DEFAULT '{}', device_info_json TEXT NOT NULL DEFAULT '{}',
		created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
	);
	CREATE TABLE events (
		id TEXT PRIMARY KEY, camera_id TEXT NOT NULL, type TEXT NOT NULL,
		source TEXT NOT NULL DEFAULT 'system', summary TEXT NOT NULL DEFAULT '',
		snapshot_path TEXT NOT NULL DEFAULT '', recording_id TEXT NOT NULL DEFAULT '',
		occurred_at INTEGER NOT NULL
	);
	INSERT INTO cameras (id, name, slug, protocol, mode, created_at, updated_at)
	VALUES ('cam-legacy', 'Legacy Cam', 'legacy-cam', 'rtsp', 'continuous', 1000, 1000);
	INSERT INTO events (id, camera_id, type, source, summary, occurred_at)
	VALUES ('ev-legacy', 'cam-legacy', 'motion', 'onvif', 'Old event', 2000);
	`
	if _, err := rawDB.ExecContext(ctx, legacyDDL); err != nil {
		_ = rawDB.Close()
		t.Fatalf("seed legacy schema: %v", err)
	}
	_ = rawDB.Close()

	st, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open upgraded store: %v", err)
	}
	defer func() { _ = st.Close() }()

	cam, err := st.GetCamera(ctx, "cam-legacy")
	if err != nil {
		t.Fatalf("GetCamera after upgrade: %v", err)
	}
	if cam.VideoTranscode != VideoTranscodeCopy || cam.AudioTranscode != AudioTranscodeCopy || !cam.NativeEventsEnabled || cam.AIDetectEnabled || !cam.BackupEnabled {
		t.Fatalf("unexpected upgraded camera defaults: %+v", cam)
	}
	if cam.BackupMode != BackupModeInherit || cam.EventSnapshotMode != SnapshotModeInherit ||
		cam.StoragePath != "" || cam.MaxStorageBytes != 0 || cam.EventSnapshotIntervalSec != 0 ||
		cam.AIMinConfidence != 0 || cam.BackupTargetIDs == nil || cam.AILabels == nil {
		t.Fatalf("unexpected upgraded camera override defaults: %+v", cam)
	}

	ev, err := st.GetEvent(ctx, "ev-legacy")
	if err != nil {
		t.Fatalf("GetEvent after upgrade: %v", err)
	}
	if ev.Detections == nil || len(ev.Detections) != 0 {
		t.Fatalf("expected non-nil empty detections slice after upgrade, got %#v", ev.Detections)
	}
}

func TestCameraTranscodeStreamInfoAndEventDetections(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	nativeOff := false
	backupOff := false
	cam, err := st.CreateCamera(ctx, CameraInput{
		Name:                "Garage Cam",
		Protocol:            ProtocolRTSP,
		Mode:                ModeContinuous,
		VideoTranscode:      VideoTranscodeH264,
		AudioTranscode:      AudioTranscodeAAC,
		TargetWidth:         1280,
		TargetHeight:        720,
		TargetBitrateKbps:   2048,
		NativeEventsEnabled: &nativeOff,
		AIDetectEnabled:     true,
		BackupEnabled:       &backupOff,
		StreamInfo: CameraStreamInfo{
			VideoCodec:      "hevc",
			VideoProfile:    "Main",
			Width:           2560,
			Height:          1440,
			FPS:             25,
			BitrateBps:      4096000,
			AudioCodec:      "pcm_alaw",
			AudioSampleRate: 8000,
			AudioChannels:   1,
		},
	})
	if err != nil {
		t.Fatalf("CreateCamera: %v", err)
	}
	if cam.VideoTranscode != VideoTranscodeH264 || cam.AudioTranscode != AudioTranscodeAAC || cam.TargetWidth != 1280 || cam.TargetHeight != 720 || cam.TargetBitrateKbps != 2048 {
		t.Fatalf("unexpected transcode config: %+v", cam)
	}
	if cam.NativeEventsEnabled || !cam.AIDetectEnabled || cam.BackupEnabled {
		t.Fatalf("unexpected camera booleans: %+v", cam)
	}
	if cam.StreamInfo.VideoCodec != "hevc" || cam.StreamInfo.AudioCodec != "pcm_alaw" || cam.StreamInfo.FPS != 25 {
		t.Fatalf("unexpected stream info: %+v", cam.StreamInfo)
	}

	// Update transcode & stream info partially.
	audioNone := AudioTranscodeNone
	backupOn := true
	updated, err := st.UpdateCamera(ctx, cam.ID, CameraUpdate{
		AudioTranscode: &audioNone,
		BackupEnabled:  &backupOn,
		StreamInfo: &CameraStreamInfo{
			VideoCodec: "h264",
			Width:      1920,
			Height:     1080,
			FPS:        30,
		},
	})
	if err != nil {
		t.Fatalf("UpdateCamera: %v", err)
	}
	if updated.AudioTranscode != AudioTranscodeNone || !updated.BackupEnabled || updated.StreamInfo.VideoCodec != "h264" {
		t.Fatalf("unexpected updated camera: %+v", updated)
	}

	// Invalid transcode rejected.
	badCodec := "vp9"
	if _, err := st.UpdateCamera(ctx, cam.ID, CameraUpdate{VideoTranscode: &badCodec}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bad video_transcode, got %v", err)
	}

	// Structured AI detections on events.
	ev, err := st.CreateEvent(ctx, Event{
		CameraID: cam.ID,
		Type:     "person",
		Source:   EventSourceAI,
		Summary:  "Person detected (92%)",
		Detections: []EventDetection{
			{Label: "person", Confidence: 0.92, Box: [4]float64{0.1, 0.2, 0.5, 0.9}},
		},
	})
	if err != nil {
		t.Fatalf("CreateEvent with detections: %v", err)
	}
	if len(ev.Detections) != 1 || ev.Detections[0].Label != "person" || ev.Detections[0].Box[2] != 0.5 {
		t.Fatalf("unexpected detections: %+v", ev.Detections)
	}

	// Empty detections always unmarshal as non-nil slice.
	evEmpty, err := st.CreateEvent(ctx, Event{
		CameraID: cam.ID,
		Type:     "motion",
		Source:   EventSourceONVIF,
	})
	if err != nil {
		t.Fatalf("CreateEvent without detections: %v", err)
	}
	if evEmpty.Detections == nil || len(evEmpty.Detections) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v", evEmpty.Detections)
	}
}

func TestBackupTargetsAndQueueLifecycle(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	now := time.Date(2026, 7, 10, 14, 30, 0, 0, time.UTC)
	st.now = func() time.Time { return now }

	// Create S3 and Octopus targets + one disabled target.
	s3Target, err := st.CreateBackupTarget(ctx, BackupTargetInput{
		Name:           "MinIO Archive",
		Type:           BackupTypeS3,
		Endpoint:       "http://127.0.0.1:9000/",
		Prefix:         "/site-a/owl/",
		S3Region:       "",
		S3Bucket:       "nvr-archive",
		S3AccessKey:    "minio-access",
		S3SecretKey:    "minio-secret-123",
		S3UsePathStyle: true,
	})
	if err != nil {
		t.Fatalf("CreateBackupTarget S3: %v", err)
	}
	if s3Target.S3Region != "us-east-1" || s3Target.Prefix != "site-a/owl" || s3Target.Endpoint != "http://127.0.0.1:9000" || !s3Target.HasSecret {
		t.Fatalf("unexpected S3 target normalization: %+v", s3Target)
	}
	// JSON serialization must never leak secrets.
	rawJSON, err := json.Marshal(s3Target)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawJSON), "minio-secret-123") {
		t.Fatalf("S3 secret leaked into JSON: %s", rawJSON)
	}

	octTarget, err := st.CreateBackupTarget(ctx, BackupTargetInput{
		Name:          "Tape Octopus",
		Type:          BackupTypeOctopus,
		Endpoint:      "http://127.0.0.1:8090",
		OctopusPool:   "cctv-lto",
		OctopusAPIKey: "oct_secret_key",
	})
	if err != nil {
		t.Fatalf("CreateBackupTarget Octopus: %v", err)
	}
	if octTarget.Prefix != "" || !octTarget.HasSecret {
		t.Fatalf("unexpected Octopus target: %+v", octTarget)
	}

	disabledBool := false
	disabledTarget, err := st.CreateBackupTarget(ctx, BackupTargetInput{
		Name:          "Paused Target",
		Type:          BackupTypeOctopus,
		Enabled:       &disabledBool,
		Endpoint:      "http://127.0.0.1:8091",
		OctopusPool:   "paused",
		OctopusAPIKey: "oct_paused",
	})
	if err != nil {
		t.Fatalf("CreateBackupTarget disabled: %v", err)
	}

	// Duplicate case-insensitive name rejected.
	if _, err := st.CreateBackupTarget(ctx, BackupTargetInput{
		Name:          "tape octopus",
		Type:          BackupTypeOctopus,
		Endpoint:      "http://127.0.0.1:8092",
		OctopusPool:   "dup",
		OctopusAPIKey: "key",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for duplicate target name, got %v", err)
	}

	// S3 endpoints with non-empty URL path, query, or fragment are rejected.
	for _, badEndpoint := range []string{
		"https://s3.custom-cloud.test/prefix",
		"https://s3.custom-cloud.test?foo=bar",
		"https://s3.custom-cloud.test#frag",
	} {
		if _, err := st.CreateBackupTarget(ctx, BackupTargetInput{
			Name:        "Bad S3 Endpoint",
			Type:        BackupTypeS3,
			Endpoint:    badEndpoint,
			S3Bucket:    "owl-bucket",
			S3AccessKey: "AKIA",
			S3SecretKey: "secret",
		}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected ErrInvalid for S3 endpoint %q, got %v", badEndpoint, err)
		}
	}

	// Update target with empty secret preserves existing secret.
	emptySecret := ""
	newPrefix := "owl-v2"
	updS3, err := st.UpdateBackupTarget(ctx, s3Target.ID, BackupTargetUpdate{
		Prefix:      &newPrefix,
		S3SecretKey: &emptySecret,
	})
	if err != nil {
		t.Fatalf("UpdateBackupTarget: %v", err)
	}
	if updS3.S3SecretKey != "minio-secret-123" || updS3.Prefix != "owl-v2" {
		t.Fatalf("secret should be preserved when empty update passed: %+v", updS3)
	}

	// Create two cameras: one with backup enabled (default), one with backup disabled.
	camBacked, err := st.CreateCamera(ctx, CameraInput{Name: "Front Door", Protocol: ProtocolRTSP, Mode: ModeContinuous})
	if err != nil {
		t.Fatal(err)
	}
	camNoBackup, err := st.CreateCamera(ctx, CameraInput{Name: "Private Room", Protocol: ProtocolRTSP, Mode: ModeContinuous, BackupEnabled: &disabledBool})
	if err != nil {
		t.Fatal(err)
	}

	rec1, err := st.CreateRecordingSegment(ctx, Recording{
		CameraID:  camBacked.ID,
		Path:      "/var/lib/owl/recordings/front-door/2026-07-10/20260710T143000Z.mp4",
		Status:    RecordingCompleted,
		StartedAt: now,
		SizeBytes: 204800,
	})
	if err != nil {
		t.Fatal(err)
	}
	recSkipped, err := st.CreateRecordingSegment(ctx, Recording{
		CameraID:  camNoBackup.ID,
		Path:      "/var/lib/owl/recordings/private-room/2026-07-10/20260710T143000Z.mp4",
		Status:    RecordingCompleted,
		StartedAt: now,
		SizeBytes: 102400,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Disabled backup camera enqueues 0 jobs.
	if n, err := st.EnqueueRecordingBackups(ctx, recSkipped.ID); err != nil || n != 0 {
		t.Fatalf("expected 0 enqueued for backup_enabled=false camera, got n=%d err=%v", n, err)
	}

	// Enabled camera enqueues 2 jobs (only for enabled targets) and is idempotent on repeat.
	if n, err := st.EnqueueRecordingBackups(ctx, rec1.ID); err != nil || n != 2 {
		t.Fatalf("expected 2 enqueued jobs, got n=%d err=%v", n, err)
	}
	if n, err := st.EnqueueRecordingBackups(ctx, rec1.ID); err != nil || n != 0 {
		t.Fatalf("repeat enqueue must be idempotent (0), got n=%d err=%v", n, err)
	}

	// Claim jobs, then test crash recovery (uploading -> pending).
	claimed, err := st.ClaimDueBackupJobs(ctx, now, 10)
	if err != nil || len(claimed) != 2 {
		t.Fatalf("ClaimDueBackupJobs: len=%d err=%v", len(claimed), err)
	}
	byType := map[string]ClaimedBackupJob{}
	for _, item := range claimed {
		byType[item.Target.Type] = item
	}
	if byType[BackupTypeS3].Job.RemoteKey != "owl-v2/front-door/2026-07-10/20260710T143000Z.mp4" {
		t.Fatalf("unexpected S3 remote key: %q", byType[BackupTypeS3].Job.RemoteKey)
	}
	if byType[BackupTypeOctopus].Job.RemoteKey != "front-door/2026-07-10/20260710T143000Z.mp4" {
		t.Fatalf("unexpected Octopus remote key: %q", byType[BackupTypeOctopus].Job.RemoteKey)
	}

	// Clearing an existing prefix must persist "" instead of snapping back to a default.
	emptyPrefix := ""
	clearedS3, err := st.UpdateBackupTarget(ctx, s3Target.ID, BackupTargetUpdate{
		Prefix: &emptyPrefix,
	})
	if err != nil {
		t.Fatalf("UpdateBackupTarget clear prefix: %v", err)
	}
	if clearedS3.Prefix != "" {
		t.Fatalf("expected cleared prefix to stay empty, got %q", clearedS3.Prefix)
	}
	if recovered, err := st.RecoverInterruptedBackups(ctx); err != nil || recovered != 2 {
		t.Fatalf("RecoverInterruptedBackups: got %d err=%v", recovered, err)
	}

	// Re-claim and complete S3, fail Octopus with future retry time.
	claimed, err = st.ClaimDueBackupJobs(ctx, now, 10)
	if err != nil || len(claimed) != 2 {
		t.Fatalf("second ClaimDueBackupJobs: len=%d err=%v", len(claimed), err)
	}
	byType = map[string]ClaimedBackupJob{}
	for _, item := range claimed {
		byType[item.Target.Type] = item
	}
	s3Job := byType[BackupTypeS3].Job
	octJob := byType[BackupTypeOctopus].Job
	if err := st.CompleteBackupJob(ctx, s3Job.ID, 204800); err != nil {
		t.Fatalf("CompleteBackupJob: %v", err)
	}
	retryAt := now.Add(time.Minute)
	if err := st.FailBackupJob(ctx, octJob.ID, "temporary 503", &retryAt); err != nil {
		t.Fatalf("FailBackupJob: %v", err)
	}

	// Recording should now report BackedUpCount == 1.
	reloadedRec, err := st.GetRecording(ctx, rec1.ID)
	if err != nil || reloadedRec.BackedUpCount != 1 {
		t.Fatalf("expected BackedUpCount=1, got %+v err=%v", reloadedRec, err)
	}

	// Not due yet at now; due at now + 2m.
	if dueNow, err := st.ClaimDueBackupJobs(ctx, now, 10); err != nil || len(dueNow) != 0 {
		t.Fatalf("expected 0 due before retryAt, got %d err=%v", len(dueNow), err)
	}
	dueLater, err := st.ClaimDueBackupJobs(ctx, now.Add(2*time.Minute), 10)
	if err != nil || len(dueLater) != 1 || dueLater[0].Job.ID != octJob.ID {
		t.Fatalf("expected failed job to be reclaimed after retryAt: %+v err=%v", dueLater, err)
	}
	// Mark permanently failed (nextAttemptAt = nil), then verify RetryFailedBackups resets it.
	if err := st.FailBackupJob(ctx, dueLater[0].Job.ID, "exhausted", nil); err != nil {
		t.Fatal(err)
	}
	if dueExhausted, err := st.ClaimDueBackupJobs(ctx, now.Add(time.Hour), 10); err != nil || len(dueExhausted) != 0 {
		t.Fatalf("permanently failed job must not auto-claim: len=%d err=%v", len(dueExhausted), err)
	}
	if retried, err := st.RetryFailedBackups(ctx, octTarget.ID); err != nil || retried != 1 {
		t.Fatalf("RetryFailedBackups: retried=%d err=%v", retried, err)
	}

	// Verify list, summary, and target deletion.
	jobs, total, err := st.ListBackupJobs(ctx, BackupJobFilter{RecordingID: rec1.ID})
	if err != nil || total != 2 || len(jobs) != 2 {
		t.Fatalf("ListBackupJobs: len=%d total=%d err=%v", len(jobs), total, err)
	}
	sum, err := st.GetBackupSummary(ctx)
	if err != nil {
		t.Fatalf("GetBackupSummary: %v", err)
	}
	if sum.TargetsTotal != 3 || sum.TargetsEnabled != 2 || sum.Succeeded != 1 || sum.Pending != 1 || sum.UploadedBytes != 204800 {
		t.Fatalf("unexpected backup summary: %+v", sum)
	}
	if err := st.DeleteBackupTarget(ctx, disabledTarget.ID); err != nil {
		t.Fatalf("DeleteBackupTarget: %v", err)
	}
	targets, err := st.ListBackupTargets(ctx)
	if err != nil || len(targets) != 2 {
		t.Fatalf("ListBackupTargets after delete: len=%d err=%v", len(targets), err)
	}
}

func TestRecoverInterruptedRecordingsEnqueuesBackups(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	dir := t.TempDir()
	now := time.Date(2026, 7, 12, 10, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return now }

	if _, err := st.CreateBackupTarget(ctx, BackupTargetInput{
		Name:          "Recovery Octopus",
		Type:          BackupTypeOctopus,
		Endpoint:      "http://127.0.0.1:8099",
		OctopusPool:   "lto",
		OctopusAPIKey: "oct_key",
	}); err != nil {
		t.Fatal(err)
	}

	camBacked, err := st.CreateCamera(ctx, CameraInput{Name: "Entry", Protocol: ProtocolRTSP, Mode: ModeContinuous})
	if err != nil {
		t.Fatal(err)
	}
	backupOff := false
	camNoBackup, err := st.CreateCamera(ctx, CameraInput{Name: "Local Only", Protocol: ProtocolRTSP, Mode: ModeContinuous, BackupEnabled: &backupOff})
	if err != nil {
		t.Fatal(err)
	}

	validFMP4 := append(
		buildTestFMP4Init(testTrackSpec{trackID: 1, timescale: 90000, handler: "vide"}),
		buildTestFMP4Fragment(testFragSpec{
			seq:             1,
			trackID:         1,
			baseDecodeTime:  0,
			sampleDurations: []uint32{90000},
		})...,
	)
	okPath := filepath.Join(dir, "recovered.mp4")
	if err := os.WriteFile(okPath, validFMP4, 0o600); err != nil {
		t.Fatal(err)
	}
	noBackupPath := filepath.Join(dir, "local-only.mp4")
	if err := os.WriteFile(noBackupPath, validFMP4, 0o600); err != nil {
		t.Fatal(err)
	}
	missingPath := filepath.Join(dir, "corrupted.mp4")

	recOK, err := st.CreateRecordingSegment(ctx, Recording{CameraID: camBacked.ID, Path: okPath, StartedAt: now.Add(-10 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateRecordingSegment(ctx, Recording{CameraID: camNoBackup.ID, Path: noBackupPath, StartedAt: now.Add(-10 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateRecordingSegment(ctx, Recording{CameraID: camBacked.ID, Path: missingPath, StartedAt: now.Add(-10 * time.Minute)}); err != nil {
		t.Fatal(err)
	}

	recovered, corrupted, err := st.RecoverInterruptedRecordings(ctx)
	if err != nil || recovered != 2 || corrupted != 1 {
		t.Fatalf("RecoverInterruptedRecordings: recovered=%d corrupted=%d err=%v", recovered, corrupted, err)
	}

	jobs, total, err := st.ListBackupJobs(ctx, BackupJobFilter{})
	if err != nil {
		t.Fatalf("ListBackupJobs: %v", err)
	}
	if total != 1 || len(jobs) != 1 || jobs[0].RecordingID != recOK.ID || jobs[0].Status != BackupStatusPending || jobs[0].SizeBytes != int64(len(validFMP4)) {
		t.Fatalf("expected exactly 1 pending backup job for recovered backed-up segment, got total=%d jobs=%+v", total, jobs)
	}
}

func TestSystemSettingsSeedGetUpdateAndValidation(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	fallback := SystemSettings{
		MinFreeBytes:                1073741824,
		MinFreePercent:              5.0,
		MaxStorageBytes:             0,
		DefaultRetentionDays:        14,
		EventSnapshotMinIntervalSec: 5,
	}

	got, err := st.GetSystemSettings(ctx, fallback)
	if err != nil {
		t.Fatalf("GetSystemSettings before seed: %v", err)
	}
	if got != fallback {
		t.Fatalf("expected fallback %+v, got %+v", fallback, got)
	}

	if err := st.SeedSystemSettingsDefaults(ctx, fallback); err != nil {
		t.Fatalf("SeedSystemSettingsDefaults: %v", err)
	}

	// Update a subset of settings at runtime.
	newPct := 12.5
	newMax := int64(50_000_000_000)
	newInterval := 15
	updated, err := st.UpdateSystemSettings(ctx, fallback, SystemSettingsUpdate{
		MinFreePercent:              &newPct,
		MaxStorageBytes:             &newMax,
		EventSnapshotMinIntervalSec: &newInterval,
	})
	if err != nil {
		t.Fatalf("UpdateSystemSettings: %v", err)
	}
	if updated.MinFreePercent != 12.5 || updated.MaxStorageBytes != 50_000_000_000 || updated.EventSnapshotMinIntervalSec != 15 ||
		updated.MinFreeBytes != fallback.MinFreeBytes || updated.DefaultRetentionDays != fallback.DefaultRetentionDays {
		t.Fatalf("unexpected updated settings: %+v", updated)
	}

	// Re-seeding with different TOML defaults must NOT overwrite runtime admin edits.
	newDefaults := SystemSettings{
		MinFreeBytes:                2048,
		MinFreePercent:              2.0,
		MaxStorageBytes:             999,
		DefaultRetentionDays:        30,
		EventSnapshotMinIntervalSec: 1,
	}
	if err := st.SeedSystemSettingsDefaults(ctx, newDefaults); err != nil {
		t.Fatalf("second SeedSystemSettingsDefaults: %v", err)
	}
	afterReseed, err := st.GetSystemSettings(ctx, newDefaults)
	if err != nil {
		t.Fatalf("GetSystemSettings after reseed: %v", err)
	}
	if afterReseed != updated {
		t.Fatalf("reseed overwrote persisted settings: got %+v want %+v", afterReseed, updated)
	}

	// Validation errors.
	negBytes := int64(-1)
	badPctHigh := 95.5
	badPctLow := -0.1
	badRetDays := 0
	badInterval := -1
	invalidUpdates := []SystemSettingsUpdate{
		{MinFreeBytes: &negBytes},
		{MinFreePercent: &badPctHigh},
		{MinFreePercent: &badPctLow},
		{MaxStorageBytes: &negBytes},
		{DefaultRetentionDays: &badRetDays},
		{EventSnapshotMinIntervalSec: &badInterval},
	}
	for i, u := range invalidUpdates {
		if _, err := st.UpdateSystemSettings(ctx, fallback, u); !errors.Is(err, ErrInvalid) {
			t.Fatalf("case %d: expected ErrInvalid, got %v", i, err)
		}
	}
}

func TestCameraOverridesAndBackupModeSync(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	// Legacy BackupEnabled=false with empty BackupMode resolves to BackupModeDisabled.
	falseVal := false
	trueVal := true
	camDisabled, err := st.CreateCamera(ctx, CameraInput{
		Name:          "Legacy Disabled Backup",
		Protocol:      ProtocolRTSP,
		Mode:          ModeContinuous,
		BackupEnabled: &falseVal,
	})
	if err != nil {
		t.Fatalf("CreateCamera legacy disabled: %v", err)
	}
	if camDisabled.BackupMode != BackupModeDisabled || camDisabled.BackupEnabled {
		t.Fatalf("expected backup_mode=disabled and backup_enabled=false, got %+v", camDisabled)
	}
	if camDisabled.EffectiveStorageDir("/var/lib/owl/recordings") != "/var/lib/owl/recordings" {
		t.Fatalf("unexpected EffectiveStorageDir fallback: %q", camDisabled.EffectiveStorageDir("/var/lib/owl/recordings"))
	}

	// Full overrides camera.
	camCustom, err := st.CreateCamera(ctx, CameraInput{
		Name:                     "Patio Cam",
		Protocol:                 ProtocolRTSP,
		Mode:                     ModeContinuous,
		StoragePath:              "/mnt/hdd/patio/",
		MaxStorageBytes:          10_000_000,
		BackupMode:               BackupModeCustom,
		BackupTargetIDs:          []string{" tgt-1 ", "tgt-2", "tgt-1", ""},
		EventSnapshotMode:        SnapshotModeOn,
		EventSnapshotIntervalSec: 12,
		AIMinConfidence:          0.72,
		AILabels:                 []string{" Cat ", "person", "cat", ""},
	})
	if err != nil {
		t.Fatalf("CreateCamera overrides: %v", err)
	}
	if camCustom.StoragePath != "/mnt/hdd/patio" || camCustom.MaxStorageBytes != 10_000_000 ||
		camCustom.BackupMode != BackupModeCustom || !camCustom.BackupEnabled ||
		len(camCustom.BackupTargetIDs) != 2 || camCustom.BackupTargetIDs[0] != "tgt-1" || camCustom.BackupTargetIDs[1] != "tgt-2" ||
		camCustom.EventSnapshotMode != SnapshotModeOn || camCustom.EventSnapshotIntervalSec != 12 ||
		camCustom.AIMinConfidence != 0.72 || len(camCustom.AILabels) != 2 || camCustom.AILabels[0] != "cat" || camCustom.AILabels[1] != "person" {
		t.Fatalf("unexpected custom camera fields: %+v", camCustom)
	}
	if camCustom.EffectiveStorageDir("/var/lib/owl/recordings") != "/mnt/hdd/patio" {
		t.Fatalf("expected custom EffectiveStorageDir, got %q", camCustom.EffectiveStorageDir("/var/lib/owl/recordings"))
	}

	// Updating BackupEnabled=true on a custom camera preserves BackupModeCustom.
	updCustom, err := st.UpdateCamera(ctx, camCustom.ID, CameraUpdate{BackupEnabled: &trueVal})
	if err != nil {
		t.Fatalf("UpdateCamera BackupEnabled=true: %v", err)
	}
	if updCustom.BackupMode != BackupModeCustom || !updCustom.BackupEnabled {
		t.Fatalf("expected BackupModeCustom preserved, got %+v", updCustom)
	}

	// Updating BackupMode=disabled syncs BackupEnabled=false.
	modeDisabled := BackupModeDisabled
	updDisabled, err := st.UpdateCamera(ctx, camCustom.ID, CameraUpdate{BackupMode: &modeDisabled})
	if err != nil {
		t.Fatalf("UpdateCamera BackupMode=disabled: %v", err)
	}
	if updDisabled.BackupMode != BackupModeDisabled || updDisabled.BackupEnabled {
		t.Fatalf("expected disabled sync, got %+v", updDisabled)
	}

	// Updating BackupEnabled=true from disabled switches to BackupModeInherit.
	updReenabled, err := st.UpdateCamera(ctx, camCustom.ID, CameraUpdate{BackupEnabled: &trueVal})
	if err != nil {
		t.Fatalf("UpdateCamera re-enable: %v", err)
	}
	if updReenabled.BackupMode != BackupModeInherit || !updReenabled.BackupEnabled {
		t.Fatalf("expected inherit on re-enable, got %+v", updReenabled)
	}

	// Validation errors.
	invalidInputs := []CameraInput{
		{Name: "Bad Rel Path", StoragePath: "relative/dir"},
		{Name: "Bad Traversal", StoragePath: "/mnt/hdd/../etc"},
		{Name: "Bad Quota", MaxStorageBytes: -10},
		{Name: "Bad Backup Mode", BackupMode: "always"},
		{Name: "Bad Snap Mode", EventSnapshotMode: "maybe"},
		{Name: "Bad Snap Interval", EventSnapshotIntervalSec: -1},
		{Name: "Bad AI Conf Low", AIMinConfidence: 0.01},
		{Name: "Bad AI Conf High", AIMinConfidence: 1.0},
	}
	for _, in := range invalidInputs {
		if _, err := st.CreateCamera(ctx, in); !errors.Is(err, ErrInvalid) {
			t.Fatalf("input %q: expected ErrInvalid, got %v", in.Name, err)
		}
	}
}

func TestPerCameraBackupRouting(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	now := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return now }

	t1, err := st.CreateBackupTarget(ctx, BackupTargetInput{
		Name: "S3 Primary", Type: BackupTypeS3, Endpoint: "http://127.0.0.1:9001",
		S3Bucket: "b1", S3AccessKey: "ak", S3SecretKey: "sk",
	})
	if err != nil {
		t.Fatal(err)
	}
	t2, err := st.CreateBackupTarget(ctx, BackupTargetInput{
		Name: "Octopus Archive", Type: BackupTypeOctopus, Endpoint: "http://127.0.0.1:9002",
		OctopusPool: "p1", OctopusAPIKey: "k1",
	})
	if err != nil {
		t.Fatal(err)
	}
	disabled := false
	t3, err := st.CreateBackupTarget(ctx, BackupTargetInput{
		Name: "Disabled Target", Type: BackupTypeOctopus, Enabled: &disabled,
		Endpoint: "http://127.0.0.1:9003", OctopusPool: "p2", OctopusAPIKey: "k2",
	})
	if err != nil {
		t.Fatal(err)
	}

	camInherit, err := st.CreateCamera(ctx, CameraInput{Name: "Cam Inherit", Mode: ModeContinuous, BackupMode: BackupModeInherit})
	if err != nil {
		t.Fatal(err)
	}
	camDisabled, err := st.CreateCamera(ctx, CameraInput{Name: "Cam Disabled", Mode: ModeContinuous, BackupMode: BackupModeDisabled})
	if err != nil {
		t.Fatal(err)
	}
	camCustom, err := st.CreateCamera(ctx, CameraInput{
		Name: "Cam Custom", Mode: ModeContinuous, BackupMode: BackupModeCustom,
		BackupTargetIDs: []string{t2.ID, t3.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	camCustomEmpty, err := st.CreateCamera(ctx, CameraInput{
		Name: "Cam Custom Empty", Mode: ModeContinuous, BackupMode: BackupModeCustom,
	})
	if err != nil {
		t.Fatal(err)
	}

	makeRec := func(camID, path string) Recording {
		r, err := st.CreateRecordingSegment(ctx, Recording{
			CameraID: camID, Path: path, Status: RecordingCompleted, StartedAt: now, SizeBytes: 1024,
		})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	rInherit := makeRec(camInherit.ID, "/rec/inherit.mp4")
	rDisabled := makeRec(camDisabled.ID, "/rec/disabled.mp4")
	rCustom := makeRec(camCustom.ID, "/rec/custom.mp4")
	rCustomEmpty := makeRec(camCustomEmpty.ID, "/rec/custom-empty.mp4")

	if n, err := st.EnqueueRecordingBackups(ctx, rInherit.ID); err != nil || n != 2 {
		t.Fatalf("inherit expected 2 jobs, got n=%d err=%v", n, err)
	}
	if n, err := st.EnqueueRecordingBackups(ctx, rDisabled.ID); err != nil || n != 0 {
		t.Fatalf("disabled expected 0 jobs, got n=%d err=%v", n, err)
	}
	if n, err := st.EnqueueRecordingBackups(ctx, rCustom.ID); err != nil || n != 1 {
		t.Fatalf("custom expected 1 job (enabled t2 only), got n=%d err=%v", n, err)
	}
	if n, err := st.EnqueueRecordingBackups(ctx, rCustomEmpty.ID); err != nil || n != 0 {
		t.Fatalf("custom empty expected 0 jobs, got n=%d err=%v", n, err)
	}

	customJobs, _, err := st.ListBackupJobs(ctx, BackupJobFilter{RecordingID: rCustom.ID})
	if err != nil || len(customJobs) != 1 || customJobs[0].TargetID != t2.ID || customJobs[0].TargetID == t1.ID {
		t.Fatalf("expected custom job targeting only t2 (%s), got %+v err=%v", t2.ID, customJobs, err)
	}
}

func TestMultiDiskRetentionPlan(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	now := time.Date(2026, 8, 10, 12, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return now }

	// Camera A: global dir, per-camera max quota = 5000 bytes.
	camA, err := st.CreateCamera(ctx, CameraInput{
		Name: "Cam A", Mode: ModeContinuous, MaxStorageBytes: 5000,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Camera B: dedicated HDD storage_path, retention override = 5 days.
	camB, err := st.CreateCamera(ctx, CameraInput{
		Name: "Cam B", Mode: ModeContinuous, StoragePath: "/mnt/hdd/cam-b", RetentionDays: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Camera C: nested mount under global recordings dir to verify longest-prefix match.
	camC, err := st.CreateCamera(ctx, CameraInput{
		Name: "Cam C", Mode: ModeContinuous, StoragePath: "/mnt/ssd/recordings/archive",
	})
	if err != nil {
		t.Fatal(err)
	}

	addSeg := func(camID, path string, age time.Duration, size int64, status string) Recording {
		rec, err := st.CreateRecordingSegment(ctx, Recording{
			CameraID: camID, Path: path, StartedAt: now.Add(-age), Status: status, SizeBytes: size,
		})
		if err != nil {
			t.Fatal(err)
		}
		if status != RecordingActive {
			rec, err = st.FinalizeRecordingSegment(ctx, rec.ID, now.Add(-age+15*time.Minute), 900_000, size, status, nil)
			if err != nil {
				t.Fatal(err)
			}
		}
		return rec
	}

	// Age-expired segments:
	aExpired := addSeg(camA.ID, "/mnt/ssd/recordings/a-old.mp4", 20*24*time.Hour, 2000, RecordingCompleted)
	bExpired := addSeg(camB.ID, "/mnt/hdd/cam-b/b-old.mp4", 6*24*time.Hour, 2000, RecordingCompleted)

	// Camera A remaining = 9000B > 5000B cap -> a1 (3000) & a2 (3000) evicted, a3 (3000) kept.
	a1 := addSeg(camA.ID, "/mnt/ssd/recordings/a1.mp4", 4*24*time.Hour, 3000, RecordingCompleted)
	a2 := addSeg(camA.ID, "/mnt/ssd/recordings/a2.mp4", 3*24*time.Hour, 3000, RecordingCompleted)
	a3 := addSeg(camA.ID, "/mnt/ssd/recordings/a3.mp4", 36*time.Hour, 3000, RecordingCompleted)

	// Camera B remaining = 8000B; disk pressure on /mnt/hdd/cam-b is 5000B.
	// bExpired already freed 2000B on /mnt/hdd/cam-b, so 3000B left -> b1 (4000B) evicted, b2 (4000B) kept!
	b1 := addSeg(camB.ID, "/mnt/hdd/cam-b/b1.mp4", 3*24*time.Hour, 4000, RecordingCompleted)
	b2 := addSeg(camB.ID, "/mnt/hdd/cam-b/b2.mp4", 1*24*time.Hour, 4000, RecordingCompleted)

	// Camera C on nested mount /mnt/ssd/recordings/archive: disk pressure 2500B -> c1 evicted, c2 kept.
	c1 := addSeg(camC.ID, "/mnt/ssd/recordings/archive/c1.mp4", 2*24*time.Hour, 3000, RecordingCompleted)
	c2 := addSeg(camC.ID, "/mnt/ssd/recordings/archive/c2.mp4", 12*time.Hour, 3000, RecordingCompleted)

	// Active recording must never be evicted.
	activeSeg := addSeg(camA.ID, "/mnt/ssd/recordings/active.mp4", 5*time.Minute, 9000, RecordingActive)

	// Remaining after age + per-cam + per-disk: a3 (3000) + b2 (4000) + c2 (3000) = 10000B.
	// Set GlobalMaxBytes = 10000 so global cap doesn't force extra evictions beyond rules 1, 2, 4.
	selected, err := st.SelectRecordingsForRetentionPlan(ctx, RetentionPlanInput{
		Now:                  now,
		DefaultRetentionDays: 14,
		GlobalMaxBytes:       10000,
		GlobalRecordingsDir:  "/mnt/ssd/recordings",
		DiskPressures: []DiskPressure{
			{RootDir: "/mnt/hdd/cam-b", BytesToFree: 5000},
			{RootDir: "/mnt/ssd/recordings/archive", BytesToFree: 2500},
		},
	})
	if err != nil {
		t.Fatalf("SelectRecordingsForRetentionPlan: %v", err)
	}

	gotSet := make(map[string]bool, len(selected))
	for _, r := range selected {
		if gotSet[r.ID] {
			t.Fatalf("duplicate recording in retention plan: %s", r.ID)
		}
		gotSet[r.ID] = true
	}
	wantEvicted := []string{aExpired.ID, bExpired.ID, a1.ID, a2.ID, b1.ID, c1.ID}
	wantKept := []string{a3.ID, b2.ID, c2.ID, activeSeg.ID}
	if len(selected) != len(wantEvicted) {
		t.Fatalf("expected %d evicted recordings, got %d: %+v", len(wantEvicted), len(selected), selected)
	}
	for _, id := range wantEvicted {
		if !gotSet[id] {
			t.Fatalf("expected %s to be evicted", id)
		}
	}
	for _, id := range wantKept {
		if gotSet[id] {
			t.Fatalf("expected %s to be kept", id)
		}
	}

	// Now tighten GlobalMaxBytes to 7500 (must evict oldest remaining among a3/b2/c2 -> a3 at 36h ago, leaving 7000B <= 7500B).
	selectedTight, err := st.SelectRecordingsForRetentionPlan(ctx, RetentionPlanInput{
		Now:                  now,
		DefaultRetentionDays: 14,
		GlobalMaxBytes:       7500,
		GlobalRecordingsDir:  "/mnt/ssd/recordings",
		DiskPressures: []DiskPressure{
			{RootDir: "/mnt/hdd/cam-b", BytesToFree: 5000},
			{RootDir: "/mnt/ssd/recordings/archive", BytesToFree: 2500},
		},
	})
	if err != nil {
		t.Fatalf("SelectRecordingsForRetentionPlan tight: %v", err)
	}
	if len(selectedTight) != len(wantEvicted)+1 {
		t.Fatalf("expected %d evicted under tight global cap, got %d", len(wantEvicted)+1, len(selectedTight))
	}
	foundA3 := false
	for _, r := range selectedTight {
		if r.ID == a3.ID {
			foundA3 = true
		}
	}
	if !foundA3 {
		t.Fatalf("expected oldest remaining segment a3 (%s) to be evicted under tight global cap", a3.ID)
	}
}

func TestEvictRecordingWithEventsAndPruneOrphans(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	now := time.Date(2026, 8, 15, 12, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return now }

	cam1, err := st.CreateCamera(ctx, CameraInput{Name: "Driveway", Mode: ModeContinuous})
	if err != nil {
		t.Fatal(err)
	}
	cam2, err := st.CreateCamera(ctx, CameraInput{Name: "Garden", Mode: ModeWatchOnly, RetentionDays: 3})
	if err != nil {
		t.Fatal(err)
	}

	rec1, err := st.CreateRecordingSegment(ctx, Recording{
		CameraID: cam1.ID, Path: "/rec/r1.mp4", StartedAt: now.Add(-30 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	rec1, err = st.FinalizeRecordingSegment(ctx, rec1.ID, now.Add(-15*time.Minute), 900_000, 4096, RecordingCompleted, nil)
	if err != nil {
		t.Fatal(err)
	}
	rec2, err := st.CreateRecordingSegment(ctx, Recording{
		CameraID: cam1.ID, Path: "/rec/r2.mp4", StartedAt: now.Add(-15 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	rec2, err = st.FinalizeRecordingSegment(ctx, rec2.ID, now, 900_000, 4096, RecordingCompleted, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Event linked explicitly by recording_id (even outside time window).
	evLinked, err := st.CreateEvent(ctx, Event{
		CameraID: cam1.ID, Type: "motion", RecordingID: rec1.ID,
		SnapshotPath: "/snaps/linked.jpg", OccurredAt: now.Add(-35 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	// Event overlapping rec1's [StartedAt, EndedAt] window without recording_id.
	evWindow, err := st.CreateEvent(ctx, Event{
		CameraID: cam1.ID, Type: "person", SnapshotPath: "/snaps/window.jpg",
		OccurredAt: now.Add(-20 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	// Event for another camera at the same timestamp must survive.
	evOtherCam, err := st.CreateEvent(ctx, Event{
		CameraID: cam2.ID, Type: "cat", SnapshotPath: "/snaps/other-cam.jpg",
		OccurredAt: now.Add(-20 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	// Event in rec2 must survive.
	evRec2, err := st.CreateEvent(ctx, Event{
		CameraID: cam1.ID, Type: "car", RecordingID: rec2.ID,
		SnapshotPath: "/snaps/rec2.jpg", OccurredAt: now.Add(-5 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}

	evictedRec, snaps, deletedEvents, err := st.EvictRecordingWithEvents(ctx, rec1.ID)
	if err != nil {
		t.Fatalf("EvictRecordingWithEvents: %v", err)
	}
	if evictedRec.ID != rec1.ID || deletedEvents != 2 || len(snaps) != 2 {
		t.Fatalf("unexpected eviction result: rec=%s deletedEvents=%d snaps=%v", evictedRec.ID, deletedEvents, snaps)
	}
	snapSet := map[string]bool{}
	for _, p := range snaps {
		snapSet[p] = true
	}
	if !snapSet["/snaps/linked.jpg"] || !snapSet["/snaps/window.jpg"] {
		t.Fatalf("expected linked and window snapshot paths, got %v", snaps)
	}
	if _, err := st.GetRecording(ctx, rec1.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected rec1 deleted, got %v", err)
	}
	if _, err := st.GetEvent(ctx, evLinked.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected evLinked deleted, got %v", err)
	}
	if _, err := st.GetEvent(ctx, evWindow.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected evWindow deleted, got %v", err)
	}
	if _, err := st.GetEvent(ctx, evOtherCam.ID); err != nil {
		t.Fatalf("other camera event must survive: %v", err)
	}
	if _, err := st.GetEvent(ctx, evRec2.ID); err != nil {
		t.Fatalf("later recording event must survive: %v", err)
	}

	// PruneExpiredOrphanEvents: add expired orphan events for both cameras (default 14d & cam2 3d).
	if _, err := st.CreateEvent(ctx, Event{
		CameraID: cam1.ID, Type: "motion", SnapshotPath: "/snaps/old-cam1.jpg",
		OccurredAt: now.Add(-20 * 24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateEvent(ctx, Event{
		CameraID: cam2.ID, Type: "cat", SnapshotPath: "/snaps/old-cam2.jpg",
		OccurredAt: now.Add(-5 * 24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	orphanSnaps, orphanDeleted, err := st.PruneExpiredOrphanEvents(ctx, now, 14)
	if err != nil {
		t.Fatalf("PruneExpiredOrphanEvents: %v", err)
	}
	if orphanDeleted != 2 || len(orphanSnaps) != 2 {
		t.Fatalf("expected 2 expired orphan events pruned, got count=%d snaps=%v", orphanDeleted, orphanSnaps)
	}
	// Recent events must still exist.
	remaining, total, err := st.ListEvents(ctx, EventFilter{})
	if err != nil || total != 2 || len(remaining) != 2 {
		t.Fatalf("expected 2 recent events surviving, got total=%d len=%d err=%v", total, len(remaining), err)
	}
}

func TestEventFilterLabelAndHasSnapshot(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	now := time.Date(2026, 8, 20, 9, 0, 0, 0, time.UTC)

	cam, err := st.CreateCamera(ctx, CameraInput{Name: "Balcony", Mode: ModeWatchOnly})
	if err != nil {
		t.Fatal(err)
	}

	evCatSnap, err := st.CreateEvent(ctx, Event{
		CameraID:     cam.ID,
		Type:         "ai_detect",
		Source:       EventSourceAI,
		SnapshotPath: "/snaps/cat1.jpg",
		Detections:   []EventDetection{{Label: "cat", Confidence: 0.91, Box: [4]float64{0.1, 0.1, 0.4, 0.5}}},
		OccurredAt:   now.Add(-5 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	evCatNoSnap, err := st.CreateEvent(ctx, Event{
		CameraID:   cam.ID,
		Type:       "ai_detect",
		Source:     EventSourceAI,
		Detections: []EventDetection{{Label: "Cat", Confidence: 0.87, Box: [4]float64{0.2, 0.2, 0.5, 0.6}}},
		OccurredAt: now.Add(-4 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateEvent(ctx, Event{
		CameraID:     cam.ID,
		Type:         "ai_detect",
		Source:       EventSourceAI,
		SnapshotPath: "/snaps/caterpillar.jpg",
		Detections:   []EventDetection{{Label: "caterpillar", Confidence: 0.90, Box: [4]float64{0.1, 0.1, 0.2, 0.2}}},
		OccurredAt:   now.Add(-3 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	evTypeCatSnap, err := st.CreateEvent(ctx, Event{
		CameraID:     cam.ID,
		Type:         "Cat",
		Source:       EventSourceTapo,
		SnapshotPath: "/snaps/cat-type.jpg",
		OccurredAt:   now.Add(-2 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateEvent(ctx, Event{
		CameraID:     cam.ID,
		Type:         "ai_detect",
		Source:       EventSourceAI,
		SnapshotPath: "/snaps/person.jpg",
		Detections:   []EventDetection{{Label: "person", Confidence: 0.94, Box: [4]float64{0.1, 0.1, 0.6, 0.8}}},
		OccurredAt:   now.Add(-1 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	trueVal := true
	falseVal := false

	// Label="cat" + HasSnapshot=true -> matches evCatSnap + evTypeCatSnap (excludes evCatNoSnap, caterpillar, person).
	list, total, err := st.ListEvents(ctx, EventFilter{Label: "cat", HasSnapshot: &trueVal})
	if err != nil {
		t.Fatalf("ListEvents label+snapshot: %v", err)
	}
	if total != 2 || len(list) != 2 || list[0].ID != evTypeCatSnap.ID || list[1].ID != evCatSnap.ID {
		t.Fatalf("unexpected cat+snapshot results: total=%d list=%+v", total, list)
	}

	// Label="CAT" + HasSnapshot=false -> matches only evCatNoSnap.
	listNoSnap, totalNoSnap, err := st.ListEvents(ctx, EventFilter{Label: "CAT", HasSnapshot: &falseVal})
	if err != nil || totalNoSnap != 1 || len(listNoSnap) != 1 || listNoSnap[0].ID != evCatNoSnap.ID {
		t.Fatalf("unexpected cat+no-snapshot results: total=%d list=%+v err=%v", totalNoSnap, listNoSnap, err)
	}

	// Wildcard escaping check.
	listWild, totalWild, err := st.ListEvents(ctx, EventFilter{Label: "c%t"})
	if err != nil || totalWild != 0 || len(listWild) != 0 {
		t.Fatalf("LIKE wildcard must be escaped: total=%d list=%+v err=%v", totalWild, listWild, err)
	}
}

func TestRecordingStorageRoot(t *testing.T) {
	tests := []struct {
		name     string
		recPath  string
		cameraID string
		wantRoot string
		wantOK   bool
	}{
		{
			name:     "global absolute path",
			recPath:  "/var/lib/owl/recordings/cam-1/2026-08-10/120000_seg.mp4",
			cameraID: "cam-1",
			wantRoot: "/var/lib/owl/recordings",
			wantOK:   true,
		},
		{
			name:     "custom disk path",
			recPath:  "/mnt/diskA/cam1/cam-1/2026-08-10/120000_seg.mp4",
			cameraID: "cam-1",
			wantRoot: "/mnt/diskA/cam1",
			wantOK:   true,
		},
		{
			name:     "relative dev storage path",
			recPath:  "./data/recordings/cam-1/2026-08-10/120000_seg.mp4",
			cameraID: "cam-1",
			wantRoot: "data/recordings",
			wantOK:   true,
		},
		{
			name:     "uppercase mp4 extension",
			recPath:  "/srv/nvr/cam-1/2026-02-28/clip.MP4",
			cameraID: "cam-1",
			wantRoot: "/srv/nvr",
			wantOK:   true,
		},
		{
			name:     "reject bare filesystem root",
			recPath:  "/cam-1/2026-08-10/120000_seg.mp4",
			cameraID: "cam-1",
			wantOK:   false,
		},
		{
			name:     "reject missing root prefix",
			recPath:  "cam-1/2026-08-10/120000_seg.mp4",
			cameraID: "cam-1",
			wantOK:   false,
		},
		{
			name:     "reject path traversal",
			recPath:  "/mnt/diskA/../etc/cam-1/2026-08-10/120000_seg.mp4",
			cameraID: "cam-1",
			wantOK:   false,
		},
		{
			name:     "reject mismatched camera id",
			recPath:  "/mnt/diskA/other-cam/2026-08-10/120000_seg.mp4",
			cameraID: "cam-1",
			wantOK:   false,
		},
		{
			name:     "reject invalid date directory",
			recPath:  "/mnt/diskA/cam-1/2026-13-45/120000_seg.mp4",
			cameraID: "cam-1",
			wantOK:   false,
		},
		{
			name:     "reject non-mp4 file",
			recPath:  "/mnt/diskA/cam-1/2026-08-10/120000_seg.mkv",
			cameraID: "cam-1",
			wantOK:   false,
		},
		{
			name:     "reject bare dot-mp4 filename",
			recPath:  "/mnt/diskA/cam-1/2026-08-10/.mp4",
			cameraID: "cam-1",
			wantOK:   false,
		},
		{
			name:     "reject camera id with slash",
			recPath:  "/mnt/diskA/a/b/2026-08-10/clip.mp4",
			cameraID: "a/b",
			wantOK:   false,
		},
		{
			name:     "reject empty inputs",
			recPath:  "",
			cameraID: "cam-1",
			wantOK:   false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotRoot, gotOK := RecordingStorageRoot(tc.recPath, tc.cameraID)
			if gotOK != tc.wantOK || gotRoot != tc.wantRoot {
				t.Fatalf("RecordingStorageRoot(%q, %q) = (%q, %v), want (%q, %v)",
					tc.recPath, tc.cameraID, gotRoot, gotOK, tc.wantRoot, tc.wantOK)
			}
		})
	}
}

func TestListRecordingStorageRoots(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	now := time.Date(2026, 8, 25, 10, 0, 0, 0, time.UTC)

	roots, err := st.ListRecordingStorageRoots(ctx)
	if err != nil || len(roots) != 0 {
		t.Fatalf("expected empty roots initially, got %v err=%v", roots, err)
	}

	cam1, err := st.CreateCamera(ctx, CameraInput{Name: "Cam 1", Mode: ModeContinuous, StoragePath: "/mnt/diskA/rec"})
	if err != nil {
		t.Fatal(err)
	}
	cam2, err := st.CreateCamera(ctx, CameraInput{Name: "Cam 2", Mode: ModeContinuous})
	if err != nil {
		t.Fatal(err)
	}

	paths := []struct {
		camID string
		path  string
	}{
		{cam1.ID, filepath.Join("/mnt/diskA/rec", cam1.ID, "2026-08-24", "010000_a.mp4")},
		{cam1.ID, filepath.Join("/mnt/diskA/rec", cam1.ID, "2026-08-25", "020000_b.mp4")},
		{cam1.ID, filepath.Join("/mnt/diskB/archive", cam1.ID, "2026-08-25", "030000_c.mp4")},
		{cam2.ID, filepath.Join("/var/lib/owl/recordings", cam2.ID, "2026-08-25", "040000_d.mp4")},
		// Non-conforming legacy path should be ignored gracefully.
		{cam2.ID, "/tmp/flat-clip.mp4"},
	}
	for _, p := range paths {
		if _, err := st.CreateRecordingSegment(ctx, Recording{
			CameraID: p.camID, Path: p.path, Status: RecordingCompleted, StartedAt: now, SizeBytes: 1024,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Even after moving cam1 to a new storage_path, historical /mnt/diskA/rec remains discovered.
	newPath := "/mnt/diskC/new"
	if _, err := st.UpdateCamera(ctx, cam1.ID, CameraUpdate{StoragePath: &newPath}); err != nil {
		t.Fatal(err)
	}

	roots, err = st.ListRecordingStorageRoots(ctx)
	if err != nil {
		t.Fatalf("ListRecordingStorageRoots: %v", err)
	}
	want := []string{"/mnt/diskA/rec", "/mnt/diskB/archive", "/var/lib/owl/recordings"}
	if len(roots) != len(want) {
		t.Fatalf("got roots %v, want %v", roots, want)
	}
	for i := range want {
		if roots[i] != want[i] {
			t.Fatalf("roots[%d] = %q, want %q (all=%v)", i, roots[i], want[i], roots)
		}
	}
}

func TestMultiDiskRetentionPlanSharedDeviceID(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	now := time.Date(2026, 8, 28, 12, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return now }

	camGlobal, err := st.CreateCamera(ctx, CameraInput{Name: "Cam Global", Mode: ModeContinuous})
	if err != nil {
		t.Fatal(err)
	}
	camA, err := st.CreateCamera(ctx, CameraInput{Name: "Cam A", Mode: ModeContinuous, StoragePath: "/srv/camA"})
	if err != nil {
		t.Fatal(err)
	}
	camB, err := st.CreateCamera(ctx, CameraInput{Name: "Cam B", Mode: ModeContinuous, StoragePath: "/mnt/hdd2/camB"})
	if err != nil {
		t.Fatal(err)
	}

	addSeg := func(camID, root, name string, age time.Duration, size int64) Recording {
		rec, err := st.CreateRecordingSegment(ctx, Recording{
			CameraID:  camID,
			Path:      filepath.Join(root, camID, "2026-08-26", name),
			StartedAt: now.Add(-age),
		})
		if err != nil {
			t.Fatal(err)
		}
		rec, err = st.FinalizeRecordingSegment(ctx, rec.ID, now.Add(-age+15*time.Minute), 900_000, size, RecordingCompleted, nil)
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}

	// Subcase 1: dev1 has an empty root (/var/lib/owl/recordings) and a populated root (/srv/camA),
	// alongside dev2 (/mnt/hdd2/camB). dev1 needs 10000B freed -> must evict full 10000B from /srv/camA (not 5000B).
	a1 := addSeg(camA.ID, "/srv/camA", "a1.mp4", 5*24*time.Hour, 5000)
	a2 := addSeg(camA.ID, "/srv/camA", "a2.mp4", 3*24*time.Hour, 5000)
	a3 := addSeg(camA.ID, "/srv/camA", "a3.mp4", 1*24*time.Hour, 5000)
	b1 := addSeg(camB.ID, "/mnt/hdd2/camB", "b1.mp4", 4*24*time.Hour, 4000)
	b2 := addSeg(camB.ID, "/mnt/hdd2/camB", "b2.mp4", 1*24*time.Hour, 4000)

	selected, err := st.SelectRecordingsForRetentionPlan(ctx, RetentionPlanInput{
		Now:                  now,
		DefaultRetentionDays: 30,
		GlobalRecordingsDir:  "/var/lib/owl/recordings",
		DiskPressures: []DiskPressure{
			{RootDir: "/var/lib/owl/recordings", DeviceID: "dev1", BytesToFree: 10000},
			{RootDir: "/srv/camA", DeviceID: "dev1", BytesToFree: 10000},
			{RootDir: "/mnt/hdd2/camB", DeviceID: "dev2", BytesToFree: 3000},
		},
	})
	if err != nil {
		t.Fatalf("SelectRecordingsForRetentionPlan empty+populated: %v", err)
	}
	gotIDs := make(map[string]bool, len(selected))
	for _, r := range selected {
		gotIDs[r.ID] = true
	}
	if len(selected) != 3 || !gotIDs[a1.ID] || !gotIDs[a2.ID] || !gotIDs[b1.ID] || gotIDs[a3.ID] || gotIDs[b2.ID] {
		t.Fatalf("expected {a1, a2, b1} evicted and {a3, b2} kept, got %+v", selected)
	}

	// Subcase 2: Populate /var/lib/owl/recordings on dev1 as well.
	// With dev1 needing only 1000B, ONLY the single oldest segment across BOTH dev1 roots (g1)
	// must be evicted — no 2x over-eviction across roots sharing dev1!
	g1 := addSeg(camGlobal.ID, "/var/lib/owl/recordings", "g1.mp4", 6*24*time.Hour, 5000)
	_ = addSeg(camGlobal.ID, "/var/lib/owl/recordings", "g2.mp4", 12*time.Hour, 5000)

	selectedNoOverEvict, err := st.SelectRecordingsForRetentionPlan(ctx, RetentionPlanInput{
		Now:                  now,
		DefaultRetentionDays: 30,
		GlobalRecordingsDir:  "/var/lib/owl/recordings",
		DiskPressures: []DiskPressure{
			{RootDir: "/var/lib/owl/recordings", DeviceID: "dev1", BytesToFree: 1000},
			{RootDir: "/srv/camA", DeviceID: "dev1", BytesToFree: 1000},
		},
	})
	if err != nil {
		t.Fatalf("SelectRecordingsForRetentionPlan shared no-over-evict: %v", err)
	}
	if len(selectedNoOverEvict) != 1 || selectedNoOverEvict[0].ID != g1.ID {
		t.Fatalf("expected only single oldest dev1 segment g1 (%s) evicted, got %+v", g1.ID, selectedNoOverEvict)
	}
}

func TestIsAPIKeyToken(t *testing.T) {
	tests := []struct {
		raw  string
		want bool
	}{
		{"owl_abc123", true},
		{"owl_", true},
		{"owl_sess_abc123", false},
		{"owl_sess_", false},
		{"sess_abc123", false},
		{"", false},
	}
	for _, tc := range tests {
		if got := IsAPIKeyToken(tc.raw); got != tc.want {
			t.Errorf("IsAPIKeyToken(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}
