package camstream

import "time"

// pacer lets something happen at most once an interval on average. The next time is counted from when the last
// was due, not from when it came, so that frames of a sensor whose own interval does not divide it evenly are
// still taken at the rate.
type pacer struct {
	every time.Duration
	due   time.Time
}

func newPacer(every time.Duration) *pacer { return &pacer{every: every} }

// take is how long to wait until the next, counted as taken from then: 0 when it is due.
func (p *pacer) take(now time.Time) time.Duration {
	if now.Sub(p.due) > p.every { // the first, or behind: start again from here
		p.due = now
	}
	wait := max(p.due.Sub(now), 0)
	p.due = p.due.Add(p.every)
	return wait
}

// pacedNext is the newest frame when the next is due, waiting for one. One that comes too soon is kept until then
// unless a newer one replaces it, so the last always comes: when the sensor stops for the mute, its last frame
// is the black one. false once stopped, or when frames is closed.
func pacedNext[T any](p *pacer, frames <-chan T, stopped <-chan struct{}) (T, bool) {
	var none T
	var fr T
	var ok bool
	select {
	case <-stopped:
		return none, false
	case fr, ok = <-frames:
		if !ok {
			return none, false
		}
	}
	due := time.NewTimer(p.take(time.Now()))
	defer due.Stop()
	for {
		select {
		case <-stopped:
			return none, false
		case newer, ok := <-frames:
			if !ok {
				return fr, true
			}
			fr = newer
		case <-due.C:
			return fr, true
		}
	}
}
