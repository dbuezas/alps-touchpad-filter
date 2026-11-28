// The screen of the calibration: a page in the desktop user's browser, served from here. The page asks for
// the state ten times per second and sends the keys back. No toolkit is needed, only a browser.
package main

import (
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

//go:embed calibrate_page.html
var calibratePage []byte

// uiCover is the live map of the pad: cells "0" = not visited yet, "1" = a little, "2" = enough. The
// finger position is 0..1 across the pad, or -1 when it is not on the pad.
type uiCover struct {
	GX    int     `json:"gx"`
	GY    int     `json:"gy"`
	Cells string  `json:"cells"`
	FX    float64 `json:"fx"`
	FY    float64 `json:"fy"`
}

// uiState is everything the page shows.
type uiState struct {
	Colour   string   `json:"colour"` // "" (dark), "green" or "red"
	Progress string   `json:"progress"`
	Big      string   `json:"big"`
	Small    string   `json:"small"`
	Cover    *uiCover `json:"cover,omitempty"`
	F11      bool     `json:"f11"`    // the browser did not start in full screen: tell the person how
	Closed   bool     `json:"closed"` // the calibration is over: the page closes
}

type calUI struct {
	URL  string
	keys chan string   // "go" and "redo", as the page reports them
	stop chan struct{} // closed when the person wants out: Esc, the window was closed, Ctrl-C

	mu       sync.Mutex
	st       uiState
	stopOnce sync.Once
	srv      *http.Server
}

// newCalUI starts the page's server. It listens on this computer only, and the address has a random part,
// so no other user and no web page can read the state or send keys.
func newCalUI() (*calUI, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	base := "/" + hex.EncodeToString(raw) + "/"
	u := &calUI{URL: "http://" + ln.Addr().String() + base, keys: make(chan string, 8), stop: make(chan struct{})}
	u.srv = &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, base) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		switch what := r.URL.Path[len(base):]; {
		case what == "" && r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write(calibratePage)
		case what == "state" && r.Method == http.MethodGet:
			u.mu.Lock()
			b, _ := json.Marshal(u.st)
			u.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.Write(b)
		case what == "key" && r.Method == http.MethodPost:
			b, _ := io.ReadAll(io.LimitReader(r.Body, 8))
			switch k := strings.TrimSpace(string(b)); k { // only these words are accepted
			case "quit":
				u.quit()
			case "go", "redo":
				select {
				case u.keys <- k:
				default: // nobody is waiting for that many keys
				}
			default:
				http.Error(w, "unknown key", http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	})}
	go u.srv.Serve(ln)
	return u, nil
}

// show puts a new screen on the page. F11 and Closed are kept: they do not belong to one screen.
func (u *calUI) show(st uiState) {
	u.mu.Lock()
	st.F11, st.Closed = u.st.F11, u.st.Closed
	u.st = st
	u.mu.Unlock()
}

func (u *calUI) setF11(on bool) {
	u.mu.Lock()
	u.st.F11 = on
	u.mu.Unlock()
}

// quit: the person wants out. From then on every wait ends at once.
func (u *calUI) quit() { u.stopOnce.Do(func() { close(u.stop) }) }

// waitKey waits for "go" or "redo" and returns it, or "quit". d < 0 waits without limit; else "" comes
// back when the time is over.
func (u *calUI) waitKey(d time.Duration) string {
	var limit <-chan time.Time
	if d >= 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		limit = t.C
	}
	select {
	case <-u.stop:
		return "quit"
	default:
	}
	select {
	case <-u.stop:
		return "quit"
	case k := <-u.keys:
		return k
	case <-limit:
		return ""
	}
}

// pause shows the current screen for a while and forgets the keys pressed meanwhile. False = the person
// wants out.
func (u *calUI) pause(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		select {
		case <-u.stop:
			return false
		case <-u.keys:
		case <-t.C:
			return true
		}
	}
}

// close tells the page that it is over, gives it a moment to see that, and stops the server.
func (u *calUI) close() {
	u.mu.Lock()
	u.st.Closed = true
	u.mu.Unlock()
	time.Sleep(500 * time.Millisecond)
	u.srv.Close()
}
