package h264enc

import "errors"

// Config is a stream: the pictures' size, how many a second, bits a second, and pictures from one key frame to
// the next.
type Config struct {
	W, H, FPS, Bitrate, GOP int
	// Baseline is constrained baseline profile, which everything decodes, rather than high.
	Baseline bool
}

// Picture is an encoded picture: its NAL units, the parameter sets among them where it is a key frame.
type Picture struct {
	NALs [][]byte
	Key  bool
}

// ErrBroken is an error an Encoder does not go on after.
var ErrBroken = errors.New("h264enc: the encoder stopped")

var errNone = errors.New("h264enc: no hardware encoder")
