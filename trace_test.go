package main

import (
	"fmt"
	"os"
	"strconv"
	"testing"
)

type nullSink struct{}

func (nullSink) Write(typ, code uint16, value int32) {}
func (nullSink) Syn()                                {}

// TestTrace prints, for every report of FILE between FROM and TO seconds: what the pad said and what the
// finger-count model believed after it.
func TestTrace(t *testing.T) {
	fn := os.Getenv("FILE")
	if fn == "" {
		t.Skip()
	}
	from, _ := strconv.ParseFloat(os.Getenv("FROM"), 64)
	to, _ := strconv.ParseFloat(os.Getenv("TO"), 64)
	if to == 0 {
		to = 1e9
	}
	cal, err := trainCalibration("captures")
	if err != nil {
		t.Fatal(err)
	}
	evs, _ := readCapture("captures/" + fn)
	t0 := evs[0].t
	f := NewFilter(cal, AbsInfo{0, 0, 2000, 0, 0, 0}, AbsInfo{0, 0, 1400, 0, 0, 0}, AbsInfo{0, 0, 127, 0, 0, 0}, false, nullSink{})
	clock, last, lastN := 0.0, 0.0, 0
	for _, r := range evs {
		ts := r.t - t0
		for f.Active() && clock+0.01 < ts {
			clock += 0.01
			f.Emit(clock, false)
		}
		if ts > clock {
			clock = ts
		}
		f.Feed(r.ev, clock)
		if r.ev.Type == EV_SYN && r.ev.Code == 0 {
			rawc := 0
			for c, k := range map[uint16]int{BTN_TOOL_FINGER: 1, BTN_TOOL_DOUBLETAP: 2, BTN_TOOL_TRIPLETAP: 3, BTN_TOOL_QUADTAP: 4} {
				if f.toolOn[c] != 0 && k > rawc {
					rawc = k
				}
			}
			if ts >= from && ts <= to {
				s1, mark := "     -    ", ""
				if f.st.s1has {
					s1 = fmt.Sprintf("%4d,%4d", f.st.s1x, f.st.s1y)
				}
				if f.sent.n != lastN {
					mark = fmt.Sprintf("  <== virtual fingers %d -> %d", lastN, f.sent.n)
				}
				band := len(cal.Hmm.Pb) - 1
				for i, lim := range cal.Hmm.Pb {
					if float64(f.st.p) < lim {
						band = i
						break
					}
				}
				fmt.Printf("%7.3f +%3.0f  pad n=%d p=%3d xy %4d,%4d s1 %s | count %+5.2f press %+5.2f | belief %+6.2f  out n=%d%s\n",
					ts, 1000*(ts-last), rawc, f.st.p, f.st.x, f.st.y, s1, cal.Hmm.Count[minI(maxI(rawc, 1), 3)-1], cal.Hmm.Press[band], f.hm.lp, f.sent.n, mark)
			}
			last, lastN = ts, f.sent.n
		}
	}
}

func minI(a, b int) int {
	if a < b {
		return a
	}
	return b
}
