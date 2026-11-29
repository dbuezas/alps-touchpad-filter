// The pad's own language: an ALPS protocol v3 ("Pinnacle") touchpad on a PS/2 port sends packets of 6 bytes.
// A position packet has one exact position, the pressure and the buttons. When the pad feels more than one
// contact, a picture packet follows it: one bit for each of its 15 columns and 11 rows that feels something.
// One position packet and its picture (if any) are one Report.
package main

const (
	PadW, PadH = 2000, 1400 // range of the exact position
	Cols, Rows = 15, 11     // electrodes: column 0 is left, row 0 is at the bottom
)

type Packet [6]byte

// Report is what the pad says at one moment.
type Report struct {
	T                   float64 // seconds
	X, Y, Z             int     // exact position and pressure (0-127); all 0 when the pad feels nothing
	Left, Right, Middle bool
	Pic                 bool // a picture came with it
	ColBits, RowBits    int
}

// Framer cuts the pad's bytes into packets. The first byte of a packet has the bits 0x8f set, the other
// five are below 0x80, and the bytes of one packet come about 1 ms apart.
type Framer struct {
	buf  []byte
	last float64
}

func (f *Framer) Add(t float64, b byte) (Packet, bool) {
	if len(f.buf) > 0 && t-f.last > 0.02 {
		f.buf = f.buf[:0]
	}
	f.last = t
	switch {
	case len(f.buf) == 0 && b&0x8f != 0x8f:
		return Packet{}, false
	case len(f.buf) > 0 && b >= 0x80:
		f.buf = append(f.buf[:0], b)
		return Packet{}, false
	}
	f.buf = append(f.buf, b)
	if len(f.buf) < 6 {
		return Packet{}, false
	}
	var p Packet
	copy(p[:], f.buf)
	f.buf = f.buf[:0]
	return p, true
}

func (p Packet) isPicture() bool { return p[0]&0x40 != 0 }

// position: what a position packet says (without the time).
func (p Packet) position() Report {
	return Report{X: int(p[1]&0x7f)<<4 | int(p[4]&0x30)>>2 | int(p[0]&0x30)>>4, Y: int(p[2]&0x7f)<<4 | int(p[4]&0x0f),
		Z: int(p[5] & 0x7f), Left: p[3]&1 != 0, Right: p[3]&2 != 0, Middle: p[3]&4 != 0}
}
func (p Packet) pictureFollows() bool { return p[4]&0x40 != 0 }

// Assembler joins each position packet with the picture packet that follows it.
type Assembler struct {
	held    Report
	holding bool
}

// PictureWait is how long a picture packet may take to follow its position packet (it comes 6-8 ms after).
const PictureWait = 0.015

// Add takes one packet and gives the reports that are complete now (none, one or two).
func (a *Assembler) Add(t float64, p Packet) []Report {
	var out []Report
	if p.isPicture() {
		r := Report{T: t}
		if a.holding {
			r, a.holding = a.held, false
		}
		r.Pic = true
		r.ColBits = int(p[4]&0x7e)<<8 | int(p[1]&0x7f)<<2 | int(p[0]&0x30)>>4
		r.RowBits = int(p[3]&0x70)<<4 | int(p[2]&0x7f)<<1 | int(p[4]&1)
		return append(out, r)
	}
	out = a.Flush(out)
	r := p.position()
	r.T = t
	if p.pictureFollows() {
		a.held, a.holding = r, true
		return out
	}
	return append(out, r)
}

// Flush gives up the wait for a picture: the held position goes out alone.
func (a *Assembler) Flush(out []Report) []Report {
	if a.holding {
		a.holding = false
		out = append(out, a.held)
	}
	return out
}

// Waiting says since when a position waits for its picture.
func (a *Assembler) Waiting() (since float64, ok bool) { return a.held.T, a.holding }

// blobs lists the runs of set bits in one axis of a picture: first electrode and width.
func blobs(bits int) [][2]int {
	var out [][2]int
	for i := 0; bits>>i != 0; i++ {
		if bits>>i&1 == 0 {
			continue
		}
		j := i
		for bits>>j&1 != 0 {
			j++
		}
		out = append(out, [2]int{i, j - i})
		i = j
	}
	return out
}
