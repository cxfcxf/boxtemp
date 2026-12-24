package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

// page is the web page. It draws what /state says and loads nothing else.
//
//go:embed page.html
var page string

type server struct {
	cfg Config

	mu       sync.Mutex
	st       State
	lastView time.Time

	fanMu   sync.Mutex // held while the fans are being set
	stopped bool
}

func (s *server) setFans(set setter) setter {
	return func(pwms []int, duty int) error {
		s.fanMu.Lock()
		defer s.fanMu.Unlock()
		if s.stopped {
			return errors.New("stopping")
		}
		return set(pwms, duty)
	}
}

// control is the loop that matters: read, decide, set, repeat.
func (s *server) control(ctx context.Context) {
	c := newController(s.cfg, s.setFans(ipmiSetter(s.cfg)))
	last := ""
	for first := true; ; first = false {
		f := s.cycle(c)
		if now := fmt.Sprint(f.State, " ", f.SetError); now != last {
			log.Printf("state %s, case fans %d%%, driver %s %s", f.State, f.Duty, f.Driver, f.SetError)
			last = now
		}
		if first {
			notify("READY=1")
		}
		notify("WATCHDOG=1")
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(s.cfg.IntervalSec) * time.Second):
		}
	}
}

func (s *server) cycle(c *controller) FanState {
	bmc, bmcErr := readBMC()
	gpus, gpuErr := readGPUs()
	cpu, _ := cpuTemp()
	temps := gather(s.cfg, bmc, gpus, cpu)
	f := c.step(temps)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.st.Fan = &f
	s.st.History.Duty = push(s.st.History.Duty, ptr(float64(f.Duty)))
	s.st.History.DutyTime = push(s.st.History.DutyTime, ptr(unixNow()))
	if bmcErr == nil {
		s.st.BMC, s.st.Alarms, s.st.BMCTime = bmc.values, bmc.alarms, time.Now()
		s.st.DIMMs = bmc.dimms(s.cfg.DIMMPrefix)
	}
	if gpuErr == nil {
		s.st.GPUs, s.st.GPUTime = gpus, time.Now()
	}
	return f
}

// gather picks the temperatures that may raise the fans. A reading that is missing is left out.
func gather(cfg Config, bmc bmcReading, gpus []GPU, cpu *float64) map[string]float64 {
	t := map[string]float64{}
	if v, ok := bmc.values[cfg.InletSensor]; ok {
		t["inlet"] = v
	}
	for _, d := range bmc.dimms(cfg.DIMMPrefix) {
		if old, ok := t["dimm"]; !ok || d.Temp > old {
			t["dimm"] = d.Temp
		}
	}
	if v, ok := bmc.values[cfg.CPUSensor]; ok {
		t["cpu"] = v
	}
	if cpu != nil {
		t["cpu"] = *cpu
	}
	for _, g := range gpus {
		if old, ok := t["gpu"]; g.Temp != nil && (!ok || *g.Temp > old) {
			t["gpu"] = *g.Temp
		}
	}
	return t
}

// sample refreshes what only the screen needs. The cards are polled faster while somebody is looking.
func (s *server) sample(ctx context.Context) {
	h := newHostSampler()
	for {
		sys := h.read()
		s.mu.Lock()
		watched := time.Since(s.lastView) < 10*time.Second
		s.mu.Unlock()
		var gpus []GPU
		if watched {
			gpus, _ = readGPUs()
		}
		s.mu.Lock()
		s.st.System = sys
		if gpus != nil {
			s.st.GPUs, s.st.GPUTime = gpus, time.Now()
		}
		hi := &s.st.History
		hi.Time = push(hi.Time, ptr(unixNow()))
		hi.CPUWatts, hi.CPUTemp = push(hi.CPUWatts, sys.CPUWatts), push(hi.CPUTemp, sys.CPUTemp)
		for i, g := range s.st.GPUs {
			if i == len(hi.GPUWatts) {
				hi.GPUWatts, hi.GPUTemp = append(hi.GPUWatts, nil), append(hi.GPUTemp, nil)
			}
			hi.GPUWatts[i], hi.GPUTemp[i] = push(hi.GPUWatts[i], g.Watts), push(hi.GPUTemp[i], g.Temp)
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func (s *server) json(view bool) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if view {
		s.lastView = time.Now()
	}
	s.st.Now = time.Now()
	return json.Marshal(s.st)
}

// handler only ever reads. There is no request that changes a fan.
func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /state", func(w http.ResponseWriter, _ *http.Request) {
		b, err := s.json(true)
		if err != nil {
			http.Error(w, "state unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(b)
	})
	text := func(w http.ResponseWriter, _ *http.Request) {
		b, err := s.json(false)
		var st State
		if err != nil || json.Unmarshal(b, &st) != nil {
			http.Error(w, "state unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, plain(st, 106, 35))
	}
	mux.HandleFunc("GET /text", text)
	// Browsers get the web page, curl gets the text screen.
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Vary", "Accept")
		if !strings.Contains(r.Header.Get("Accept"), "text/html") {
			text(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-cache")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		io.WriteString(w, page)
	})
	return mux
}

func serve(cfg Config) error {
	host, _, _ := strings.Cut(hostname(), ".")
	s := &server{cfg: cfg, st: State{Version: version, Host: host, Curves: cfg.Curves,
		Inlet: cfg.InletSensor, CaseFans: cfg.CaseFans, CPUFan: cfg.CPUFan, FanInfo: cfg.FanInfo}}
	if !cfg.WatchOnly && os.Geteuid() != 0 {
		return errors.New("controlling the fans needs root")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer cancel()

	// The fans come first: a taken port must not stop the control loop.
	go s.control(ctx)
	go s.sample(ctx)
	srv := &http.Server{Addr: cfg.Listen, Handler: s.handler(), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}
	go func() {
		for ctx.Err() == nil {
			err := srv.ListenAndServe()
			if ctx.Err() == nil {
				log.Printf("status page: %v, trying again", err)
				time.Sleep(5 * time.Second)
			}
		}
	}()
	log.Printf("boxtemp %s, status on %s, watch only: %v", version, cfg.Listen, cfg.WatchOnly)
	<-ctx.Done()
	notify("STOPPING=1")
	srv.Close()
	s.fanMu.Lock()
	s.stopped = true
	s.fanMu.Unlock()
	return exitFans(cfg)
}

// exitFans leaves the fans at a safe speed. systemd runs it too, in case the service crashed.
func exitFans(cfg Config) error {
	return ipmiSetter(cfg)(append(append([]int{}, cfg.CasePWMs...), cfg.CPUPWMs...), cfg.ExitPct)
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil {
		return "box"
	}
	return h
}

// notify talks to systemd: ready, and still alive.
func notify(msg string) {
	addr := os.Getenv("NOTIFY_SOCKET")
	if addr == "" {
		return
	}
	c, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: addr, Net: "unixgram"})
	if err != nil {
		return
	}
	defer c.Close()
	c.Write([]byte(msg))
}

func unixNow() float64 { return float64(time.Now().UnixMilli()) / 1000 }

func ptr[T any](v T) *T { return &v }
