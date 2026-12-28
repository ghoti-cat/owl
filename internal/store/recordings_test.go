package store

import (
	"errors"
	"testing"
	"time"
)

func TestUnfinishedSegmentsSurviveDeletionAndRetention(t *testing.T) {
	ctx := t.Context()
	st := openTestStore(t)
	cam, err := st.CreateCamera(ctx, CameraInput{Name: "Porch"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return now }
	start := now.Add(-48 * time.Hour)
	for _, status := range []string{RecordingActive, RecordingRecoveryPending} {
		rec, err := st.CreateRecordingSegment(ctx, Recording{
			CameraID: cam.ID, Status: status, Path: status + ".mp4", StartedAt: start, SizeBytes: 1000,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.DeleteRecording(ctx, rec.ID); !errors.Is(err, ErrConflict) {
			t.Fatalf("delete %s: %v", status, err)
		}
		if _, _, _, err := st.EvictRecordingWithEvents(ctx, rec.ID); !errors.Is(err, ErrConflict) {
			t.Fatalf("evict %s: %v", status, err)
		}
	}
	selected, err := st.SelectRecordingsForRetention(ctx, now, 1, 50, 500)
	if err != nil || len(selected) != 0 {
		t.Fatalf("unfinished segments selected: %+v, err=%v", selected, err)
	}
	_, count, err := st.ListRecordings(ctx, RecordingFilter{From: &start})
	if err != nil || count != 2 {
		t.Fatalf("expected both segments at start, got %d, err=%v", count, err)
	}
	rows, _, err := st.ListRecordings(ctx, RecordingFilter{From: new(start.Add(time.Hour))})
	if err != nil || len(rows) != 1 || rows[0].Status != RecordingActive {
		t.Fatalf("expected only active segment to extend through now: %+v, err=%v", rows, err)
	}
}

func TestEventRecordingLinksOnEitherSideOfFirstKeyframe(t *testing.T) {
	ctx := t.Context()
	st := openTestStore(t)
	cam, err := st.CreateCamera(ctx, CameraInput{Name: "Door", Mode: ModeEvent})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	add := func(at time.Time, link string) Event {
		t.Helper()
		ev, err := st.CreateEvent(ctx, Event{CameraID: cam.ID, Type: "motion", OccurredAt: at, RecordingID: link})
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	old := add(start.Add(-EventRecordingHold), "")
	linked := add(start.Add(-time.Second), "previous")
	pending := add(start.Add(-500*time.Millisecond), "")
	rec, err := st.CreateRecordingSegment(ctx, Recording{
		CameraID: cam.ID, Path: "first.mp4", Trigger: TriggerEvent, StartedAt: start,
	})
	if err != nil {
		t.Fatal(err)
	}
	later := add(start.Add(time.Second), "")
	for id, want := range map[string]string{old.ID: "", linked.ID: "previous", pending.ID: rec.ID, later.ID: rec.ID} {
		ev, err := st.GetEvent(ctx, id)
		if err != nil || ev.RecordingID != want {
			t.Fatalf("event %s linked to %q, want %q: %v", id, ev.RecordingID, want, err)
		}
	}
}

func TestRecordingDelayedCloseDoesNotCoverDowntime(t *testing.T) {
	ctx := t.Context()
	st := openTestStore(t)
	cam, err := st.CreateCamera(ctx, CameraInput{Name: "Porch"})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 13, 5, 9, 12, 0, time.UTC)
	end := start.Add(327 * time.Second)
	for _, tc := range []struct {
		id            string
		closeAt, want time.Time
	}{
		{"outage", start.Add(18 * time.Hour), end},
		{"rotation", end.Add(100 * time.Millisecond), end.Add(100 * time.Millisecond)},
	} {
		_, err := st.CreateRecordingSegment(ctx, Recording{
			ID: tc.id, Path: tc.id + ".mp4", CameraID: cam.ID, Status: RecordingCompleted,
			StartedAt: start, EndedAt: &tc.closeAt, DurationMS: 327_000,
		})
		if err != nil {
			t.Fatal(err)
		}
		got, err := st.GetRecording(ctx, tc.id)
		if err != nil || got.EndedAt == nil || !got.EndedAt.Equal(tc.want) {
			t.Fatalf("%s end = %v, want %v, err = %v", tc.id, got.EndedAt, tc.want, err)
		}
	}
	rows, total, err := st.ListRecordings(ctx, RecordingFilter{From: &end})
	if err != nil || total != 1 || len(rows) != 1 || rows[0].ID != "rotation" {
		t.Fatalf("recordings from 05:14:39: %+v, total=%d, err=%v", rows, total, err)
	}
}

func TestListRecordingsOverlappingWindow(t *testing.T) {
	ctx := t.Context()
	st := openTestStore(t)
	from := time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 0, 1)
	st.now = func() time.Time { return from.Add(12 * time.Hour) }
	cam, err := st.CreateCamera(ctx, CameraInput{Name: "Driveway"})
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range []Recording{
		{ID: "previous", StartedAt: from.Add(-20 * time.Minute), EndedAt: &from},
		{ID: "midnight", StartedAt: from.Add(-5 * time.Minute), EndedAt: new(from.Add(10 * time.Minute))},
		{ID: "daytime", StartedAt: from.Add(time.Hour), EndedAt: new(from.Add(2 * time.Hour))},
		{ID: "next", StartedAt: to, EndedAt: new(to.Add(15 * time.Minute))},
		{ID: "active", StartedAt: from.Add(-time.Minute)},
	} {
		rec.CameraID = cam.ID
		rec.Path = rec.ID + ".mp4"
		if rec.EndedAt != nil {
			rec.Status = RecordingCompleted
		}
		if _, err := st.CreateRecordingSegment(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}

	filter := RecordingFilter{CameraID: cam.Slug, From: &from, To: &to}
	page, total, err := st.ListRecordings(ctx, filter)
	if err != nil || total != 3 || len(page) != 3 || page[0].ID != "daytime" || page[1].ID != "active" || page[2].ID != "midnight" {
		t.Fatalf("day query: page=%+v total=%d err=%v", page, total, err)
	}
	filter.Status, filter.Limit, filter.Offset = RecordingCompleted, 1, 1
	page, total, err = st.ListRecordings(ctx, filter)
	if err != nil || total != 2 || len(page) != 1 || page[0].ID != "midnight" {
		t.Fatalf("filtered page: page=%+v total=%d err=%v", page, total, err)
	}
	for _, window := range []RecordingFilter{
		{From: &from, To: &from},
		{From: &to, To: &from},
		{From: new(to.Add(time.Hour))},
	} {
		page, total, err := st.ListRecordings(ctx, window)
		if err != nil || total != 0 || len(page) != 0 {
			t.Fatalf("expected no overlap with %+v, page=%+v total=%d err=%v", window, page, total, err)
		}
	}
}
