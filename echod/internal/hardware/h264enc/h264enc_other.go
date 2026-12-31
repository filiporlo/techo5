//go:build !linux

package h264enc

// Encoder is Linux's alone.
type Encoder struct{}

// Available is false off Linux: there is no encoder to find.
func Available() bool { return false }

// Open always fails off Linux.
func Open(Config) (*Encoder, error) { return nil, errNone }

// Encode always fails off Linux.
func (*Encoder) Encode(int, bool) (Picture, error) { return Picture{}, errNone }

// Close does nothing off Linux.
func (*Encoder) Close() {}

// Params always fails off Linux.
func Params(Config) (sps, pps []byte, err error) { return nil, nil, errNone }
