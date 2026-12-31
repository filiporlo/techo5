//go:build linux && hwdevice && !dot && !spot && !panel

package camera

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/gpu"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/h264enc"
)

// On a device with the GPU helper and the H.264 encoder only: a frame of the sensor developed at the stream's size on the GPU and
// encoded where it is, with the time and CPU it took. TECHO5_GPU_HELPER runs another build of the helper, and
// TECHO5_H264_OUT keeps the stream. It needs no camera.
func TestDeviceGPUNV12EncodesInPlace(t *testing.T) {
	if !h264enc.Available() {
		t.Skip("no mt8163-venc on this board")
	}
	if p := os.Getenv("TECHO5_GPU_HELPER"); p != "" {
		gpu.SetHelperPath(p)
	}
	t.Cleanup(func() { gpu.Stop(errors.New("the test is over")) })
	if !gpu.Available() {
		t.Skip("no GPU helper")
	}
	const w, h = 960, 540
	c := h264enc.Config{W: w, H: h, FPS: 25, Bitrate: 1_200_000, GOP: 30, Baseline: true}
	sps, pps, err := h264enc.Params(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("GPU %s, %dx%d, sps %x pps %x", gpu.Name(), w, h, sps, pps)
	e, err := h264enc.Open(c)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	var out *os.File
	if p := os.Getenv("TECHO5_H264_OUT"); p != "" {
		if out, err = os.Create(p); err != nil {
			t.Fatal(err)
		}
		defer out.Close()
	}
	raw := synthRaw()
	const n = 60
	var levels VideoLevels
	var develop, encode time.Duration
	size, keys := 0, 0
	cpu, start := selfCPU()+childCPU(), time.Now()
	for i := range n {
		f := &Frame{raw: raw}
		if i == n-1 {
			f.raw = nil // held off: black
		}
		t0 := time.Now()
		fd, err := f.GPUNV12(&levels, w, h)
		if err != nil {
			t.Fatal(err)
		}
		t1 := time.Now()
		pic, err := e.Encode(fd, i == 10)
		if err != nil {
			t.Fatal(err)
		}
		develop, encode = develop+t1.Sub(t0), encode+time.Since(t1)
		if pic.Key {
			keys++
		}
		if pic.Key != (i == 0 || i == 10 || i == 40) {
			t.Errorf("picture %d: key %v", i, pic.Key)
		}
		for _, nal := range pic.NALs {
			size += len(nal)
			if out != nil {
				out.Write([]byte{0, 0, 0, 1})
				out.Write(nal)
			}
		}
	}
	took := time.Since(start)
	t.Logf("%d pictures in %v (%.1f a second): develop %v, encode %v, CPU %v a picture; %d bytes, %d key frames", n, took,
		n/took.Seconds(), develop/n, encode/n, (selfCPU()+childCPU()-cpu)/n, size, keys)
}
