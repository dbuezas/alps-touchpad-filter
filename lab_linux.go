// The lab: a page that shows what the pad sends and what the filter makes of it, while the filter runs
// ("tpfilter run2 --lab", then http://127.0.0.1:8765 on the laptop itself). A button saves the last seconds
// of touching as a recording, to look at a moment that went wrong.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"time"
)

const (
	LabAddr = "127.0.0.1:8765" // this machine only
	LabKeep = 9000             // packets kept for "save": the last minute and a half with a finger on the pad
	LabDir  = "/var/lib/tpfilter/raw"
)

type Lab struct {
	mu     sync.Mutex
	subs   map[chan []byte]bool
	ring   []TimedPacket
	motion MotionCal      // the numbers of the position filter in use: the page can change them, to feel what they do
	first  MotionCal      // as they were at the start
	Tune   chan MotionCal // changes from the page, for the running filter
}

func StartLab(motion MotionCal) *Lab {
	l := &Lab{subs: map[chan []byte]bool{}, motion: motion, first: motion, Tune: make(chan MotionCal, 4)}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(labPage(nil))
	})
	mux.HandleFunc("/events", l.events)
	mux.HandleFunc("/tune", l.tune)
	mux.HandleFunc("/save", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		path, n, err := l.save(r.URL.Query().Get("note"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		fmt.Fprintf(w, "%d packets saved to %s", n, path)
	})
	go func() {
		if err := http.ListenAndServe(LabAddr, mux); err != nil {
			log.Printf("lab page: %v", err)
		}
	}()
	log.Printf("lab page on http://%s", LabAddr)
	return l
}

func (l *Lab) events(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	ch := make(chan []byte, 512)
	l.mu.Lock()
	l.subs[ch] = true
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		delete(l.subs, ch)
		l.mu.Unlock()
	}()
	fl, _ := w.(http.Flusher)
	for {
		select {
		case <-r.Context().Done():
			return
		case b := <-ch:
			fmt.Fprintf(w, "data: %s\n\n", b)
		case <-time.After(5 * time.Second):
			fmt.Fprint(w, ": still here\n\n")
		}
		if fl != nil {
			fl.Flush()
		}
	}
}

// tune: GET gives the numbers of the position filter; POST with noise1, calm, agile or regime changes them (they
// count from the next touch), POST with reset=1 puts back the ones from the start.
func (l *Lab) tune(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r.Method == http.MethodPost {
		q := r.URL.Query()
		if q.Get("reset") != "" {
			l.motion = l.first
		}
		for name, v := range map[string]*float64{"noise1": &l.motion.Noise1, "calm": &l.motion.Calm, "agile": &l.motion.Agile, "regime": &l.motion.Regime} {
			if f, err := strconv.ParseFloat(q.Get(name), 64); err == nil && f > 0 {
				*v = f
			}
		}
		select {
		case l.Tune <- l.motion:
		default:
		}
	}
	json.NewEncoder(w).Encode(map[string]float64{"noise1": l.motion.Noise1, "calm": l.motion.Calm, "agile": l.motion.Agile, "regime": l.motion.Regime})
}

// Packet keeps a packet for "save". A nil Lab does nothing.
func (l *Lab) Packet(tp TimedPacket) {
	if l == nil {
		return
	}
	l.mu.Lock()
	// The pad sends nothing while it is not touched, so this is touch time: the time to write a note and to
	// go to the button does not push the moment out.
	l.ring = append(l.ring, tp)
	if len(l.ring) > LabKeep {
		l.ring = l.ring[len(l.ring)-LabKeep:]
	}
	l.mu.Unlock()
}

// Show sends one report to the pages that are open.
func (l *Lab) Show(r Report, look Look, out State) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.subs) == 0 {
		return
	}
	b, _ := json.Marshal(labShot{r, look, out})
	for ch := range l.subs {
		select {
		case ch <- b:
		default: // a page that does not read loses reports, the filter does not wait
		}
	}
}

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)

func (l *Lab) save(note string) (string, int, error) {
	l.mu.Lock()
	pk := append([]TimedPacket(nil), l.ring...)
	l.mu.Unlock()
	if len(pk) == 0 {
		return "", 0, fmt.Errorf("nothing to save: the pad sent nothing yet")
	}
	if err := os.MkdirAll(LabDir, 0o755); err != nil {
		return "", 0, err
	}
	slug := notSlug.ReplaceAllString(regexp.MustCompile(`[A-Z]`).ReplaceAllStringFunc(note, func(s string) string { return string(s[0] + 32) }), "_")
	if len(slug) > 40 {
		slug = slug[:40]
	}
	path := filepath.Join(LabDir, time.Now().Format("2006-01-02_15-04-05")+"_"+slug+".pk")
	f, err := os.Create(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	fmt.Fprintf(f, "# asked: %s\n# recorded: %s, saved from the lab page, tpfilter %s\n", regexp.MustCompile(`[\r\n]+`).ReplaceAllString(note, " "), time.Now().Format("2006-01-02 15:04"), version)
	for _, p := range pk {
		fmt.Fprintf(f, "%.6f %x\n", p.T-pk[0].T, p.P[:])
	}
	return path, len(pk), nil
}
