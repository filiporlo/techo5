// Package rtph264 carries H.264 over RTP (RFC 6184, packetization mode 1): a NAL unit that fits goes in a packet of
// its own, a longer one in fragments (FU-A).
package rtph264

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
)

const (
	// PayloadType is the stream's: the first of the dynamic ones, which the SDP says is H264.
	PayloadType = 96

	// ClockRate is RTP's for video.
	ClockRate = 90000

	header = 12
	fuA    = 28
)

// Split is an H.264 byte stream's NAL units, without the start codes and the zeros between them. They share the
// stream's memory.
func Split(b []byte) [][]byte {
	var out [][]byte
	code := []byte{0, 0, 1}
	i := bytes.Index(b, code)
	for i >= 0 {
		b = b[i+3:]
		i = bytes.Index(b, code)
		nal := b
		if i >= 0 {
			nal = b[:i]
		}
		// A NAL unit never ends in a zero byte: those are the next start code's, or padding.
		if nal = bytes.TrimRight(nal, "\x00"); len(nal) > 0 {
			out = append(out, nal)
		}
	}
	return out
}

// Type is what a NAL unit is: 5 for a slice of a key frame, 7 and 8 for the parameter sets.
func Type(nal []byte) byte { return nal[0] & 0x1F }

// Format is the SDP's fmtp parameters for a stream with these parameter sets.
func Format(sps, pps []byte) string {
	id := "000000"
	if len(sps) >= 4 {
		id = fmt.Sprintf("%X", sps[1:4])
	}
	return "packetization-mode=1;profile-level-id=" + id + ";sprop-parameter-sets=" +
		base64.StdEncoding.EncodeToString(sps) + "," + base64.StdEncoding.EncodeToString(pps)
}

// Packets are a picture's RTP packets, each at most mtu bytes, numbered from seq (which is advanced), with the
// marker on the last.
func Packets(nals [][]byte, seq *uint16, ts, ssrc uint32, mtu int) [][]byte {
	room := mtu - header
	if room < 3 {
		return nil
	}
	var out [][]byte
	add := func(parts ...[]byte) {
		p := make([]byte, header, mtu)
		p[0], p[1] = 0x80, PayloadType
		binary.BigEndian.PutUint16(p[2:], *seq)
		*seq++
		binary.BigEndian.PutUint32(p[4:], ts)
		binary.BigEndian.PutUint32(p[8:], ssrc)
		for _, b := range parts {
			p = append(p, b...)
		}
		out = append(out, p)
	}
	for _, nal := range nals {
		if len(nal) == 0 {
			continue
		}
		if len(nal) <= room {
			add(nal)
			continue
		}
		indicator, fu, rest := nal[0]&0xE0|fuA, nal[0]&0x1F|0x80, nal[1:]
		for len(rest) > 0 {
			n := min(room-2, len(rest))
			if n == len(rest) {
				fu |= 0x40
			}
			add([]byte{indicator, fu}, rest[:n])
			fu &^= 0x80
			rest = rest[n:]
		}
	}
	if len(out) > 0 {
		out[len(out)-1][1] |= 0x80
	}
	return out
}
