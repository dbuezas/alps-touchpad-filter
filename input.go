// Linux input events: the kernel's pad is found and silenced with them, and the virtual pad speaks them.
package main

const (
	EV_SYN, EV_KEY, EV_ABS                   = 0, 1, 3
	ABS_X, ABS_Y, ABS_PRESSURE               = 0, 1, 24
	BTN_LEFT, BTN_RIGHT, BTN_MIDDLE          = 272, 273, 274
	BTN_TOUCH, BTN_TOOL_FINGER               = 330, 325
	BTN_TOOL_DOUBLETAP, BTN_TOOL_TRIPLETAP   = 333, 334
	BTN_TOOL_QUADTAP                         = 335
	INPUT_PROP_POINTER, INPUT_PROP_BUTTONPAD = 0, 2
)

type AbsInfo struct{ Value, Min, Max, Fuzz, Flat, Resolution int32 }

type Event struct {
	Type, Code uint16
	Value      int32
}
