package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
)

// Point is one step of a fan curve: at Temp °C the fans run at Duty percent.
type Point struct {
	Temp float64 `json:"temp"`
	Duty float64 `json:"duty"`
}

type Curve []Point

// FanInfo describes the fans behind one connector.
type FanInfo struct {
	Name  string `json:"name,omitempty"`  // like "Top fan"
	Place string `json:"place,omitempty"` // front, top, top-rear or rear
	Count int    `json:"count,omitempty"` // fans that share the connector
	Out   bool   `json:"out,omitempty"`   // blows air out of the case
}

// At is linear between the points and flat outside them.
func (c Curve) At(t float64) float64 {
	if t <= c[0].Temp {
		return c[0].Duty
	}
	for i := 1; i < len(c); i++ {
		a, b := c[i-1], c[i]
		if t <= b.Temp {
			return a.Duty + (b.Duty-a.Duty)*(t-a.Temp)/(b.Temp-a.Temp)
		}
	}
	return c[len(c)-1].Duty
}

// Config holds everything that depends on the machine. The defaults fit a Tyan S8030.
type Config struct {
	Listen    string `json:"listen"`     // address of the read-only status page
	WatchOnly bool   `json:"watch_only"` // read and decide, but never touch the fans

	IntervalSec int `json:"interval_sec"` // pause between two decisions
	MinDuty     int `json:"min_duty"`
	MaxDuty     int `json:"max_duty"`
	DownStep    int `json:"down_step"`     // most percent to drop per decision
	DownHold    int `json:"down_hold"`     // decisions a lower target must last before the fans slow down
	FailsafePct int `json:"failsafe_duty"` // sensors stopped answering
	ExitPct     int `json:"exit_duty"`     // the service stopped

	// Curves for the case fans; the highest result wins. Keys: inlet, cpu, gpu, dimm.
	Curves map[string]Curve `json:"curves"`
	// CPUFanCurve drives the CPU cooler, from the CPU temperature alone.
	CPUFanCurve Curve `json:"cpu_fan_curve"`

	InletSensor string   `json:"inlet_sensor"`
	CPUSensor   string   `json:"cpu_sensor"` // used when k10temp/coretemp is missing
	DIMMPrefix  string   `json:"dimm_prefix"`
	CaseFans    []string `json:"case_fans"`
	CPUFan      string   `json:"cpu_fan"`
	// FanInfo says where the fans are, for the web page. It is optional.
	FanInfo map[string]FanInfo `json:"fan_info,omitempty"`

	// The raw command is: ipmitool raw FanCommand... PWM 0x01 DUTY
	FanCommand []string `json:"fan_command"`
	CasePWMs   []int    `json:"case_pwms"`
	CPUPWMs    []int    `json:"cpu_pwms"`
}

func defaultConfig() Config {
	return Config{
		Listen:      "127.0.0.1:9177",
		IntervalSec: 5, MinDuty: 30, MaxDuty: 100, DownStep: 3, DownHold: 4, FailsafePct: 80, ExitPct: 60,
		Curves: map[string]Curve{
			"dimm":  {{60, 30}, {68, 45}, {75, 65}, {82, 100}},           // DDR4 RDIMM, rated 85 °C
			"cpu":   {{65, 30}, {75, 50}, {82, 70}, {88, 100}},           // EPYC 7443, critical at 95 °C
			"gpu":   {{60, 30}, {70, 45}, {78, 70}, {84, 100}},           // cards have their own fans
			"inlet": {{46, 30}, {50, 40}, {54, 55}, {58, 80}, {62, 100}}, // air at the board, gentle on purpose
		},
		CPUFanCurve: Curve{{65, 30}, {72, 45}, {78, 65}, {85, 100}},
		InletSensor: "MB_Air_Inlet", CPUSensor: "CPU_Tctl_Value", DIMMPrefix: "P0_UMC",
		CaseFans: []string{"SYS_FAN_1", "SYS_FAN_3", "SYS_FAN_4"}, CPUFan: "CPU_FAN",
		FanCommand: []string{"0x2e", "0x44", "0xfd", "0x19", "0x00"},
		CasePWMs:   []int{2, 3, 4, 5}, CPUPWMs: []int{0},
	}
}

// loadConfig lays the file over the defaults. A missing file is fine, a wrong one is not.
func loadConfig(path string) (Config, error) {
	c := defaultConfig()
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	def := c.Curves
	c.Curves = nil
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return defaultConfig(), fmt.Errorf("%s: %w", path, err)
	}
	for k, v := range c.Curves {
		if _, ok := def[k]; !ok {
			return defaultConfig(), fmt.Errorf("%s: unknown curve %q", path, k)
		}
		def[k] = v
	}
	c.Curves = def
	if err := c.check(); err != nil {
		return defaultConfig(), fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

func (c Config) check() error {
	if c.IntervalSec < 1 || c.IntervalSec > 30 {
		return errors.New("interval_sec must be 1 to 30")
	}
	if c.MinDuty < 20 || c.MaxDuty > 100 || c.MinDuty >= c.MaxDuty {
		return errors.New("need 20 <= min_duty < max_duty <= 100")
	}
	if c.DownStep < 1 || c.DownHold < 0 {
		return errors.New("down_step must be at least 1 and down_hold at least 0")
	}
	for name, d := range map[string]int{"failsafe_duty": c.FailsafePct, "exit_duty": c.ExitPct} {
		if d < 40 || d > 100 {
			return fmt.Errorf("%s must be 40 to 100", name)
		}
	}
	for k, f := range c.FanInfo {
		if !slices.Contains(c.CaseFans, k) {
			return fmt.Errorf("fan_info: %q is not in case_fans", k)
		}
		if !slices.Contains([]string{"", "front", "top", "top-rear", "rear"}, f.Place) {
			return fmt.Errorf("fan_info %s: place must be front, top, top-rear or rear", k)
		}
		if f.Count < 0 || f.Count > 6 {
			return fmt.Errorf("fan_info %s: count must be 1 to 6", k)
		}
	}
	if len(c.FanCommand) == 0 || len(c.CasePWMs) == 0 {
		return errors.New("fan_command and case_pwms must not be empty")
	}
	for _, p := range append(append([]int{}, c.CasePWMs...), c.CPUPWMs...) {
		if p < 0 || p > 255 {
			return errors.New("PWM numbers must be 0 to 255")
		}
	}
	all := map[string]Curve{"cpu_fan": c.CPUFanCurve}
	for k, v := range c.Curves {
		all[k] = v
	}
	for name, cv := range all {
		if len(cv) < 2 {
			return fmt.Errorf("curve %s needs at least 2 points", name)
		}
		for i, p := range cv {
			if p.Duty < 0 || p.Duty > 100 {
				return fmt.Errorf("curve %s: duty must be 0 to 100", name)
			}
			if i > 0 && (p.Temp <= cv[i-1].Temp || p.Duty < cv[i-1].Duty) {
				return fmt.Errorf("curve %s must rise", name)
			}
		}
	}
	return nil
}
