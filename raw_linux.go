// The raw reader: listen to the bytes the pad sends, next to the kernel driver, to get the picture (picture.go).
//
// A kprobe trace event on the kernel function serio_interrupt gives every byte of the pad's PS/2 port. The kernel
// writes that trace record before its own driver sees the byte, so when a report of the pad arrives here, the
// bytes it was made from are already in the trace pipe. Nothing is changed in the kernel driver: if this reader
// cannot start, or stops, the filter works as before with the kernel's finger count.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const rawGroup, rawEvent = "tpfilter", "serio_byte"

type rawTap struct {
	root, inst string
	fd         int
	line       []byte
	st         alpsStream
	emu        *alpsEmu
	seen       time.Time        // when the last report came out of the bytes
	kern       map[uint16]int32 // position and pressure as the kernel last sent them
	Port       string
}

func tracefsRoot() string {
	for _, p := range []string{"/sys/kernel/tracing", "/sys/kernel/debug/tracing"} {
		if _, err := os.Stat(filepath.Join(p, "kprobe_events")); err == nil {
			return p
		}
	}
	return ""
}

// appendTo: files in tracefs cannot seek, so this is one plain write.
func appendTo(path, text string) error {
	fd, err := syscall.Open(path, syscall.O_WRONLY|syscall.O_APPEND, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	_, err = syscall.Write(fd, []byte(text))
	return err
}

var rawOwned bool // this process made the trace event (a test filter on a fake pad never does)

// rawCleanup removes the trace event of this process.
func rawCleanup() {
	if rawOwned {
		rawRemove()
		rawOwned = false
	}
}

// rawRemove removes the trace event, also one left over from a filter that was killed.
func rawRemove() {
	root := tracefsRoot()
	if root == "" {
		return
	}
	inst := filepath.Join(root, "instances", rawGroup)
	os.WriteFile(filepath.Join(inst, "events", rawGroup, rawEvent, "enable"), []byte("0"), 0o644)
	syscall.Rmdir(inst)
	appendTo(filepath.Join(root, "kprobe_events"), "-:"+rawGroup+"/"+rawEvent+"\n")
}

// openRawTap starts the reader for this pad. It is only for a pad on a PS/2 port that talks ALPS protocol v3.
func openRawTap(src *InputDevice, ax, ay AbsInfo) (*rawTap, error) {
	serio := filepath.Join("/sys/class/input", filepath.Base(src.Path), "device", "device")
	proto, _ := os.ReadFile(filepath.Join(serio, "protocol"))
	desc, _ := os.ReadFile(filepath.Join(serio, "description"))
	port := strings.TrimSpace(string(desc))
	if strings.TrimSpace(string(proto)) != "AlpsPS/2" || port == "" || ax.Max != alpsXMax || ay.Max != alpsYMax {
		return nil, errors.New("not an ALPS PS/2 pad with a 2000 x 1400 range")
	}
	if strings.ContainsAny(port, "\"\\\n") {
		return nil, fmt.Errorf("strange port name %q", port)
	}
	root := tracefsRoot()
	if root == "" {
		return nil, errors.New("this kernel has no kprobe trace events")
	}
	rawRemove()
	rawOwned = true
	t := &rawTap{root: root, inst: filepath.Join(root, "instances", rawGroup), fd: -1, emu: newAlpsEmu(), kern: map[uint16]int32{}, Port: port}
	if err := os.Mkdir(t.inst, 0o700); err != nil {
		return nil, err
	}
	// struct serio starts with a pointer; the port's name is the text right after it
	def := fmt.Sprintf("p:%s/%s serio_interrupt port=+%d($arg1):string data=$arg2:x8\n", rawGroup, rawEvent, strconv.IntSize/8)
	ev := filepath.Join(t.inst, "events", rawGroup, rawEvent)
	err := appendTo(filepath.Join(root, "kprobe_events"), def)
	if err == nil { // only the pad's port: the keyboard's bytes never leave the kernel
		err = os.WriteFile(filepath.Join(ev, "filter"), []byte(fmt.Sprintf("port == \"%s\"", port)), 0o644)
	}
	if err == nil {
		os.WriteFile(filepath.Join(t.inst, "buffer_size_kb"), []byte("64"), 0o644)
		err = os.WriteFile(filepath.Join(ev, "enable"), []byte("1"), 0o644)
	}
	if err == nil {
		t.fd, err = syscall.Open(filepath.Join(t.inst, "trace_pipe"), syscall.O_RDONLY|syscall.O_NONBLOCK, 0)
	}
	if err != nil {
		rawCleanup()
		return nil, err
	}
	return t, nil
}

func (t *rawTap) Close() {
	if t == nil {
		return
	}
	if t.fd >= 0 {
		syscall.Close(t.fd)
		t.fd = -1
	}
	rawCleanup()
}

var rawMark, rawData = []byte(": " + rawEvent + ":"), []byte("data=0x")

// drain reads every byte that is waiting and runs the kernel's rules on them.
func (t *rawTap) drain() {
	buf := make([]byte, 16384)
	for {
		n, err := syscall.Read(t.fd, buf)
		if n <= 0 || err != nil {
			return
		}
		t.line = append(t.line, buf[:n]...)
		for {
			i := bytes.IndexByte(t.line, '\n')
			if i < 0 {
				break
			}
			l := t.line[:i]
			t.line = t.line[i+1:]
			m, d := bytes.Index(l, rawMark), bytes.Index(l, rawData)
			if m < 0 || d < 0 {
				continue
			}
			ts := l[:m]
			if j := bytes.LastIndexByte(ts, ' '); j >= 0 {
				ts = ts[j+1:]
			}
			sec, e1 := strconv.ParseFloat(string(ts), 64)
			b, e2 := strconv.ParseUint(string(bytes.TrimSpace(l[d+len(rawData):])), 16, 8)
			if e1 != nil || e2 != nil {
				continue
			}
			if p := t.st.add(sec, byte(b)); p != nil && t.emu.packet(p) != nil {
				t.seen = time.Now()
			}
		}
		if len(t.line) > 4096 { // never a line this long: drop it
			t.line = t.line[:0]
		}
	}
}

// annotate puts the picture events in front of the end of each report in evs. It does so only when the report
// made from the raw bytes has the same position and pressure as the kernel's report: then both are the same
// report for sure. Any other report goes on without picture events, and the filter uses the kernel's count.
func (t *rawTap) annotate(evs []recEvent) []recEvent {
	t.drain()
	fresh := time.Since(t.seen) < 100*time.Millisecond
	out := make([]recEvent, 0, len(evs)+2)
	for _, e := range evs {
		if e.ev.Type == EV_ABS && (e.ev.Code == ABS_X || e.ev.Code == ABS_Y || e.ev.Code == ABS_PRESSURE) {
			t.kern[e.ev.Code] = e.ev.Value
		}
		if e.ev.Type == EV_SYN && e.ev.Code == 0 && fresh && t.kern[ABS_PRESSURE] == int32(t.emu.Z) &&
			(t.emu.Z == 0 || t.kern[ABS_X] == int32(t.emu.X) && t.kern[ABS_Y] == int32(t.emu.Y)) {
			for _, p := range t.emu.pictureEvents() {
				out = append(out, recEvent{e.t, p})
			}
		}
		out = append(out, e)
	}
	return out
}
