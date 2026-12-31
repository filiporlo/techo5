//go:build linux

package h264enc

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"
)

// The kernel's own sizes: the request numbers carry them.
func TestStructSizes(t *testing.T) {
	word := unsafe.Sizeof(uintptr(0))
	want := map[string][2]uintptr{
		"v4l2_format":     {unsafe.Sizeof(format{}), 200 + word},
		"v4l2_streamparm": {unsafe.Sizeof(streamParm{}), 204},
		"v4l2_plane":      {unsafe.Sizeof(plane{}), map[uintptr]uintptr{4: 60, 8: 64}[word]},
		"v4l2_buffer":     {unsafe.Sizeof(buffer{}), map[uintptr]uintptr{4: 68, 8: 88}[word]},
		"v4l2_control":    {unsafe.Sizeof(control{}), 8},
	}
	for name, s := range want {
		if s[0] != s[1] {
			t.Errorf("%s is %d bytes, want %d", name, s[0], s[1])
		}
	}
}

func TestTheNodeIsFoundByItsName(t *testing.T) {
	was := sysfs
	t.Cleanup(func() { sysfs = was })
	sysfs = t.TempDir()
	if p := devicePath(); p != "" {
		t.Errorf("%s out of nothing", p)
	}
	for node, name := range map[string]string{"video0": "15004000.cam video stream", "video1": "mtk-jpeg-enc", "video2": "mt8163-venc"} {
		if err := os.MkdirAll(filepath.Join(sysfs, node), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sysfs, node, "name"), []byte(name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if p := devicePath(); p != "/dev/video2" {
		t.Errorf("%q", p)
	}
}
