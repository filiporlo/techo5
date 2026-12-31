package camstream

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/h264enc"
	"github.com/HuskerMinion/techo5/echod/internal/lib/rtph264"
)

// The camera as H.264, on a device with an encoder for it (the 1st gen Show 5 on its mainline kernel): a stream
// of its own beside the JPEGs. The GPU develops each picture and the encoder reads it where the GPU left it, so the
// cores only hand the sensor's frame over and send what comes back. The two streams share the login, the viewers' limit and everything that ends a
// connection.

const (
	// PathH264 is the H.264 stream's address on the port.
	PathH264 = "/camera/h264"

	// h264Queue is how many pictures wait for a viewer that is behind, before it is sent on to a key frame.
	h264Queue = 8

	// h264Failing is how long pictures may fail one after another before the stream ends.
	h264Failing = 5 * time.Second
)

// h264Configs are the streams, by address. Key frames are two seconds apart, as recorders cut their files at them.
var h264Configs = []struct {
	path, token string
	h264enc.Config
}{
	// Movement before detail, of which this sensor has little more than this anyway, and the profile every
	// receiver takes.
	{PathH264, "h264", h264enc.Config{W: 960, H: 540, FPS: 25, Bitrate: 1_200_000, GOP: 50, Baseline: true}},
}

// h264Stream is one of the streams.
type h264Stream struct {
	path, token string // its address, and its ONVIF profile's name
	config      h264enc.Config
	source      h264Source

	// Its viewers, beside Feature.subs, and what ends the pictures while there are any; Feature.mu holds for them.
	subs map[chan h264enc.Picture]*h264Viewer
	stop func()
}

// h264Streams are the streams of a device whose pictures come from source, none where it is nil.
func h264Streams(source func(h264enc.Config) h264Source) []*h264Stream {
	if source == nil {
		return nil
	}
	var all []*h264Stream
	for _, c := range h264Configs {
		all = append(all, &h264Stream{path: c.path, token: c.token, config: c.Config, source: source(c.Config),
			subs: map[chan h264enc.Picture]*h264Viewer{}})
	}
	return all
}

// h264Source is where a stream's pictures come from: the camera and the encoder; a test's own.
type h264Source struct {
	// params are the stream's parameter sets.
	params func() (sps, pps []byte, err error)
	// start starts the pictures. Each call of next waits for one, as a key frame if key; it fails with
	// errStopped once stop has been called or the camera has stopped by itself. stop is called once, after
	// the last next or during it.
	start func() (next func(key bool) (h264enc.Picture, error), stop func(), err error)
}

var errStopped = errors.New("the camera stopped")

// h264Viewer is what a viewer has yet to be sent.
type h264Viewer struct {
	started bool // it has been sent a key frame, and every picture since
}

// h264At is the H.264 stream with that address (or its track's), nil if there is none.
func (f *Feature) h264At(uri string) *h264Stream {
	p := strings.TrimSuffix(pathOf(uri), "/track1")
	for _, v := range f.h264 {
		if v.path == p {
			return v
		}
	}
	return nil
}

// h264Profile is the H.264 stream with that ONVIF profile, nil if there is none.
func (f *Feature) h264Profile(token string) *h264Stream {
	for _, v := range f.h264 {
		if v.token == token {
			return v
		}
	}
	return nil
}

// viewers is how many are being sent a stream, of any kind; f.mu is held.
func (f *Feature) viewers() int {
	n := len(f.subs)
	for _, v := range f.h264 {
		n += len(v.subs)
	}
	return n
}

// OffersH264 is whether the device serves its camera as H.264 too, for the setup page.
func OffersH264() bool { return len(Get().h264) > 0 }

// subscribeH264 hands a viewer the stream's pictures from the next key frame on, starting the camera for the first
// viewer.
func (f *Feature) subscribeH264(v *h264Stream) (<-chan h264enc.Picture, func(), error) {
	f.startMu.Lock()
	defer f.startMu.Unlock()
	f.mu.Lock()
	n, all := len(v.subs), f.viewers()
	f.mu.Unlock()
	if all >= maxViewers {
		return nil, nil, errFull
	}
	ch := make(chan h264enc.Picture, h264Queue)
	if n == 0 {
		next, stop, err := v.source.start()
		if err != nil {
			return nil, nil, err
		}
		done := make(chan struct{})
		var once sync.Once
		f.mu.Lock()
		v.subs[ch] = &h264Viewer{}
		v.stop = func() { once.Do(func() { close(done); stop() }) }
		f.mu.Unlock()
		go f.pumpH264(v, next, done)
	} else {
		f.mu.Lock()
		v.subs[ch] = &h264Viewer{}
		f.mu.Unlock()
	}
	f.Changed.Emit(struct{}{})
	return ch, func() { f.unsubscribeH264(v, ch) }, nil
}

// unsubscribeH264 lets a viewer go, and the pictures with the last one.
func (f *Feature) unsubscribeH264(v *h264Stream, ch chan h264enc.Picture) {
	f.startMu.Lock()
	defer f.startMu.Unlock()
	f.mu.Lock()
	if _, ok := v.subs[ch]; !ok {
		f.mu.Unlock()
		return
	}
	delete(v.subs, ch)
	close(ch)
	var stop func()
	if len(v.subs) == 0 {
		stop, v.stop = v.stop, nil
	}
	f.mu.Unlock()
	if stop != nil {
		stop()
	}
	f.Changed.Emit(struct{}{})
}

// pumpH264 hands every picture to every viewer until done. A viewer that is behind misses pictures up to the next
// key frame, which is asked for at once: what comes after a missing picture could not be decoded. When the
// pictures end by themselves, every viewer is let go.
func (f *Feature) pumpH264(v *h264Stream, next func(key bool) (h264enc.Picture, error), done <-chan struct{}) {
	var failing time.Time
	for {
		f.mu.Lock()
		key := false
		for _, w := range v.subs {
			key = key || !w.started
		}
		f.mu.Unlock()
		pic, err := next(key)
		select {
		case <-done:
			return
		default:
		}
		switch {
		case err == nil:
			failing = time.Time{}
		case !errors.Is(err, errStopped) && failing.IsZero():
			failing = time.Now()
			slog.Warn("camera streaming: an h264 picture failed", "err", err)
			continue
		case !errors.Is(err, errStopped) && time.Since(failing) < h264Failing:
			continue
		default:
			f.endH264(v, done, err)
			return
		}
		f.mu.Lock()
		for ch, w := range v.subs {
			if !w.started && !pic.Key {
				continue
			}
			select {
			case ch <- pic:
				w.started = true
			default:
				w.started = false
			}
		}
		f.mu.Unlock()
	}
}

// endH264 lets every viewer go, once the pictures have ended by themselves. done being closed says the last viewer
// went meanwhile; whoever watches now has pictures of their own.
func (f *Feature) endH264(v *h264Stream, done <-chan struct{}, err error) {
	f.startMu.Lock()
	defer f.startMu.Unlock()
	select {
	case <-done:
		return
	default:
	}
	slog.Warn("camera streaming: h264 ended", "err", err)
	f.mu.Lock()
	for ch := range v.subs {
		delete(v.subs, ch)
		close(ch)
	}
	stop := v.stop
	v.stop = nil
	f.mu.Unlock()
	stop()
	f.Changed.Emit(struct{}{})
}

// sdp is the stream's description.
func (v *h264Stream) sdp() (string, error) {
	sps, pps, err := v.source.params()
	if err != nil {
		return "", err
	}
	return sdpMedia(rtph264.PayloadType, "H264", rtph264.ClockRate) +
		fmt.Sprintf("a=fmtp:%d %s\r\na=framerate:%d\r\n", rtph264.PayloadType, rtph264.Format(sps, pps), v.config.FPS), nil
}
