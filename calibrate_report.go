// Draw what the calibration found: one self-contained HTML page with inline SVG (no libraries needed).
package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const mapGX, mapGY = 10, 7 // cells across the pad, in the report's maps and in the live map while recording

var htmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#x27;")

func esc(s string) string { return htmlEscaper.Replace(s) }

// cell is one area of a map: a value, or nothing when it had too few samples.
type cell struct {
	v  int
	ok bool
}

type report struct {
	rng [4]int // the pad's coordinate range
	out []string
}

// grid sorts the pressure of the frames that pass cond into the cells of the pad and reduces each cell
// with fn (which gets the sorted values).
func (r *report) grid(fr []frame, cond func(*frame) bool, fn func([]int) int) [][]cell {
	const minN = 6
	var cells [mapGY][mapGX][]int
	for i := range fr {
		f := &fr[i]
		if cond(f) {
			y := clampI((f.y-r.rng[2])*mapGY/maxI(1, r.rng[3]-r.rng[2]), 0, mapGY-1)
			x := clampI((f.x-r.rng[0])*mapGX/maxI(1, r.rng[1]-r.rng[0]), 0, mapGX-1)
			cells[y][x] = append(cells[y][x], f.p)
		}
	}
	g := make([][]cell, mapGY)
	for y := range cells {
		g[y] = make([]cell, mapGX)
		for x, c := range cells[y] {
			if len(c) >= minN {
				sort.Ints(c)
				g[y][x] = cell{fn(c), true}
			}
		}
	}
	return g
}

func maxI(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// pct: the value at share q of a sorted list.
func pct(q float64) func([]int) int {
	return func(c []int) int {
		i := int(q * float64(len(c)))
		if i > len(c)-1 {
			i = len(c) - 1
		}
		return c[i]
	}
}

// heatColour: blue (low) -> white -> orange (high)
func heatColour(v, lo, hi float64) string {
	t := 0.5
	if hi != lo {
		t = math.Max(0, math.Min(1, (v-lo)/(hi-lo)))
	}
	a, b, u := [3]float64{38, 84, 160}, [3]float64{245, 245, 245}, t*2
	if t >= 0.5 {
		a, b, u = [3]float64{245, 245, 245}, [3]float64{214, 96, 30}, t*2-2+1
	}
	return fmt.Sprintf("rgb(%d,%d,%d)", roundInt(a[0]+(b[0]-a[0])*u), roundInt(a[1]+(b[1]-a[1])*u), roundInt(a[2]+(b[2]-a[2])*u))
}

func (r *report) heat(title, note string, g [][]cell, lo, hi float64) {
	const cw, ch = 46, 38
	var o strings.Builder
	fmt.Fprintf(&o, `<figure><figcaption><b>%s</b><br>%s</figcaption><svg viewBox="0 0 %d %d" width="%d">`, esc(title), esc(note), mapGX*cw+2, mapGY*ch+2, mapGX*cw+2)
	for y, row := range g {
		for x, c := range row {
			fill, text := "#ddd", "·"
			if c.ok {
				fill, text = heatColour(float64(c.v), lo, hi), fmt.Sprint(c.v)
			}
			fmt.Fprintf(&o, `<rect x="%d" y="%d" width="%d" height="%d" fill="%s" stroke="#fff"/>`, x*cw+1, y*ch+1, cw, ch, fill)
			fmt.Fprintf(&o, `<text x="%d" y="%d" text-anchor="middle" font-size="13" fill="#222">%s</text>`, x*cw+1+cw/2, y*ch+1+ch/2+5, text)
		}
	}
	o.WriteString("</svg></figure>")
	r.out = append(r.out, o.String())
}

type point struct{ x, y float64 }
type series struct {
	name, colour string
	pts          []point
}
type shade struct {
	a, b   float64
	colour string
}

// short writes a number as a person would: at most 6 digits, no zeros at the end.
func short(v float64) string { return fmt.Sprintf("%.6g", v) }

// lines draws curves. ymax 0 = a little above the highest point.
func (r *report) lines(title, note string, ss []series, xmax float64, xlabel string, ymax float64, w, h int, shades []shade) {
	if ymax == 0 {
		ymax = 1e-9
		for _, s := range ss {
			for _, p := range s.pts {
				ymax = math.Max(ymax, p.y)
			}
		}
		ymax *= 1.05
	}
	const L, B, T, R = 46, 30, 8, 8
	X := func(x float64) float64 { return L + float64(w-L-R)*x/xmax }
	Y := func(y float64) float64 { return float64(h-B) - float64(h-B-T)*math.Min(y, ymax)/ymax }
	var o strings.Builder
	fmt.Fprintf(&o, `<figure><figcaption><b>%s</b><br>%s</figcaption><svg viewBox="0 0 %d %d" width="%d">`, esc(title), esc(note), w, h, w)
	for _, s := range shades {
		fmt.Fprintf(&o, `<rect x="%.1f" y="%d" width="%.1f" height="%d" fill="%s" opacity=".25"/>`, X(s.a), T, X(s.b)-X(s.a), h-B-T, s.colour)
	}
	fmt.Fprintf(&o, `<path d="M%d %d V%d H%d" fill="none" stroke="#888"/>`, L, T, h-B, w-R)
	for i := 0; i < 6; i++ {
		xv := xmax * float64(i) / 5
		fmt.Fprintf(&o, `<text x="%.1f" y="%d" font-size="11" text-anchor="middle" fill="#555">%s</text>`, X(xv), h-B+14, short(roundTo(xv, 1)))
	}
	fmt.Fprintf(&o, `<text x="%d" y="%d" font-size="11" text-anchor="end" fill="#555">%s</text>`, w-R, h-2, esc(xlabel))
	fmt.Fprintf(&o, `<text x="%d" y="%d" font-size="11" fill="#555">%s</text>`, 2, T+10, short(roundTo(ymax, 2)))
	for k, s := range ss {
		if len(s.pts) > 0 {
			o.WriteString(`<path d="M`)
			for i, p := range s.pts {
				if i > 0 {
					o.WriteString(" L")
				}
				fmt.Fprintf(&o, "%.1f %.1f", X(p.x), Y(p.y))
			}
			fmt.Fprintf(&o, `" fill="none" stroke="%s" stroke-width="2"/>`, s.colour)
		}
		fmt.Fprintf(&o, `<text x="%d" y="%d" font-size="12" fill="%s">— %s</text>`, L+8+135*(k%4), T+12+14*(k/4), s.colour, esc(s.name))
	}
	o.WriteString("</svg></figure>")
	r.out = append(r.out, o.String())
}

// bars: one bar per value, up (orange) for above 0 and down (blue) for below.
func (r *report) bars(title, note string, labels []string, values []float64, w int) {
	const h, L, B, T = 200, 10, 34, 8
	m := 0.0
	for _, v := range values {
		m = math.Max(m, math.Abs(v))
	}
	if m == 0 {
		m = 1
	}
	bw := float64(w-2*L) / float64(len(values))
	mid := T + float64(h-B-T)/2
	var o strings.Builder
	fmt.Fprintf(&o, `<figure><figcaption><b>%s</b><br>%s</figcaption><svg viewBox="0 0 %d %d" width="%d">`, esc(title), esc(note), w, h, w)
	fmt.Fprintf(&o, `<line x1="%d" x2="%d" y1="%.1f" y2="%.1f" stroke="#888"/>`, L, w-L, mid, mid)
	for i, v := range values {
		hh := float64(h-B-T) / 2 * math.Abs(v) / m
		x := L + float64(i)*bw
		y, ty, fill := mid, mid+hh+12, "#2654a0"
		if v > 0 {
			y, fill = mid-hh, "#d6601e"
			ty = y - 3
		}
		fmt.Fprintf(&o, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="%s"/>`, x+3, y, bw-6, hh, fill)
		fmt.Fprintf(&o, `<text x="%.1f" y="%.1f" font-size="11" text-anchor="middle" fill="#222">%+.1f</text>`, x+bw/2, ty, v)
		fmt.Fprintf(&o, `<text x="%.1f" y="%d" font-size="11" text-anchor="middle" fill="#555">%s</text>`, x+bw/2, h-8, esc(labels[i]))
	}
	o.WriteString("</svg></figure>")
	r.out = append(r.out, o.String())
}

// pressureHist: percent of the frames that pass cond at each pressure value.
func pressureHist(fr []frame, cond func(*frame) bool) []point {
	var c [128]int
	n := 0
	for i := range fr {
		if cond(&fr[i]) {
			c[clampI(fr[i].p, 0, 127)]++
			n++
		}
	}
	if n == 0 {
		n = 1
	}
	pts := make([]point, len(c))
	for p, v := range c {
		pts[p] = point{float64(p), 100.0 * float64(v) / float64(n)}
	}
	return pts
}

// writeReport draws the recordings in capdir and the calibration made from them into the page `out`.
// active: the filter now runs with this calibration (the page then says so in its first line).
func writeReport(capdir string, cal *Calibration, active bool, out string) error {
	rec := openRecordings(capdir)
	r := &report{rng: [4]int{0, 1, 0, 1}}
	if rng := cal.Range; len(rng) == 4 {
		copy(r.rng[:], rng)
	} else if rng := padRange(capdir); len(rng) == 4 {
		copy(r.rng[:], rng)
	}
	off := int(cal.Press.Off) // the same bands and limits as the filter
	var bands []int
	for _, b := range cal.Hmm.Pb {
		bands = append(bands, int(b))
	}
	// only the newest session of each kind is drawn
	loadAll := func(names ...string) []frame {
		var fr []frame
		for _, n := range names {
			if rec.has(n) {
				fr = append(fr, rec.load(n)...)
			}
		}
		return fr
	}
	one, light := loadAll("one_normal", "one_strokes"), loadAll("one_light")
	near, two := loadAll("near"), loadAll("two_still", "two_slow", "two_side")
	touch := func(f *frame) bool { return f.touch }
	oneFinger := func(f *frame) bool { return f.touch && f.p >= off && f.n == 1 }
	twoFingers := func(f *frame) bool { return f.touch && f.n >= 2 }

	r.out = append(r.out, `<!doctype html><meta charset="utf-8"><title>Touchpad calibration</title><style>body{font:15px/1.45 system-ui,sans-serif;max-width:1180px;margin:24px auto;padding:0 16px;color:#222;background:#fafafa}`+
		`figure{display:inline-block;vertical-align:top;margin:10px 14px 18px 0}figcaption{font-size:13px;color:#444;max-width:520px;margin-bottom:6px}h2{margin-top:34px;border-bottom:1px solid #ccc}svg{background:#fff;border:1px solid #ddd}</style>`)
	head := `<h1>Touchpad calibration report</h1>`
	if active {
		head += `<p style="background:#dff3e3;border:1px solid #6bb37a;padding:10px 14px;border-radius:6px"><b>The calibration is finished.</b> The filter now uses these values. You can close this page.</p>`
	}
	made := cal.Made
	if made == "" {
		made = "?"
	}
	r.out = append(r.out, head+fmt.Sprintf(`<p>Made %s from the recordings in <code>%s</code>. The pad is drawn as you see it from above; numbers are the pad's pressure value (0-127). The maps cover the full range the pad reports (x %d-%d, y %d-%d); cells that no finger can reach stay grey.</p>`,
		esc(made), esc(capdir), r.rng[0], r.rng[1], r.rng[2], r.rng[3]))

	// --- 1) pressure over the pad ---
	r.out = append(r.out, "<h2>1. Pressure in each area of the pad</h2><p>If these maps are not even, the pad is more sensitive in some places than in others. Grey cells had too few samples.</p>")
	r.heat("One finger, normal pressure", "median pressure", r.grid(one, oneFinger, pct(0.5)), 95, 125)
	if len(light) > 0 {
		r.heat("One finger, very light touch", "median pressure", r.grid(light, touch, pct(0.5)), 80, 125)
	}
	var gNear [][]cell
	if len(near) > 0 {
		gNear = r.grid(near, touch, pct(0.9))
		r.heat("Near, not touching (finger on 1 mm cardboard)", "90th percentile: what a hovering finger can reach", gNear, 0, 110)
	}
	if len(two) > 0 {
		r.heat("Two fingers", "median pressure (126 = the pad's maximum)", r.grid(two, twoFingers, pct(0.5)), 100, 127)
	}
	if len(light) > 0 && len(near) > 0 {
		room := r.grid(light, touch, pct(0.1))
		for y := range room {
			for x := range room[y] {
				room[y][x] = cell{room[y][x].v - gNear[y][x].v, room[y][x].ok && gNear[y][x].ok}
			}
		}
		r.heat("Room between 'near' and 'light touch'", "lightest touches (10th percentile) minus near (90th). Blue or below 0 = the pad cannot tell them apart there", room, -15, 40)
	}

	// --- 2) pressure distributions ---
	r.out = append(r.out, "<h2>2. How often each pressure value occurs</h2>")
	r.lines("Pressure by situation", "percent of frames at each pressure value. Where curves overlap, pressure alone cannot decide.",
		[]series{{"near (cardboard)", "#888", pressureHist(near, touch)}, {"light touch", "#2a9d8f", pressureHist(light, touch)},
			{"one finger", "#2654a0", pressureHist(one, oneFinger)}, {"two fingers", "#d6601e", pressureHist(two, twoFingers)}},
		127, "pressure", 30, 560, 240, nil)

	// --- 3) what the model learned ---
	h := cal.Hmm
	r.out = append(r.out, "<h2>3. What the finger-count model learned</h2><p>Each bar is how strongly one clue speaks for <span style='color:#d6601e'>two fingers</span> (up) or <span style='color:#2654a0'>one finger</span> (down). The filter adds the three clues for every report from the pad and keeps a running total.</p>")
	r.bars("Clue 1: the pad's own finger count", "the pad is wrong about 10 % of the time, so this alone is weak", []string{"1", "2", "3+"}, h.Count, 420)
	var bandNames []string
	for _, b := range bands {
		if b < 999 {
			bandNames = append(bandNames, fmt.Sprintf("<%d", b))
		} else {
			bandNames = append(bandNames, "max")
		}
	}
	r.bars("Clue 2: pressure", "below each limit; the last bar is the pad's maximum", bandNames, h.Press, 520)
	r.bars("Clue 3: the second-finger position", "a real finger moves in small steps, a ghost jumps far", []string{"no news", "first seen", "small step", "far jump"}, h.Slot, 420)

	// --- 4) ghosts ---
	r.out = append(r.out, "<h2>4. Ghost fingers</h2>")
	var ghosts []float64 // how long each one lasted, ms
	tt := 0.0
	for _, nm := range []string{"one_normal", "one_strokes"} {
		if !rec.has(nm) {
			continue
		}
		fr := rec.load(nm)
		sum := 0.0
		for i := 1; i < len(fr); i++ {
			if fr[i].touch {
				sum += fr[i].t - fr[i-1].t
			}
		}
		tt += sum
		for _, run := range touchRuns(fr, twoFingers) {
			ghosts = append(ghosts, 1000*(fr[run[1]].t-fr[run[0]].t)+10)
		}
	}
	var bins [21]int
	for _, d := range ghosts {
		bins[int(math.Min(20, math.Floor(d/20)))]++
	}
	ghostPts := make([]point, len(bins))
	for i, v := range bins {
		ghostPts[i] = point{float64(i * 20), float64(v)}
	}
	r.lines("How long a ghost lasts", fmt.Sprintf("%d ghost fingers in %.0f s of one-finger use (%.1f per second); the last point is 400 ms and more", len(ghosts), tt, float64(len(ghosts))/math.Max(tt, 1e-9)),
		[]series{{"number of ghosts", "#a33", ghostPts}}, 400, "ms", 0, 560, 240, nil)

	// --- 5) the model at work ---
	var fr []frame
	if rec.has("one_then_two") {
		fr = rec.load("one_then_two")
	}
	if len(fr) > 0 && len(h.Count) == 3 && len(h.Slot) == 4 && len(h.Press) >= len(bands) {
		lp, st := math.Log(0.25), 1
		var belief []point
		var shades []shade
		since, last := -1.0, 0.0 // since: when the model last switched to "two fingers"; -1 = it says "one"
		for _, c := range clues(fr, bands, off) {
			p := 1 / (1 + math.Exp(-lp))
			p = p*0.995 + (1-p)*0.005
			lp = math.Max(-12, math.Min(12, math.Log(p/(1-p))+h.Count[c.count]+h.Press[c.band]+h.Slot[c.slot]))
			p = 1 / (1 + math.Exp(-lp))
			if st == 1 && p > 0.98 {
				st = 2
			} else if st == 2 && p < 0.05 {
				st = 1
			}
			belief = append(belief, point{c.t, p})
			if st == 2 && since < 0 {
				since = c.t
			}
			if st == 1 && since >= 0 {
				shades = append(shades, shade{since, c.t, "#d6601e"})
				since = -1
			}
			last = c.t
		}
		if since >= 0 {
			shades = append(shades, shade{since, last, "#d6601e"})
		}
		tm := fr[len(fr)-1].t
		var count []point
		for i := range fr {
			if fr[i].touch {
				count = append(count, point{fr[i].t, float64(fr[i].n) / 4})
			}
		}
		r.out = append(r.out, `<h2>5. The model at work</h2><p>Recording: one finger moves all the time, and a second finger comes and goes. Orange background = the filter says "two fingers".</p>`)
		r.lines("The pad's own count", "1, 2, 3 or 4 fingers as the pad reports it: it flickers", []series{{"pad count / 4", "#888", count}}, tm, "seconds", 1.05, 1100, 150, shades)
		r.lines("The model's belief in 'two fingers'", "0 = surely one finger, 1 = surely two", []series{{"probability", "#d6601e", belief}}, tm, "seconds", 1.05, 1100, 170, shades)
	}
	if rec.err != nil {
		return rec.err
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(out, []byte(strings.Join(r.out, "\n")), 0o644); err != nil {
		return err
	}
	return os.Chmod(out, 0o644) // everyone may read it, whatever the umask of root is
}
