// The tap: listen to the bytes the pad sends (R7: listen only; the kernel driver stays as it is).
//
// A kprobe trace event on the kernel function serio_interrupt gives every byte of one PS/2 port, limited
// inside the kernel to the pad's port, so the keyboard's bytes are never read.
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
)

const tapGroup, tapEvent = "tpfilter", "pad_byte"

type TimedByte struct {
	T float64 // the kernel's clock, seconds
	B byte
}

type Tap struct {
	Port string
	C    chan []TimedByte
	root string
	pipe *os.File
}

func tracefs() string {
	for _, p := range []string{"/sys/kernel/tracing", "/sys/kernel/debug/tracing"} {
		if _, err := os.Stat(filepath.Join(p, "kprobe_events")); err == nil {
			return p
		}
	}
	return ""
}

// traceWrite: files in tracefs take one plain write.
func traceWrite(path, text string, flag int) error {
	fd, err := syscall.Open(path, syscall.O_WRONLY|flag, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	_, err = syscall.Write(fd, []byte(text))
	return err
}

// tapRemove takes the trace event away, also one left by a program that was killed.
func tapRemove(root string) {
	inst := filepath.Join(root, "instances", tapGroup)
	traceWrite(filepath.Join(inst, "events", tapGroup, tapEvent, "enable"), "0", 0)
	syscall.Rmdir(inst)
	traceWrite(filepath.Join(root, "kprobe_events"), "-:"+tapGroup+"/"+tapEvent+"\n", syscall.O_APPEND)
}

// OpenTap starts to listen to the PS/2 port of the pad src. It is for an ALPS pad only.
func OpenTap(src *InputDevice) (*Tap, error) {
	serio := filepath.Join("/sys/class/input", filepath.Base(src.Path), "device", "device")
	proto, _ := os.ReadFile(filepath.Join(serio, "protocol"))
	desc, _ := os.ReadFile(filepath.Join(serio, "description"))
	port := strings.TrimSpace(string(desc))
	if strings.TrimSpace(string(proto)) != "AlpsPS/2" || port == "" || strings.ContainsAny(port, "\"\\\n") {
		return nil, errors.New("not an ALPS pad on a PS/2 port")
	}
	root := tracefs()
	if root == "" {
		return nil, errors.New("this kernel has no kprobe trace events")
	}
	tapRemove(root)
	inst := filepath.Join(root, "instances", tapGroup)
	ev := filepath.Join(inst, "events", tapGroup, tapEvent)
	// struct serio starts with a pointer; the port's name is the text right after it
	def := fmt.Sprintf("p:%s/%s serio_interrupt port=+%d($arg1):string data=$arg2:x8\n", tapGroup, tapEvent, strconv.IntSize/8)
	err := os.Mkdir(inst, 0o700)
	if err == nil {
		err = traceWrite(filepath.Join(root, "kprobe_events"), def, syscall.O_APPEND)
	}
	if err == nil {
		err = traceWrite(filepath.Join(ev, "filter"), fmt.Sprintf("port == \"%s\"", port), 0)
	}
	if err == nil {
		traceWrite(filepath.Join(inst, "trace_clock"), "mono", 0) // the clock that time.Now measures with
		traceWrite(filepath.Join(inst, "buffer_size_kb"), "64", 0)
		err = traceWrite(filepath.Join(ev, "enable"), "1", 0)
	}
	var fd int
	if err == nil {
		fd, err = syscall.Open(filepath.Join(inst, "trace_pipe"), syscall.O_RDONLY|syscall.O_NONBLOCK, 0)
	}
	if err != nil {
		tapRemove(root)
		return nil, err
	}
	t := &Tap{Port: port, C: make(chan []TimedByte, 64), root: root, pipe: os.NewFile(uintptr(fd), "trace_pipe")}
	go t.read()
	return t, nil
}

func (t *Tap) Close() {
	t.pipe.Close()
	tapRemove(t.root)
}

var tapMark, tapData = []byte(": " + tapEvent + ":"), []byte("data=0x")

// read sends the bytes as they come. It ends (and closes C) when the pipe is closed.
func (t *Tap) read() {
	defer close(t.C)
	buf := make([]byte, 16384)
	var rest []byte
	for {
		n, err := t.pipe.Read(buf)
		if n <= 0 || err != nil {
			return
		}
		rest = append(rest, buf[:n]...)
		var out []TimedByte
		for {
			i := bytes.IndexByte(rest, '\n')
			if i < 0 {
				break
			}
			line := rest[:i]
			rest = rest[i+1:]
			m, d := bytes.Index(line, tapMark), bytes.Index(line, tapData)
			if m < 0 || d < 0 {
				continue
			}
			ts := line[:m]
			if j := bytes.LastIndexByte(ts, ' '); j >= 0 {
				ts = ts[j+1:]
			}
			sec, e1 := strconv.ParseFloat(string(ts), 64)
			b, e2 := strconv.ParseUint(string(bytes.TrimSpace(line[d+len(tapData):])), 16, 8)
			if e1 == nil && e2 == nil {
				out = append(out, TimedByte{sec, byte(b)})
			}
		}
		if len(out) > 0 {
			t.C <- out
		}
	}
}
