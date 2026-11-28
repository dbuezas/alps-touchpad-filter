"""The small part of Linux's input interface that the filter needs, with nothing but Python's standard library
(no python-evdev to install): read an input device, grab it, and make a virtual one with uinput.
The names follow python-evdev, so the two can be swapped."""
import collections, fcntl, glob, os, struct, types

# ---- event codes (linux/input-event-codes.h) ----
ecodes = types.SimpleNamespace(
    EV_SYN=0, EV_KEY=1, EV_ABS=3, SYN_REPORT=0,
    ABS_X=0, ABS_Y=1, ABS_PRESSURE=24, ABS_MT_SLOT=47, ABS_MT_POSITION_X=53, ABS_MT_POSITION_Y=54,
    BTN_LEFT=272, BTN_RIGHT=273, BTN_MIDDLE=274, BTN_TOUCH=330,
    BTN_TOOL_FINGER=325, BTN_TOOL_DOUBLETAP=333, BTN_TOOL_TRIPLETAP=334, BTN_TOOL_QUADTAP=335,
    INPUT_PROP_POINTER=0, INPUT_PROP_BUTTONPAD=2)
AbsInfo = collections.namedtuple("AbsInfo", "value min max fuzz flat resolution")

# ---- ioctl numbers (asm-generic/ioctl.h) ----
def _ioc(direction, kind, nr, size): return (direction << 30) | (size << 16) | (ord(kind) << 8) | nr
_R, _W = 2, 1
EVIOCGID = _ioc(_R, "E", 0x02, 8)
def EVIOCGNAME(n): return _ioc(_R, "E", 0x06, n)
def EVIOCGPROP(n): return _ioc(_R, "E", 0x09, n)
def EVIOCGBIT(ev, n): return _ioc(_R, "E", 0x20 + ev, n)
def EVIOCGABS(code): return _ioc(_R, "E", 0x40 + code, 24)
EVIOCGRAB = _ioc(_W, "E", 0x90, 4)
UI_DEV_CREATE, UI_DEV_DESTROY = _ioc(0, "U", 1, 0), _ioc(0, "U", 2, 0)
UI_DEV_SETUP, UI_ABS_SETUP = _ioc(_W, "U", 3, 92), _ioc(_W, "U", 4, 28)
UI_SET_EVBIT, UI_SET_KEYBIT, UI_SET_ABSBIT, UI_SET_PROPBIT = (_ioc(_W, "U", n, 4) for n in (100, 101, 103, 110))

EVENT = struct.Struct("llHHi")      # struct input_event: time (2 longs), type, code, value

class Event:
    __slots__ = ("sec", "usec", "type", "code", "value")
    def __init__(self, sec, usec, type, code, value): self.sec, self.usec, self.type, self.code, self.value = sec, usec, type, code, value
    def timestamp(self): return self.sec + self.usec / 1e6

def _bits(buf):
    return [i * 8 + b for i, byte in enumerate(buf) for b in range(8) if byte >> b & 1]

def list_devices():
    return sorted(glob.glob("/dev/input/event*"), key=lambda p: int(p[len("/dev/input/event"):]))

class InputDevice:
    def __init__(self, path):
        self.path = path; self.fd = os.open(path, os.O_RDONLY | os.O_NONBLOCK)
        buf = bytearray(256); fcntl.ioctl(self.fd, EVIOCGNAME(256), buf)
        self.name = bytes(buf).split(b"\0", 1)[0].decode("utf-8", "replace")
        buf = bytearray(8); fcntl.ioctl(self.fd, EVIOCGID, buf)
        self.info = types.SimpleNamespace(**dict(zip(("bustype", "vendor", "product", "version"), struct.unpack("HHHH", buf))))
    def _evbits(self, ev, size):
        buf = bytearray(size)
        try: fcntl.ioctl(self.fd, EVIOCGBIT(ev, size), buf)
        except OSError: return []
        return _bits(buf)
    def capabilities(self, absinfo=False):
        """{event type: [codes]}; with absinfo=True the EV_ABS list holds (code, AbsInfo) pairs"""
        out = {}
        for ev, size in ((ecodes.EV_KEY, 96), (ecodes.EV_ABS, 8)):
            codes = self._evbits(ev, size)
            if not codes: continue
            if ev == ecodes.EV_ABS and absinfo:
                pairs = []
                for c in codes:
                    buf = bytearray(24); fcntl.ioctl(self.fd, EVIOCGABS(c), buf); pairs.append((c, AbsInfo(*struct.unpack("iiiiii", buf))))
                codes = pairs
            out[ev] = codes
        return out
    def input_props(self):
        buf = bytearray(8)
        try: fcntl.ioctl(self.fd, EVIOCGPROP(8), buf)
        except OSError: return []
        return _bits(buf)
    def grab(self): fcntl.ioctl(self.fd, EVIOCGRAB, 1)
    def ungrab(self): fcntl.ioctl(self.fd, EVIOCGRAB, 0)
    def read(self):
        """all events that are waiting (a list, maybe empty); raises OSError when the device is gone"""
        try: data = os.read(self.fd, EVENT.size * 256)
        except BlockingIOError: return []
        return [Event(*EVENT.unpack_from(data, o)) for o in range(0, len(data) - EVENT.size + 1, EVENT.size)]
    def read_one(self):
        try: data = os.read(self.fd, EVENT.size)
        except BlockingIOError: return None
        return Event(*EVENT.unpack(data)) if len(data) == EVENT.size else None
    def close(self):
        try: os.close(self.fd)
        except OSError: pass

class UInput:
    """A virtual input device. cap: {EV_KEY: [codes], EV_ABS: [(code, AbsInfo), ...]}"""
    def __init__(self, cap, name, vendor=1, product=1, version=1, bustype=3, input_props=()):
        self.fd = os.open("/dev/uinput", os.O_WRONLY | os.O_NONBLOCK)
        for ev, codes in cap.items():
            fcntl.ioctl(self.fd, UI_SET_EVBIT, ev)
            for c in codes:
                if ev == ecodes.EV_ABS:
                    code, a = c
                    fcntl.ioctl(self.fd, UI_SET_ABSBIT, code)
                    fcntl.ioctl(self.fd, UI_ABS_SETUP, struct.pack("H2xiiiiii", code, a.value, a.min, a.max, a.fuzz, a.flat, a.resolution))
                else: fcntl.ioctl(self.fd, UI_SET_KEYBIT, c)
        for p in input_props: fcntl.ioctl(self.fd, UI_SET_PROPBIT, p)
        fcntl.ioctl(self.fd, UI_DEV_SETUP, struct.pack("HHHH80sI", bustype, vendor, product, version, name.encode()[:79], 0))
        fcntl.ioctl(self.fd, UI_DEV_CREATE)
    def write(self, type, code, value): os.write(self.fd, EVENT.pack(0, 0, type, code, int(value)))
    def syn(self): self.write(ecodes.EV_SYN, ecodes.SYN_REPORT, 0)
    def close(self):
        try: fcntl.ioctl(self.fd, UI_DEV_DESTROY); os.close(self.fd)
        except OSError: pass
