// Replay: run the filter on a recording, with a fake clock. This is the regression test, and it works on
// any OS:  tpfilter replay captures/two_slow.csv [calibration.json]
// It prints every event the virtual pad would get: "time type code value".
package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

type recEvent struct {
	t  float64
	ev Event
}

type listSink struct {
	w     *bufio.Writer
	clock *float64
	n     int
}

func (s *listSink) Write(typ, code uint16, value int32) {
	if s.w != nil {
		fmt.Fprintf(s.w, "%.6f %d %d %d\n", *s.clock, typ, code, value)
	}
}
func (s *listSink) Syn() { s.n++; s.Write(0, 0, 0) }

func readCapture(path string) ([]recEvent, error) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	var evs []recEvent
	sc := bufio.NewScanner(fh)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		p := strings.Split(line, ",")
		if len(p) < 4 {
			continue
		}
		t, e1 := strconv.ParseFloat(p[0], 64)
		ty, e2 := strconv.Atoi(p[1])
		co, e3 := strconv.Atoi(p[2])
		va, e4 := strconv.Atoi(p[3])
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
			return nil, fmt.Errorf("bad line in %s: %q", path, line)
		}
		evs = append(evs, recEvent{t, Event{uint16(ty), uint16(co), int32(va)}})
	}
	return evs, sc.Err()
}

// replay feeds a recording to a new filter, the same way the daemon would: a report when the pad sent one,
// and a tick every 10 ms in between while a finger is down. Returns the filter (for its counters).
func replay(path string, cal *Calibration, w io.Writer) (*Filter, int, error) {
	clock := 0.0
	sink := &listSink{clock: &clock}
	if w != nil {
		sink.w = bufio.NewWriter(w)
		defer sink.w.Flush()
	}
	f, err := replayClock(path, cal, sink, &clock)
	return f, sink.n, err
}

// replayTo is replay with any sink.
func replayTo(path string, cal *Calibration, sink Sink) (*Filter, error) {
	clock := 0.0
	return replayClock(path, cal, sink, &clock)
}

func replayClock(path string, cal *Calibration, sink Sink, clockp *float64) (*Filter, error) {
	evs, err := readCapture(path)
	if err != nil {
		return nil, err
	}
	if len(evs) == 0 {
		return nil, fmt.Errorf("%s has no events", path)
	}
	return replayEvents(evs, cal, sink, clockp), nil
}

func replayEvents(evs []recEvent, cal *Calibration, sink Sink, clockp *float64) *Filter {
	t0 := evs[0].t
	type batch struct {
		t   float64
		evs []Event
	}
	var batches []batch
	var cur []Event
	for _, r := range evs {
		cur = append(cur, r.ev)
		if r.ev.Type == EV_SYN && r.ev.Code == 0 {
			batches = append(batches, batch{r.t - t0, cur})
			cur = nil
		}
	}
	clock := 0.0
	f := NewFilter(cal, AbsInfo{0, 0, 2000, 0, 0, 0}, AbsInfo{0, 0, 1400, 0, 0, 0}, AbsInfo{0, 0, 127, 0, 0, 0}, false, sink)
	for i := 0; i < len(batches); {
		timeout := 5.0
		if f.Active() {
			timeout = 0.01
		}
		if batches[i].t <= clock+timeout {
			if batches[i].t > clock {
				clock = batches[i].t
			}
			*clockp = clock
			for _, ev := range batches[i].evs {
				f.Feed(ev, clock)
			}
			i++
		} else {
			clock += timeout
			*clockp = clock
			if f.Active() {
				f.Emit(clock, false)
			}
		}
	}
	return f
}
