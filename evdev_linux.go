// The small part of Linux's input interface that the filter needs: read an input device, grab it, and make
// a virtual one with uinput. Standard library only.
package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

// ioctl numbers (asm-generic/ioctl.h)
func ioc(dir, kind, nr, size uintptr) uintptr { return dir<<30 | size<<16 | kind<<8 | nr }

const iocRead, iocWrite = 2, 1

var (
	evSize       = int(unsafe.Sizeof(syscall.Timeval{})) + 8 // struct input_event: time, type, code, value
	eviocgid     = ioc(iocRead, 'E', 0x02, 8)
	eviocgrab    = ioc(iocWrite, 'E', 0x90, 4)
	uiDevCreate  = ioc(0, 'U', 1, 0)
	uiDevDestroy = ioc(0, 'U', 2, 0)
	uiDevSetup   = ioc(iocWrite, 'U', 3, 92)
	uiAbsSetup   = ioc(iocWrite, 'U', 4, 28)
	uiSetEvbit   = ioc(iocWrite, 'U', 100, 4)
	uiSetKeybit  = ioc(iocWrite, 'U', 101, 4)
	uiSetAbsbit  = ioc(iocWrite, 'U', 103, 4)
	uiSetPropbit = ioc(iocWrite, 'U', 110, 4)
)

func ioctlPtr(fd uintptr, req uintptr, buf []byte) error {
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(unsafe.Pointer(&buf[0])))
	if e != 0 {
		return e
	}
	return nil
}
func ioctlInt(fd uintptr, req uintptr, v uintptr) error {
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, v)
	if e != 0 {
		return e
	}
	return nil
}

func bits(buf []byte) map[uint16]bool {
	m := map[uint16]bool{}
	for i, b := range buf {
		for k := 0; k < 8; k++ {
			if b>>k&1 != 0 {
				m[uint16(i*8+k)] = true
			}
		}
	}
	return m
}

type InputDevice struct {
	Path string
	Name string
	ID   struct{ Bustype, Vendor, Product, Version uint16 }
	f    *os.File
}

func OpenDevice(path string) (*InputDevice, error) {
	f, err := os.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	d := &InputDevice{Path: path, f: f}
	buf := make([]byte, 256)
	if err := ioctlPtr(f.Fd(), ioc(iocRead, 'E', 0x06, 256), buf); err == nil {
		d.Name = strings.SplitN(string(buf), "\x00", 2)[0]
	}
	id := make([]byte, 8)
	if err := ioctlPtr(f.Fd(), eviocgid, id); err == nil {
		d.ID.Bustype, d.ID.Vendor = binary.LittleEndian.Uint16(id[0:]), binary.LittleEndian.Uint16(id[2:])
		d.ID.Product, d.ID.Version = binary.LittleEndian.Uint16(id[4:]), binary.LittleEndian.Uint16(id[6:])
	}
	return d, nil
}

func (d *InputDevice) evbits(ev, size uintptr) map[uint16]bool {
	buf := make([]byte, size)
	if ioctlPtr(d.f.Fd(), ioc(iocRead, 'E', 0x20+ev, size), buf) != nil {
		return map[uint16]bool{}
	}
	return bits(buf)
}
func (d *InputDevice) Keys() map[uint16]bool { return d.evbits(EV_KEY, 96) }
func (d *InputDevice) Abs() map[uint16]bool  { return d.evbits(EV_ABS, 8) }
func (d *InputDevice) Props() map[uint16]bool {
	buf := make([]byte, 8)
	if ioctlPtr(d.f.Fd(), ioc(iocRead, 'E', 0x09, 8), buf) != nil {
		return map[uint16]bool{}
	}
	return bits(buf)
}
func (d *InputDevice) AbsInfo(code uint16) (AbsInfo, error) {
	buf := make([]byte, 24)
	if err := ioctlPtr(d.f.Fd(), ioc(iocRead, 'E', 0x40+uintptr(code), 24), buf); err != nil {
		return AbsInfo{}, err
	}
	v := func(i int) int32 { return int32(binary.LittleEndian.Uint32(buf[4*i:])) }
	return AbsInfo{v(0), v(1), v(2), v(3), v(4), v(5)}, nil
}
func (d *InputDevice) Grab(on bool) error {
	v := uintptr(0)
	if on {
		v = 1
	}
	return ioctlInt(d.f.Fd(), eviocgrab, v)
}

// Read waits for events and returns all that came. An error means the device is gone.
func (d *InputDevice) Read() ([]Event, error) {
	buf := make([]byte, evSize*64)
	n, err := d.f.Read(buf)
	if err != nil {
		return nil, err
	}
	var evs []Event
	for o := 0; o+evSize <= n; o += evSize {
		b := buf[o+evSize-8:]
		evs = append(evs, Event{binary.LittleEndian.Uint16(b[0:]), binary.LittleEndian.Uint16(b[2:]), int32(binary.LittleEndian.Uint32(b[4:]))})
	}
	return evs, nil
}

// ReadTimed is Read with the kernel's time of each event (seconds, as in the recordings).
func (d *InputDevice) ReadTimed() ([]recEvent, error) {
	buf := make([]byte, evSize*64)
	n, err := d.f.Read(buf)
	if err != nil {
		return nil, err
	}
	var evs []recEvent
	half := (evSize - 8) / 2 // struct timeval: two numbers of 8 bytes, or of 4 on a 32-bit system
	num := func(b []byte) float64 {
		if half == 8 {
			return float64(int64(binary.LittleEndian.Uint64(b)))
		}
		return float64(int32(binary.LittleEndian.Uint32(b)))
	}
	for o := 0; o+evSize <= n; o += evSize {
		b := buf[o+evSize-8:]
		t := num(buf[o:]) + num(buf[o+half:])/1e6
		evs = append(evs, recEvent{t, Event{binary.LittleEndian.Uint16(b[0:]), binary.LittleEndian.Uint16(b[2:]), int32(binary.LittleEndian.Uint32(b[4:]))}})
	}
	return evs, nil
}
func (d *InputDevice) Close() { d.f.Close() }

// IsTouchpad: a pad with absolute X/Y, pressure, BTN_TOUCH and BTN_TOOL_FINGER.
func (d *InputDevice) IsTouchpad() bool {
	k, a := d.Keys(), d.Abs()
	return k[BTN_TOUCH] && k[BTN_TOOL_FINGER] && a[ABS_X] && a[ABS_Y] && a[ABS_PRESSURE]
}

// FindPad returns the device called `name`, else the first real touchpad that is not one of our own
// virtual pads. nil when there is none.
func FindPad(name string) *InputDevice {
	paths, _ := filepath.Glob("/dev/input/event*")
	num := func(p string) int { n, _ := strconv.Atoi(strings.TrimPrefix(p, "/dev/input/event")); return n }
	sort.Slice(paths, func(i, j int) bool { return num(paths[i]) < num(paths[j]) })
	for _, p := range paths {
		d, err := OpenDevice(p)
		if err != nil {
			continue
		}
		if name != "" && d.Name == name || name == "" && d.IsTouchpad() && !strings.HasSuffix(d.Name, Suffix) {
			return d
		}
		d.Close()
	}
	return nil
}

// UInput is a virtual input device.
type UInput struct{ f *os.File }

type AbsAxis struct {
	Code uint16
	Info AbsInfo
}

func NewUInput(name string, bustype, vendor, product, version uint16, keys []uint16, axes []AbsAxis, props []uint16) (*UInput, error) {
	f, err := os.OpenFile("/dev/uinput", os.O_WRONLY, 0)
	if err != nil {
		return nil, fmt.Errorf("/dev/uinput: %v", err)
	}
	fd := f.Fd()
	fail := func(what string, err error) (*UInput, error) {
		f.Close()
		return nil, fmt.Errorf("uinput %s: %v", what, err)
	}
	if err := ioctlInt(fd, uiSetEvbit, EV_KEY); err != nil {
		return fail("keys", err)
	}
	for _, c := range keys {
		if err := ioctlInt(fd, uiSetKeybit, uintptr(c)); err != nil {
			return fail("key", err)
		}
	}
	if err := ioctlInt(fd, uiSetEvbit, EV_ABS); err != nil {
		return fail("axes", err)
	}
	for _, a := range axes {
		if err := ioctlInt(fd, uiSetAbsbit, uintptr(a.Code)); err != nil {
			return fail("axis", err)
		}
		b := make([]byte, 28)
		binary.LittleEndian.PutUint16(b[0:], a.Code)
		for i, v := range []int32{a.Info.Value, a.Info.Min, a.Info.Max, a.Info.Fuzz, a.Info.Flat, a.Info.Resolution} {
			binary.LittleEndian.PutUint32(b[4+4*i:], uint32(v))
		}
		if err := ioctlPtr(fd, uiAbsSetup, b); err != nil {
			return fail("axis setup", err)
		}
	}
	for _, p := range props {
		if err := ioctlInt(fd, uiSetPropbit, uintptr(p)); err != nil {
			return fail("property", err)
		}
	}
	b := make([]byte, 92)
	binary.LittleEndian.PutUint16(b[0:], bustype)
	binary.LittleEndian.PutUint16(b[2:], vendor)
	binary.LittleEndian.PutUint16(b[4:], product)
	binary.LittleEndian.PutUint16(b[6:], version)
	copy(b[8:8+79], name)
	if err := ioctlPtr(fd, uiDevSetup, b); err != nil {
		return fail("setup", err)
	}
	if err := ioctlInt(fd, uiDevCreate, 0); err != nil {
		return fail("create", err)
	}
	return &UInput{f}, nil
}

func (u *UInput) Write(typ, code uint16, value int32) {
	b := make([]byte, evSize)
	o := evSize - 8
	binary.LittleEndian.PutUint16(b[o:], typ)
	binary.LittleEndian.PutUint16(b[o+2:], code)
	binary.LittleEndian.PutUint32(b[o+4:], uint32(value))
	u.f.Write(b)
}
func (u *UInput) Syn() { u.Write(EV_SYN, 0, 0) }
func (u *UInput) Close() {
	ioctlInt(u.f.Fd(), uiDevDestroy, 0)
	u.f.Close()
}
