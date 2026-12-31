//go:build linux

// Package h264enc is the MT8163's hardware H.264 encoder, a V4L2 memory-to-memory device named mt8163-venc on
// TECHO5's 6.18 kernel (CONFIG_VIDEO_MEDIATEK_MT8163_VENC). A picture goes in as NV12 in a dmabuf (the GPU's, which
// developed it there) and comes back H.264: neither passes through the cores but for the finished stream.
//
// The structures passed to the kernel are laid out as hardware/jpegenc's are, right on arm and arm64 alike.
package h264enc

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/HuskerMinion/techo5/echod/internal/lib/rtph264"
)

const (
	output        = 10 // V4L2_BUF_TYPE_VIDEO_OUTPUT_MPLANE
	capture       = 9  // V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE
	memoryMmap    = 1
	memoryDMABuf  = 4
	fieldNone     = 1
	colorspace709 = 3    // V4L2_COLORSPACE_REC709
	flagError     = 0x40 // V4L2_BUF_FLAG_ERROR
	flagKey       = 0x08 // V4L2_BUF_FLAG_KEYFRAME
	pixNV12       = 'N' | 'V'<<8 | '1'<<16 | '2'<<24
	pixH264       = 'H' | '2'<<8 | '6'<<16 | '4'<<24

	cidGOP                     = 0x009909cb // V4L2_CID_MPEG_VIDEO_GOP_SIZE
	cidBitrate                 = 0x009909cf // V4L2_CID_MPEG_VIDEO_BITRATE
	cidForceKey                = 0x009909e5 // V4L2_CID_MPEG_VIDEO_FORCE_KEY_FRAME
	cidProfile                 = 0x00990a6b // V4L2_CID_MPEG_VIDEO_H264_PROFILE
	profileConstrainedBaseline = 1
	profileHigh                = 4

	// wait is how long a picture may take: the driver gives up on one after 0.3 s.
	wait = 2 * time.Second
)

type format struct {
	typ   uint32
	union struct {
		_   [0]uintptr
		pix pixFormat
		_   [200 - unsafe.Sizeof(pixFormat{})]byte
	}
}

type pixFormat struct {
	width, height, pixelformat, field, colorspace uint32
	planes                                        [8]struct {
		sizeimage, bytesperline uint32
		_                       [6]uint16
	}
	numPlanes, flags, ycbcr, quantization, xfer uint8
	_                                           [7]uint8
}

type requestBuffers struct {
	count, typ, memory, capabilities uint32
	flags                            uint8
	_                                [3]uint8
}

type plane struct {
	bytesused, length uint32
	m                 uintptr
	dataOffset        uint32
	_                 [11]uint32
}

type buffer struct {
	index, typ, bytesused, flags, field uint32
	timestamp                           unix.Timeval
	timecode                            [16]byte
	sequence, memory                    uint32
	m                                   uintptr
	length, _                           uint32
	requestFD                           int32
}

type control struct {
	id    uint32
	value int32
}

// streamParm is struct v4l2_streamparm with its output member.
type streamParm struct {
	typ, capability, mode  uint32
	numerator, denominator uint32 // seconds a picture
	_                      [184]byte
}

func ioc(dir, nr, size uintptr) uintptr { return dir<<30 | size<<16 | 'V'<<8 | nr }

var (
	vidiocSFmt      = ioc(3, 5, unsafe.Sizeof(format{}))
	vidiocReqbufs   = ioc(3, 8, unsafe.Sizeof(requestBuffers{}))
	vidiocQuerybuf  = ioc(3, 9, unsafe.Sizeof(buffer{}))
	vidiocQbuf      = ioc(3, 15, unsafe.Sizeof(buffer{}))
	vidiocDqbuf     = ioc(3, 17, unsafe.Sizeof(buffer{}))
	vidiocStreamon  = ioc(1, 18, unsafe.Sizeof(int32(0)))
	vidiocStreamoff = ioc(1, 19, unsafe.Sizeof(int32(0)))
	vidiocSParm     = ioc(3, 22, unsafe.Sizeof(streamParm{}))
	vidiocSCtrl     = ioc(3, 28, unsafe.Sizeof(control{}))
)

func ioctl(fd int, req uintptr, arg unsafe.Pointer) error {
	for {
		_, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), req, uintptr(arg))
		if e == syscall.EINTR {
			continue
		}
		if e != 0 {
			return e
		}
		return nil
	}
}

// sysfs is where the node is looked up; a test points it elsewhere.
var sysfs = "/sys/class/video4linux"

func devicePath() string {
	names, _ := filepath.Glob(sysfs + "/video*/name")
	for _, n := range names {
		b, err := os.ReadFile(n)
		if err == nil && strings.TrimSpace(string(b)) == "mt8163-venc" {
			return "/dev/" + filepath.Base(filepath.Dir(n))
		}
	}
	return ""
}

var path = sync.OnceValue(devicePath)

// Available reports whether this board has the encoder. It is looked for once.
func Available() bool { return path() != "" }

// Encoder is a stream being encoded, by one goroutine at a time.
type Encoder struct {
	fd       int
	c        Config
	memory   uint32 // the pictures' kind of buffer
	size     uint32 // of a picture
	in, out  []byte // in only where memory is memoryMmap
	streamed bool
	n        int64
	// planes are handed to the kernel by address, so they live on the heap (hardware/jpegenc's session).
	planes [2]plane
}

// Open is an encoder for pictures in dmabufs.
func Open(c Config) (*Encoder, error) { return open(c, memoryDMABuf) }

func open(c Config, memory uint32) (*Encoder, error) {
	if !Available() {
		return nil, errNone
	}
	fd, err := syscall.Open(path(), syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("h264enc: %w", err)
	}
	e := &Encoder{fd: fd, c: c, memory: memory}
	if err := e.setup(); err != nil {
		e.Close()
		return nil, fmt.Errorf("h264enc: %w", err)
	}
	return e, nil
}

func (e *Encoder) setup() error {
	f := format{typ: output}
	p := &f.union.pix
	p.width, p.height, p.pixelformat, p.field, p.colorspace, p.numPlanes = uint32(e.c.W), uint32(e.c.H), pixNV12, fieldNone, colorspace709, 1
	if err := ioctl(e.fd, vidiocSFmt, unsafe.Pointer(&f)); err != nil {
		return fmt.Errorf("picture format: %w", err)
	}
	if p.width != uint32(e.c.W) || p.height != uint32(e.c.H) || p.pixelformat != pixNV12 || p.planes[0].bytesperline != uint32(e.c.W) {
		return fmt.Errorf("the encoder took %dx%d, %d bytes a row, for %dx%d", p.width, p.height, p.planes[0].bytesperline, e.c.W, e.c.H)
	}
	e.size = p.planes[0].sizeimage
	parm := streamParm{typ: output, numerator: 1, denominator: uint32(e.c.FPS)}
	if err := ioctl(e.fd, vidiocSParm, unsafe.Pointer(&parm)); err != nil {
		return fmt.Errorf("frame rate: %w", err)
	}
	profile := int32(profileHigh)
	if e.c.Baseline {
		profile = profileConstrainedBaseline
	}
	for _, c := range []control{{cidProfile, profile}, {cidBitrate, int32(e.c.Bitrate)}, {cidGOP, int32(e.c.GOP)}} {
		if err := ioctl(e.fd, vidiocSCtrl, unsafe.Pointer(&c)); err != nil {
			return fmt.Errorf("control %#x: %w", c.id, err)
		}
	}
	var err error
	if e.memory == memoryMmap {
		if e.in, err = e.mapBuffer(output); err != nil {
			return err
		}
	} else {
		rb := requestBuffers{count: 1, typ: output, memory: memoryDMABuf}
		if err := ioctl(e.fd, vidiocReqbufs, unsafe.Pointer(&rb)); err != nil || rb.count < 1 {
			return fmt.Errorf("dmabuf picture buffer: %v (%d)", err, rb.count)
		}
	}
	if e.out, err = e.mapBuffer(capture); err != nil {
		return err
	}
	for _, t := range []int32{output, capture} {
		if err := ioctl(e.fd, vidiocStreamon, unsafe.Pointer(&t)); err != nil {
			return fmt.Errorf("stream on: %w", err)
		}
	}
	e.streamed = true
	return nil
}

// mapBuffer asks for one buffer of the type and maps its plane.
func (e *Encoder) mapBuffer(typ uint32) ([]byte, error) {
	rb := requestBuffers{count: 1, typ: typ, memory: memoryMmap}
	if err := ioctl(e.fd, vidiocReqbufs, unsafe.Pointer(&rb)); err != nil || rb.count < 1 {
		return nil, fmt.Errorf("buffers: %v (%d)", err, rb.count)
	}
	p := &e.planes[0]
	*p = plane{}
	b := buffer{typ: typ, memory: memoryMmap, m: uintptr(unsafe.Pointer(p)), length: 1}
	if err := ioctl(e.fd, vidiocQuerybuf, unsafe.Pointer(&b)); err != nil {
		return nil, fmt.Errorf("query buffer: %w", err)
	}
	runtime.KeepAlive(e)
	m, err := unix.Mmap(e.fd, int64(uint32(p.m)), int(p.length), unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		return nil, fmt.Errorf("map: %w", err)
	}
	return m, nil
}

// Encode encodes the picture in the dmabuf, which must hold it until this returns, as a key frame if key. A
// picture the encoder failed is an error the stream goes on after, with a key frame; ErrBroken is one it does
// not: the Encoder is to be closed.
func (e *Encoder) Encode(dmabuf int, key bool) (Picture, error) {
	if key {
		c := control{id: cidForceKey}
		if err := ioctl(e.fd, vidiocSCtrl, unsafe.Pointer(&c)); err != nil {
			return Picture{}, fmt.Errorf("%w: key frame: %v", ErrBroken, err)
		}
	}
	in, out := &e.planes[0], &e.planes[1]
	*in, *out = plane{bytesused: e.size, length: e.size}, plane{length: uint32(len(e.out))}
	if e.memory == memoryDMABuf {
		in.m = uintptr(dmabuf)
	}
	pic := buffer{typ: output, memory: e.memory, m: uintptr(unsafe.Pointer(in)), length: 1, field: fieldNone}
	pic.timestamp = unix.NsecToTimeval(e.n * int64(time.Second) / int64(e.c.FPS))
	e.n++
	room := buffer{typ: capture, memory: memoryMmap, m: uintptr(unsafe.Pointer(out)), length: 1}
	if err := ioctl(e.fd, vidiocQbuf, unsafe.Pointer(&room)); err != nil {
		return Picture{}, fmt.Errorf("%w: queue stream buffer: %v", ErrBroken, err)
	}
	if err := ioctl(e.fd, vidiocQbuf, unsafe.Pointer(&pic)); err != nil {
		return Picture{}, fmt.Errorf("%w: queue picture: %v", ErrBroken, err)
	}
	poll := []unix.PollFd{{Fd: int32(e.fd), Events: unix.POLLIN}}
	for deadline := time.Now().Add(wait); ; {
		n, err := unix.Poll(poll, int(max(time.Until(deadline).Milliseconds(), 0)))
		if err == unix.EINTR {
			continue
		}
		if err != nil || n == 0 {
			return Picture{}, fmt.Errorf("%w: nothing within %v (%v)", ErrBroken, wait, err)
		}
		break
	}
	*in, *out = plane{}, plane{}
	got := buffer{typ: capture, memory: memoryMmap, m: uintptr(unsafe.Pointer(out)), length: 1}
	if err := ioctl(e.fd, vidiocDqbuf, unsafe.Pointer(&got)); err != nil {
		return Picture{}, fmt.Errorf("%w: take stream: %v", ErrBroken, err)
	}
	done := buffer{typ: output, memory: e.memory, m: uintptr(unsafe.Pointer(in)), length: 1}
	if err := ioctl(e.fd, vidiocDqbuf, unsafe.Pointer(&done)); err != nil {
		return Picture{}, fmt.Errorf("%w: take picture back: %v", ErrBroken, err)
	}
	runtime.KeepAlive(e)
	if got.flags&flagError != 0 || out.bytesused == 0 || int(out.bytesused) > len(e.out) {
		return Picture{}, errors.New("h264enc: the encoder failed the picture")
	}
	// A copy: the buffer is the next picture's.
	return Picture{NALs: rtph264.Split(append([]byte(nil), e.out[:out.bytesused]...)), Key: got.flags&flagKey != 0}, nil
}

// Close ends the stream.
func (e *Encoder) Close() {
	if e.streamed {
		for _, t := range []int32{output, capture} {
			ioctl(e.fd, vidiocStreamoff, unsafe.Pointer(&t))
		}
	}
	for _, m := range [][]byte{e.in, e.out} {
		if m != nil {
			unix.Munmap(m)
		}
	}
	syscall.Close(e.fd)
}

var params struct {
	sync.Mutex
	known map[Config][2][]byte
}

// Params are the parameter sets of a stream of this configuration, for a viewer to be told ahead of it: the
// encoder's own, from a picture encoded for them the first time.
func Params(c Config) (sps, pps []byte, err error) {
	params.Lock()
	defer params.Unlock()
	if p, ok := params.known[c]; ok {
		return p[0], p[1], nil
	}
	e, err := open(c, memoryMmap)
	if err != nil {
		return nil, nil, err
	}
	defer e.Close()
	pic, err := e.Encode(-1, false)
	if err != nil {
		return nil, nil, err
	}
	for _, nal := range pic.NALs {
		switch rtph264.Type(nal) {
		case 7:
			sps = nal
		case 8:
			pps = nal
		}
	}
	if sps == nil || pps == nil {
		return nil, nil, errors.New("h264enc: a key frame without parameter sets")
	}
	if params.known == nil {
		params.known = map[Config][2][]byte{}
	}
	params.known[c] = [2][]byte{sps, pps}
	return sps, pps, nil
}
