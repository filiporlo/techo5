//go:build linux && !dot && !spot && !panel

package camstream

import (
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/camera"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/gpu"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/h264enc"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// deviceH264 is where the device's own H.264 streams come from: the 1st gen Show 5's on its mainline kernel, with the encoder and
// the GPU's helper there. No other board looks for them.
func deviceH264() func(h264enc.Config) h264Source {
	if !layout.CheckersMainline() || !h264enc.Available() || !gpu.Installed() {
		return nil
	}
	return func(c h264enc.Config) h264Source {
		return h264Source{
			params: func() (sps, pps []byte, err error) { return h264enc.Params(c) },
			start:  func() (func(bool) (h264enc.Picture, error), func(), error) { return startH264(c) },
		}
	}
}

// startH264 starts the camera and an encoder for it.
func startH264(c h264enc.Config) (func(key bool) (h264enc.Picture, error), func(), error) {
	enc, err := h264enc.Open(c)
	if err != nil {
		return nil, nil, err
	}
	release, err := camera.Get().AcquireEvery(time.Second / time.Duration(c.FPS))
	if err != nil {
		enc.Close()
		return nil, nil, err
	}
	frames := make(chan *camera.Frame, 1)
	unlisten := camera.Get().ListenLatest(frames)
	stopped := make(chan struct{})
	var using sync.Mutex // the encoder: stop waits for the picture being made before closing it
	pace := newPacer(time.Second / time.Duration(c.FPS))
	var levels camera.VideoLevels
	next := func(key bool) (h264enc.Picture, error) {
		fr, ok := pacedNext(pace, frames, stopped)
		if !ok {
			return h264enc.Picture{}, errStopped
		}
		using.Lock()
		defer using.Unlock()
		select {
		case <-stopped:
			return h264enc.Picture{}, errStopped
		default:
		}
		fd, err := fr.GPUNV12(&levels, c.W, c.H)
		if err != nil {
			return h264enc.Picture{}, err
		}
		return enc.Encode(fd, key)
	}
	stop := func() {
		close(stopped)
		unlisten()
		release()
		using.Lock()
		defer using.Unlock()
		enc.Close()
	}
	return next, stop, nil
}
