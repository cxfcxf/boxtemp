package main

import (
	"context"
	"fmt"
	"math"
	"os/exec"
	"strings"
	"time"
)

// setter puts a set of PWM outputs at a duty.
type setter func(pwms []int, duty int) error

func ipmiSetter(cfg Config) setter {
	if cfg.WatchOnly {
		return func([]int, int) error { return nil }
	}
	return func(pwms []int, duty int) error {
		var failed error
		for _, p := range pwms {
			args := append([]string{"raw"}, cfg.FanCommand...)
			args = append(args, fmt.Sprintf("0x%02x", p), "0x01", fmt.Sprintf("0x%02x", duty))
			if _, err := run(10*time.Second, "ipmitool", args...); err != nil {
				failed = err // still try the other fans
			}
		}
		return failed
	}
}

func run(limit time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	return string(out), nil
}

// zone is a group of fans that speeds up at once and slows down gently.
type zone struct {
	cfg      Config
	pwms     []int
	set      setter
	current  int
	known    bool // false until a duty was really set
	lowerFor int
}

func (z *zone) update(target float64) (int, error) {
	next := target
	if z.known && target < float64(z.current) {
		z.lowerFor++
		next = float64(z.current)
		if z.lowerFor >= z.cfg.DownHold {
			next = math.Max(target, float64(z.current-z.cfg.DownStep))
		}
	} else {
		z.lowerFor = 0
	}
	min := float64(z.cfg.MinDuty)
	if z.known && math.Abs(next-float64(z.current)) < 2 && !(next == min && float64(z.current) != min) {
		return z.current, nil // too small a change to hear or to help
	}
	duty := int(math.RoundToEven(math.Max(min, math.Min(float64(z.cfg.MaxDuty), next))))
	if err := z.set(z.pwms, duty); err != nil {
		z.known = false // unknown state: set it again next time
		return duty, err
	}
	z.current, z.known = duty, true
	return duty, nil
}

// Fan states.
const (
	stateOK       = "ok"
	stateFailsafe = "failsafe"
)

// decision is what the curves ask for, before the gentle slow-down.
type decision struct {
	target, cpuTarget float64
	driver            string // curve key, "floor", or "" when nothing can be read
	state             string
}

// curveOrder breaks ties, so the shown driver does not jump around.
var curveOrder = []string{"inlet", "cpu", "gpu", "dimm"}

func decide(cfg Config, temps map[string]float64, fails int) decision {
	safe := float64(cfg.FailsafePct)
	if fails >= 3 || len(temps) == 0 {
		return decision{safe, safe, "", stateFailsafe}
	}
	d := decision{target: -1, cpuTarget: safe, state: stateOK}
	for _, k := range curveOrder {
		t, ok := temps[k]
		if !ok {
			continue
		}
		if want := cfg.Curves[k].At(t); want > d.target {
			d.target, d.driver = want, k
		}
	}
	if math.Round(d.target) <= float64(cfg.MinDuty) {
		d.driver = "floor"
	}
	if t, ok := temps["cpu"]; ok {
		d.cpuTarget = cfg.CPUFanCurve.At(t)
	}
	return d
}

// controller turns readings into fan speeds, one step per call.
type controller struct {
	cfg       Config
	case_, cp *zone
	fails     int
}

func newController(cfg Config, set setter) *controller {
	return &controller{cfg: cfg,
		case_: &zone{cfg: cfg, pwms: cfg.CasePWMs, set: set},
		cp:    &zone{cfg: cfg, pwms: cfg.CPUPWMs, set: set}}
}

func (c *controller) step(temps map[string]float64) FanState {
	if len(temps) >= 3 {
		c.fails = 0
	} else {
		c.fails++
	}
	d := decide(c.cfg, temps, c.fails)
	duty, err1 := c.case_.update(d.target)
	cpu, err2 := c.cp.update(d.cpuTarget)
	f := FanState{State: d.state, WatchOnly: c.cfg.WatchOnly, Driver: d.driver, Temps: temps, Time: time.Now(),
		Duty: duty, Target: int(math.RoundToEven(d.target)), CPUDuty: cpu, MinDuty: c.cfg.MinDuty}
	for _, err := range []error{err1, err2} {
		if err != nil {
			f.SetError = strings.TrimSpace(err.Error())
		}
	}
	return f
}
