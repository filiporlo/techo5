package camstream

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/h264enc"
	"github.com/HuskerMinion/techo5/echod/internal/lib/rtph264"
)

// fakeH264 is a camera and an encoder: a picture for each value sent on frames, a key frame when asked for one.
type fakeH264 struct {
	frames  chan error
	keys    atomic.Int32
	started atomic.Int32
	stopped atomic.Int32
}

func h264Server(t *testing.T) (*Feature, string, *fakeH264) {
	f, addr, _, _ := server(t)
	s := &fakeH264{frames: make(chan error)}
	f.h264 = h264Streams(func(h264enc.Config) h264Source {
		return h264Source{
			params: func() ([]byte, []byte, error) { return []byte{0x67, 100, 0, 31}, []byte{0x68, 1}, nil },
			start: func() (func(bool) (h264enc.Picture, error), func(), error) {
				s.started.Add(1)
				end := make(chan struct{})
				var once sync.Once
				next := func(key bool) (h264enc.Picture, error) {
					select {
					case <-end:
						return h264enc.Picture{}, errStopped
					case err := <-s.frames:
						if err != nil {
							return h264enc.Picture{}, err
						}
					}
					if key {
						s.keys.Add(1)
						return h264enc.Picture{NALs: [][]byte{{0x67, 1}, {0x68, 1}, {0x65, 1}}, Key: true}, nil
					}
					return h264enc.Picture{NALs: [][]byte{{0x41, 1}}}, nil
				}
				return next, func() { once.Do(func() { s.stopped.Add(1); close(end) }) }, nil
			},
		}
	})
	return f, addr, s
}

func (s *fakeH264) send(t *testing.T, err error) {
	t.Helper()
	select {
	case s.frames <- err:
	case <-time.After(5 * time.Second):
		t.Fatal("nobody took the picture")
	}
}

func h264Client(t *testing.T, addr string) *client {
	c := dial(t, addr, "viewer", "secret")
	c.url = "rtsp://" + addr + PathH264
	return c
}

func TestH264EndToEnd(t *testing.T) {
	f, addr, s := h264Server(t)
	c := h264Client(t, addr)
	r := c.do("DESCRIBE", c.url, "Accept: application/sdp")
	if r.status != 200 || !strings.Contains(r.body, "H264/90000") || !strings.Contains(r.body, "profile-level-id=64001") ||
		!strings.Contains(r.headers["content-base"], PathH264) {
		t.Fatalf("DESCRIBE: %d %v %q", r.status, r.headers, r.body)
	}
	if code := c.play(); code != 200 {
		t.Fatalf("PLAY: %d", code)
	}
	if !f.watching() {
		t.Error("nobody watching")
	}
	s.send(t, nil)
	if _, p := c.packet(); p[1]&0x7f != rtph264.PayloadType || rtph264.Type(p[12:]) != 7 && rtph264.Type(p[12:]) != 24 {
		t.Fatalf("the stream starts with % x", p)
	}
	_ = c.conn.Close()
	waitUntil(t, func() bool { return s.stopped.Load() == 1 && !f.watching() })
}

// Without an encoder there is no such path.
func TestNoH264NoPath(t *testing.T) {
	f, addr, _, _ := server(t)
	f.h264 = nil
	c := h264Client(t, addr)
	if r := c.do("DESCRIBE", c.url); r.status != 404 {
		t.Errorf("DESCRIBE: %d", r.status)
	}
	if n := len(f.profiles()); n != 1 {
		t.Errorf("%d ONVIF profiles", n)
	}
}

func TestH264ViewersShareTheEncoderAndTheLimit(t *testing.T) {
	f, _, s := h264Server(t)
	a, stopA, err := f.subscribeH264(f.h264[0])
	if err != nil {
		t.Fatal(err)
	}
	s.send(t, nil)
	if p := <-a; !p.Key {
		t.Fatal("the first picture is no key frame")
	}
	_, stopJPEG, err := f.subscribe()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.subscribeH264(f.h264[0]); !errors.Is(err, errFull) {
		t.Fatalf("a third viewer: %v", err)
	}
	stopJPEG()
	b, stopB, err := f.subscribeH264(f.h264[0])
	if err != nil {
		t.Fatal(err)
	}
	// The picture being waited for may have been asked for before the second viewer came.
	s.send(t, nil)
	s.send(t, nil)
	if p := <-b; !p.Key {
		t.Fatal("the second viewer starts between key frames")
	}
	if n := s.started.Load(); n != 1 {
		t.Fatalf("started %d times", n)
	}
	stopA()
	if s.stopped.Load() != 0 {
		t.Fatal("stopped with a viewer left")
	}
	stopB()
	stopB()
	waitUntil(t, func() bool { return s.stopped.Load() == 1 })
}

// A viewer that falls behind has no picture between the last it was in time for and a key frame.
func TestASlowH264ViewerGoesOnFromAKeyFrame(t *testing.T) {
	f, _, s := h264Server(t)
	ch, stop, err := f.subscribeH264(f.h264[0])
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	for range h264Queue + 3 {
		s.send(t, nil)
	}
	waitUntil(t, func() bool { return s.keys.Load() >= 2 })
	for i := range h264Queue {
		if p := <-ch; p.Key != (i == 0) {
			t.Fatalf("picture %d: key %v", i, p.Key)
		}
	}
	s.send(t, nil)
	s.send(t, nil)
	if p := <-ch; !p.Key {
		t.Fatal("went on without a key frame")
	}
}

// A picture that fails is passed over; pictures that have ended let the viewers go, and the next starts anew.
func TestH264Failures(t *testing.T) {
	f, _, s := h264Server(t)
	ch, stop, err := f.subscribeH264(f.h264[0])
	if err != nil {
		t.Fatal(err)
	}
	s.send(t, errors.New("once"))
	s.send(t, nil)
	if p, ok := <-ch; !ok || !p.Key {
		t.Fatal("one failure ended the stream")
	}
	s.send(t, errStopped)
	if _, ok := <-ch; ok {
		t.Fatal("the stream went on after the camera stopped")
	}
	stop()
	waitUntil(t, func() bool { return s.stopped.Load() == 1 && !f.watching() })
	ch, stop, err = f.subscribeH264(f.h264[0])
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	s.send(t, nil)
	if _, ok := <-ch; !ok || s.started.Load() != 2 {
		t.Fatal("no stream after the last one ended")
	}
}

func TestONVIFTellsOfH264(t *testing.T) {
	f, _, _ := h264Server(t)
	body, ok := f.answer("GetProfiles", "", "192.0.2.10", true)
	if !ok || strings.Index(body, `token="main"`) > strings.Index(body, `token="h264"`) || !strings.Contains(body, "<tt:Encoding>H264<") {
		t.Errorf("profiles: %s", body)
	}
	body, ok = f.answer("GetStreamUri", "h264", "192.0.2.10", true)
	if !ok || !strings.Contains(body, ":8554/camera/h264<") {
		t.Errorf("stream: %s", body)
	}
	if body, _ = f.answer("GetProfile", "h264", "192.0.2.10", true); !strings.Contains(body, `token="h264"`) || !strings.Contains(body, "<tt:Width>960<") ||
		!strings.Contains(body, ">Baseline<") {
		t.Errorf("profile: %s", body)
	}
}

func TestPacer(t *testing.T) {
	p := newPacer(100 * time.Millisecond)
	at := time.Now()
	taken := 0
	for ms := 0; ms < 3000; ms += 33 { // the sensor's 30 a second
		now := at.Add(time.Duration(ms) * time.Millisecond)
		if now.Before(p.due) {
			continue
		}
		p.take(now)
		taken++
	}
	if taken < 27 || taken > 31 {
		t.Errorf("%d pictures in 3 s at 10 a second", taken)
	}
}

// The newest frame is the one taken, and the last always comes.
func TestPacedNextTakesTheNewest(t *testing.T) {
	p := newPacer(50 * time.Millisecond)
	frames, stopped := make(chan int, 1), make(chan struct{})
	frames <- 1
	if n, ok := pacedNext(p, frames, stopped); !ok || n != 1 {
		t.Fatal(n, ok)
	}
	go func() { frames <- 2; frames <- 3 }()
	if n, ok := pacedNext(p, frames, stopped); !ok || n != 3 {
		t.Fatal(n, ok)
	}
	close(stopped)
	if _, ok := pacedNext(p, frames, stopped); ok {
		t.Fatal("a frame after the stop")
	}
}
