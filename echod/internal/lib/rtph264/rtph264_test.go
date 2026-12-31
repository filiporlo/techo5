package rtph264

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestSplitLeavesStartCodesAndPaddingBehind(t *testing.T) {
	b := []byte{0, 0, 0, 1, 0x67, 1, 0, 0, 0, 1, 0x68, 2, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0x65, 0, 0, 3, 1, 9}
	got := Split(b)
	want := [][]byte{{0x67, 1}, {0x68, 2}, {0x65, 0, 0, 3, 1, 9}}
	if len(got) != len(want) {
		t.Fatalf("%d units, want %d", len(got), len(want))
	}
	for i := range want {
		if !bytes.Equal(got[i], want[i]) {
			t.Errorf("unit %d is %x, want %x", i, got[i], want[i])
		}
	}
	if len(Split(nil)) != 0 || len(Split([]byte{1, 2, 3})) != 0 || len(Split([]byte{0, 0, 1})) != 0 {
		t.Error("units out of nothing")
	}
}

// Put back together as RFC 6184 says, the packets are the units they were made of.
func TestPacketsCarryTheUnitsWhole(t *testing.T) {
	const mtu = 100
	for _, size := range []int{1, 2, 87, 88, 89, 90, 173, 174, 175, 5000} {
		long := make([]byte, size)
		for i := range long {
			long[i] = byte(i*7 + 1)
		}
		long[0] = 0x65
		in := [][]byte{{0x67, 1, 2}, {0x68, 3}, long}
		seq := uint16(65534)
		var out [][]byte
		var open []byte
		ps := Packets(in, &seq, 1234, 99, mtu)
		for i, p := range ps {
			if len(p) > mtu || p[0] != 0x80 || p[1]&0x7F != PayloadType || (p[1]&0x80 != 0) != (i == len(ps)-1) ||
				binary.BigEndian.Uint16(p[2:]) != uint16(65534+i) || binary.BigEndian.Uint32(p[4:]) != 1234 || binary.BigEndian.Uint32(p[8:]) != 99 {
				t.Fatalf("%d bytes: packet %d: header %x, %d long", size, i, p[:12], len(p))
			}
			b := p[12:]
			if b[0]&0x1F != fuA {
				out = append(out, b)
				continue
			}
			if start := b[1]&0x80 != 0; start != (open == nil) {
				t.Fatalf("%d bytes: packet %d: a fragment out of place", size, i)
			}
			if open == nil {
				open = []byte{b[0]&0xE0 | b[1]&0x1F}
			}
			open = append(open, b[2:]...)
			if b[1]&0x40 != 0 {
				out, open = append(out, open), nil
			}
		}
		if open != nil || len(out) != 3 || !bytes.Equal(out[0], in[0]) || !bytes.Equal(out[1], in[1]) || !bytes.Equal(out[2], in[2]) {
			t.Fatalf("%d bytes: not what went in", size)
		}
	}
}

func TestFormat(t *testing.T) {
	got := Format([]byte{0x67, 0x64, 0, 0x1F, 0xAC}, []byte{0x68, 0xEA})
	if want := "packetization-mode=1;profile-level-id=64001F;sprop-parameter-sets=Z2QAH6w=,aOo="; got != want {
		t.Errorf("%s, want %s", got, want)
	}
}
