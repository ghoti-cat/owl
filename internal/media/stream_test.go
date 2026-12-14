package media

import (
	"bytes"
	"testing"

	"github.com/ghoti-cat/owl/internal/media/rtsp"
)

func TestLiveJoinDuringKeyframeLookahead(t *testing.T) {
	p := newStreamPipeline(streamConfig{}, nil, nil, nil, nil)
	p.setAudioTrackLocked(16000, 1, nil)
	gen := rtsp.NewSyntheticGenerator(20, 2, false)
	for range 3 {
		p.handleAccessUnit(t.Context(), gen.NextFrame().AccessUnit)
	}
	// The second IDR is buffered until the next video DTS arrives. Its audio
	// is already live and must be present on either side of that transition.
	p.handleAudioUnit(t.Context(), rtsp.AACAccessUnit{
		Data: rtsp.SyntheticAACFrame, SampleRate: 16000, Channels: 1, Duration: 1024,
	})
	early, _, before := p.promotePendingToSubscriber()
	defer p.removeSubscriber(early)
	if len(before) != 3 {
		t.Fatalf("expected IDR, P-frame and interleaved audio, got %d fragments", len(before))
	}
	if track, _, _ := extractFragmentTrackAndTiming(t, before[2]); track != 2 {
		t.Fatalf("last fragment track = %d, want audio", track)
	}
	p.handleAccessUnit(t.Context(), gen.NextFrame().AccessUnit)
	late, _, after := p.promotePendingToSubscriber()
	defer p.removeSubscriber(late)
	if len(after) != 2 || !bytes.Equal(after[1], before[2]) {
		t.Fatal("new GOP must include the pending audio exactly once")
	}
	if len(early.ch) != 1 || !bytes.Equal(<-early.ch, after[0]) {
		t.Fatal("existing subscriber must receive only the new IDR")
	}
}

func TestLiveJoinAfterGOPOverflow(t *testing.T) {
	p := newStreamPipeline(streamConfig{}, nil, nil, nil, nil)
	p.setAudioTrackLocked(16000, 1, nil)
	gen := rtsp.NewSyntheticGenerator(30, maxGOPBufferFragments+2, false)
	next := func() { p.handleAccessUnit(t.Context(), gen.NextFrame().AccessUnit) }
	next()
	next()
	snapshot := p.keyframeMP4()
	for range maxGOPBufferFragments - 1 {
		next()
	}
	active, _, _ := p.promotePendingToSubscriber()
	defer p.removeSubscriber(active)
	next()
	if len(snapshot) == 0 || !bytes.Equal(p.keyframeMP4(), snapshot) {
		t.Fatal("overflow replaced the snapshot keyframe")
	}
	waiting, _, burst := p.promotePendingToSubscriber()
	defer p.removeSubscriber(waiting)
	next()
	p.handleAudioUnit(t.Context(), rtsp.AACAccessUnit{
		Data: rtsp.SyntheticAACFrame, SampleRate: 16000, Channels: 1, Duration: 1024,
	})
	if len(burst) != 0 || len(waiting.ch) != 0 || len(active.ch) != 3 {
		t.Fatalf("expected only existing viewer to receive deltas and audio, burst=%d waiting=%d active=%d", len(burst), len(waiting.ch), len(active.ch))
	}
	next()
	late, _, fresh := p.promotePendingToSubscriber()
	defer p.removeSubscriber(late)
	if len(fresh) != 2 || len(waiting.ch) != 2 || !bytes.Equal(<-waiting.ch, fresh[0]) || !bytes.Equal(<-waiting.ch, fresh[1]) {
		t.Fatal("waiting subscriber did not resume on the next IDR and matching audio")
	}
}

func TestLiveJoinConcurrentWithPublish(t *testing.T) {
	p := newStreamPipeline(streamConfig{}, nil, nil, nil, nil)
	gen := rtsp.NewSyntheticGenerator(30, maxGOPBufferFragments, false)
	next := func() { p.handleAccessUnit(t.Context(), gen.NextFrame().AccessUnit) }
	next()
	next()
	for n := 2; n <= maxGOPBufferFragments; n++ {
		published := make(chan struct{})
		go func() {
			next()
			close(published)
		}()
		sub, _, burst := p.promotePendingToSubscriber()
		<-published
		if total := len(burst) + len(sub.ch); total != n {
			t.Fatalf("frame %d: burst and queue contained %d fragments", n, total)
		}
		p.removeSubscriber(sub)
	}
}

func TestLiveSubscriberDrain(t *testing.T) {
	for _, tc := range []struct {
		name        string
		published   int
		wantFlushes int
	}{
		{"clean shutdown", 3, 4},
		{"slow viewer", liveSubscriberBuffer + 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newStreamPipeline(streamConfig{}, nil, nil, nil, nil)
			gen := rtsp.NewSyntheticGenerator(20, 20, false)
			next := func() { p.handleAccessUnit(t.Context(), gen.NextFrame().AccessUnit) }
			next()
			next()
			fast, _, _ := p.promotePendingToSubscriber()
			defer p.removeSubscriber(fast)
			flushes := 0
			flush := func() {
				flushes++
				if flushes != 1 {
					return
				}
				for i := range tc.published {
					next()
					select {
					case <-fast.ch:
					default:
						t.Fatalf("unrelated viewer missed fragment %d", i)
					}
				}
				p.stop()
			}
			var output bytes.Buffer
			if err := p.streamLiveFMP4(t.Context(), t.Context(), &output, flush); err != nil {
				t.Fatal(err)
			}
			if flushes != tc.wantFlushes {
				t.Fatalf("got %d flushes, want %d", flushes, tc.wantFlushes)
			}
		})
	}
}
