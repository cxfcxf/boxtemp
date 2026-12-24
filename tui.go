package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"
)

var client = &http.Client{Timeout: 4 * time.Second}

func stateURL(addr string) string {
	if !strings.Contains(addr, "://") {
		addr = "http://" + addr
	}
	return strings.TrimRight(addr, "/") + "/state"
}

func fetch(addr string) (State, error) {
	var st State
	resp, err := client.Get(stateURL(addr))
	if err != nil {
		return st, errors.New("no answer from boxtemp at " + addr)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return st, fmt.Errorf("%s answered %s", addr, resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&st); err != nil {
		return st, errors.New(addr + " is not a boxtemp service")
	}
	clean(&st)
	return st, nil
}

// clean keeps names from the network from sending control codes to the terminal.
func clean(st *State) {
	fix := func(s string) string {
		return cut(strings.Map(func(r rune) rune {
			if r < ' ' || r >= 0x7f && r < 0xa0 {
				return '?'
			}
			return r
		}, s), 80)
	}
	for _, p := range []*string{&st.Version, &st.Host, &st.Inlet, &st.CPUFan, &st.System.CPUName, &st.System.Link} {
		*p = fix(*p)
	}
	for i := range st.GPUs {
		st.GPUs[i].Name, st.GPUs[i].PState = fix(st.GPUs[i].Name), fix(st.GPUs[i].PState)
	}
	for i := range st.DIMMs {
		st.DIMMs[i].Slot = fix(st.DIMMs[i].Slot)
	}
	for i := range st.System.CCDs {
		st.System.CCDs[i].Name = fix(st.System.CCDs[i].Name)
	}
	for i := range st.Alarms {
		st.Alarms[i] = fix(st.Alarms[i])
	}
	for i := range st.CaseFans {
		st.CaseFans[i] = fix(st.CaseFans[i])
	}
	info := map[string]FanInfo{}
	for k, f := range st.FanInfo {
		f.Name = fix(f.Name)
		info[fix(k)] = f
	}
	st.FanInfo = info
}

func raisePeaks(peaks map[string]float64, st State) {
	up := func(k string, v *float64) {
		if old, ok := peaks[k]; v != nil && (!ok || *v > old) {
			peaks[k] = *v
		}
	}
	up("cpu", st.System.CPUTemp)
	for i, g := range st.GPUs {
		up(fmt.Sprint("gpu", i), g.Temp)
	}
	for _, d := range st.DIMMs {
		up("dimm"+d.Slot, &d.Temp)
	}
}

var colours = map[string]string{
	muted: "38;5;248", bright: "1;38;5;255", mint: "38;5;115", gold: "1;38;5;221", red: "1;38;5;203",
	cyan: "38;5;81", blue: "38;5;111", head: "1;38;5;117", rule: "38;5;240", banner: "1;38;5;16;48;5;81",
}

// painter sends only the lines that changed, so moving fans cost little over a slow connection.
type painter struct {
	w, h int
	last []string
}

func (p *painter) paint(rows []row, w, h int) string {
	var b strings.Builder
	if w != p.w || h != p.h || len(rows) != len(p.last) {
		b.WriteString("\x1b[2J")
		p.w, p.h, p.last = w, h, make([]string, len(rows))
	}
	for i, r := range rows {
		if s := line(r); s != p.last[i] {
			fmt.Fprintf(&b, "\x1b[%d;1H%s\x1b[K", i+1, s)
			p.last[i] = s
		}
	}
	return b.String()
}

// line adds the colours. A span has the name of a colour or a terminal code of its own.
func line(r row) string {
	var b strings.Builder
	for _, x := range r {
		c, ok := colours[x.c]
		if !ok {
			c = x.c
		}
		if c != "" {
			b.WriteString("\x1b[" + c + "m" + x.s + "\x1b[0m")
		} else {
			b.WriteString(x.s)
		}
	}
	return b.String()
}

func watch(addr string) error {
	fd := int(os.Stdin.Fd())
	old, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	fmt.Print("\x1b[?1049h\x1b[?25l")
	defer func() {
		fmt.Print("\x1b[?25h\x1b[?1049l")
		term.Restore(fd, old)
	}()

	type answer struct {
		st  State
		err error
	}
	answers := make(chan answer)
	go func() {
		for {
			st, err := fetch(addr)
			answers <- answer{st, err}
			time.Sleep(2 * time.Second)
		}
	}()
	keys := make(chan byte)
	go func() {
		buf := make([]byte, 64)
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil {
				close(keys)
				return
			}
			for _, k := range buf[:n] {
				keys <- k
			}
		}
	}()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGWINCH, syscall.SIGTERM, syscall.SIGHUP)

	v := view{peaks: map[string]float64{}, drawn: true, turn: map[string]float64{}}
	var latest State
	var p painter
	const frame = 100 * time.Millisecond
	frames := time.NewTicker(frame)
	defer frames.Stop()
	for {
		if w, h, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
			fmt.Print(p.paint(v.render(w-1, h), w, h))
		}
		moving := frames.C
		if !v.drawn || v.paused || v.lost != "" {
			moving = nil
		}
		select {
		case <-moving:
			v.spin(frame.Seconds())
		case a := <-answers:
			if a.err != nil {
				v.lost = a.err.Error()
				break
			}
			v.lost, latest = "", a.st
			if !v.paused {
				v.State = latest
				raisePeaks(v.peaks, latest)
			}
		case k, ok := <-keys:
			switch {
			case !ok || k == 'q' || k == 'Q' || k == 3:
				return nil
			case k == 'b' || k == 'B':
				v.drawn = !v.drawn
			case k == ' ':
				v.paused = !v.paused
				if !v.paused {
					v.State = latest
				}
			case k == 'r' || k == 'R':
				v.peaks = map[string]float64{}
				raisePeaks(v.peaks, latest)
			}
		case s := <-sig:
			if s != syscall.SIGWINCH {
				return nil
			}
		}
	}
}
