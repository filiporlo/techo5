//go:build !dot && !spot && !panel

package camera

import (
	"testing"
	"time"
)

func flat(v uint8) *[3][2048]uint8 {
	var t [3][2048]uint8
	for ch := range t {
		for i := range t[ch] {
			t[ch][i] = v
		}
	}
	return &t
}

// A still scene is measured once in levelFrames, a change of tone comes in even steps, and a jump of the
// brightness at once.
func TestVideoLevels(t *testing.T) {
	var l VideoLevels
	measured, tone := 0, uint8(100)
	next := func(metered float64) uint8 {
		return l.next(metered, func() *[3][2048]uint8 { measured++; return flat(tone) })[1][500]
	}
	for i := range 2 * levelFrames {
		if got := next(200); got != 100 {
			t.Fatalf("frame %d: %d", i, got)
		}
	}
	if measured != 2 {
		t.Fatalf("measured %d times in %d frames", measured, 2*levelFrames)
	}
	tone = 150
	for i := range levelFrames {
		if got, want := next(205), uint8(100+(i+1)*50/levelFrames); got != want {
			t.Errorf("frame %d of the change: %d, want %d", i, got, want)
		}
	}
	next(205)
	measured, tone = 0, 40
	if got := next(400); got != 40 || measured != 1 {
		t.Errorf("after a jump: %d, measured %d times", got, measured)
	}
	if got := next(400); got != 40 || measured != 1 {
		t.Errorf("the frame after a jump: %d, measured %d times", got, measured)
	}
	// In the dark a little noise is no jump.
	l = VideoLevels{}
	measured = 0
	for i := range levelFrames {
		next(float64(1 + i%3))
	}
	if measured != 1 {
		t.Errorf("measured %d times in the dark", measured)
	}
}

// Frames go out at a paced user's rate, at every one once somebody wants that, and slowly with neither.
func TestWantedAtAPacedRate(t *testing.T) {
	count := func(c *Camera) int {
		n, at := 0, time.Now()
		for i := range 90 { // 3 s of the sensor's 30 a second
			if c.wanted(at.Add(time.Duration(i) * time.Second / 30)) {
				n++
			}
		}
		return n
	}
	paced := map[time.Duration]int{time.Second / 15: 1}
	for _, tc := range []struct {
		name string
		c    *Camera
		want int
	}{
		{"nobody watching", &Camera{}, 7},
		{"a paced user", &Camera{fast: 1, paced: paced}, 45},
		{"two paced users", &Camera{fast: 2, paced: map[time.Duration]int{time.Second / 15: 1, time.Second / 5: 1}}, 45},
		{"a paced user and one for all", &Camera{fast: 2, paced: paced}, 90},
		{"the paced user gone", &Camera{paced: map[time.Duration]int{time.Second / 15: 0}}, 7},
	} {
		if got := count(tc.c); got != tc.want {
			t.Errorf("%s: %d frames, want %d", tc.name, got, tc.want)
		}
	}
}
