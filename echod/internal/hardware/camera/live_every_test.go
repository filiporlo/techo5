//go:build !dot && !spot && !panel

package camera

import (
	"testing"
	"time"
)

// The rate the sensor is asked for is the fastest stream's, and its own once somebody takes every frame.
func TestLiveEvery(t *testing.T) {
	t.Cleanup(func() { liveEvery.Store(0) })
	fast, slow := time.Second/25, time.Second/15
	for _, tc := range []struct {
		name string
		c    *Camera
		want time.Duration
	}{
		{"nobody", &Camera{}, 0},
		{"one stream", &Camera{fast: 1, paced: map[time.Duration]int{slow: 1}}, slow},
		{"two streams", &Camera{fast: 2, paced: map[time.Duration]int{slow: 1, fast: 1}}, fast},
		{"a stream that ended", &Camera{fast: 1, paced: map[time.Duration]int{slow: 1, fast: 0}}, slow},
		{"a stream and the screen", &Camera{fast: 2, paced: map[time.Duration]int{fast: 1}}, 0},
	} {
		tc.c.setLiveEvery()
		if got := time.Duration(liveEvery.Load()); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A stream at 25 a second leaves the shutter the whole of its longer frame, and nothing changes at the sensor's rate.
func TestThePacedFrameIsAllShutter(t *testing.T) {
	v := &v4l2Cam{margin: checkersV4L2.margin}
	d := &device{v: v}
	if got := d.frameLines(); got != aeFrame {
		t.Errorf("at the sensor's rate: %d lines, want %d", got, aeFrame)
	}
	v.frame = pacedFrame(time.Second/25, 802)
	if got := previewShutterLimit(4000, d.frameLines(), true, true); got != 958 {
		t.Errorf("at 25 a second: %d lines, want 958", got)
	}
	if got, _ := nextVblank(0, 958, checkersV4L2.margin, checkersV4L2.extra, false); int(got)+sensorH < v.frame {
		t.Errorf("the frame for that shutter is %d lines, want %d", int(got)+sensorH, v.frame)
	}
}
