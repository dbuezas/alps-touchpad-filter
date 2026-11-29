// Recordings of the pad's packets: text files in recordings/, one packet per line ("seconds 12-hex-digits"),
// with what was asked and what is true about it in the header ("# truth: fingers=2 taps=20").
package main

import (
	"bufio"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
)

type TimedPacket struct {
	T float64
	P Packet
}

type Recording struct {
	Name    string
	Truth   map[string]int // fingers, taps, touches: only what is known for sure
	Packets []TimedPacket
}

func ReadRecording(path string) (*Recording, error) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	base := path[strings.LastIndexByte(path, '/')+1:]
	rec := &Recording{Name: strings.TrimSuffix(base, ".pk"), Truth: map[string]int{}}
	sc := bufio.NewScanner(fh)
	for sc.Scan() {
		line := sc.Text()
		if rest, ok := strings.CutPrefix(line, "# truth:"); ok {
			for _, kv := range strings.Fields(rest) {
				if k, v, ok := strings.Cut(kv, "="); ok {
					if n, err := strconv.Atoi(v); err == nil {
						rec.Truth[k] = n
					}
				}
			}
		}
		if line == "" || line[0] == '#' {
			continue
		}
		ts, hx, ok := strings.Cut(line, " ")
		t, e1 := strconv.ParseFloat(ts, 64)
		b, e2 := hex.DecodeString(hx)
		if !ok || e1 != nil || e2 != nil || len(b) != 6 {
			return nil, fmt.Errorf("%s: bad line %q", path, line)
		}
		rec.Packets = append(rec.Packets, TimedPacket{t, Packet(b)})
	}
	return rec, sc.Err()
}

// Reports joins the packets of a recording into reports.
func (rec *Recording) Reports() []Report {
	var a Assembler
	var out []Report
	for _, tp := range rec.Packets {
		if since, ok := a.Waiting(); ok && tp.T-since > PictureWait {
			out = a.Flush(out)
		}
		out = append(out, a.Add(tp.T, tp.P)...)
	}
	return a.Flush(out)
}
