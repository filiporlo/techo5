//go:build !linux || dot || spot || panel

package camstream

import "github.com/HuskerMinion/techo5/echod/internal/hardware/h264enc"

// deviceH264 is nothing: these builds' devices have no H.264 encoder TECHO5 drives.
func deviceH264() func(h264enc.Config) h264Source { return nil }
