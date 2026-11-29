// The picture. With more than one contact, an ALPS v3 pad sends a second kind of packet after the position:
// 15 bits for the columns and 11 bits for the rows, one bit per electrode that feels something. The kernel
// keeps only a finger count and two corner points of it. raw_linux.go reads the pad's bytes next to the kernel
// and puts the picture into the event stream as events of its own type, so recordings carry it too.
package main

const (
	EV_PICTURE = 0x1e // not a kernel event type: made by this program, one group per report of the pad
	PIC_NONE   = 0    // the pad sent no picture with this report
	PIC_X      = 1    // value: the column bits (bit 0 = left)
	PIC_Y      = 2    // value: the row bits (bit 0 = bottom)
)

// What one picture says. The pad can see at most two fingers, so every picture is one finger or two.
const (
	picNo    = iota // no picture: the pad itself is sure of one contact
	picSmall        // one blob, small enough for one finger
	picEmpty        // a picture with nothing on one axis (a finger landing or lifting)
	picWide         // one blob, too wide for one finger: two fingers close together
	picSplit        // two blobs on an axis: two fingers
	picClasses
)

// PictureCal: the widest blob one finger makes (in electrodes), and what each kind of picture says about the
// finger count (log of: how often with two fingers / how often with one).
type PictureCal struct {
	OneX   int       `json:"one_x"`
	OneY   int       `json:"one_y"`
	OneSum int       `json:"one_sum"` // one_x + one_y can both be at their limit only with two fingers on a diagonal
	W      []float64 `json:"w"`
}

// blobSpan: the number of blobs in a row of bits, and the number of bits that are set.
func blobSpan(m int) (n, width int) {
	prev := false
	for ; m != 0; m >>= 1 {
		on := m&1 != 0
		if on {
			width++
			if !prev {
				n++
			}
		}
		prev = on
	}
	return
}

func (c *PictureCal) class(has bool, xm, ym int) int {
	if !has {
		return picNo
	}
	nx, wx := blobSpan(xm)
	ny, wy := blobSpan(ym)
	switch {
	case nx == 0 || ny == 0:
		return picEmpty
	case nx >= 2 || ny >= 2:
		return picSplit
	case wx > c.OneX || wy > c.OneY || wx+wy > c.OneSum:
		return picWide
	}
	return picSmall
}
