package main

import (
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func number(s string) *float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || v != v || v > 1e12 || v < -1e12 {
		return nil
	}
	return &v
}

type bmcReading struct {
	values map[string]float64 // degrees and RPM
	temps  map[string]bool
	alarms []string
}

// parseSDR reads `ipmitool sdr`. A sensor past its limit (nc, cr, nr) still counts: that is when it matters most.
func parseSDR(out string) bmcReading {
	r := bmcReading{values: map[string]float64{}, temps: map[string]bool{}}
	for _, line := range strings.Split(out, "\n") {
		p := strings.Split(line, "|")
		if len(p) < 3 {
			continue
		}
		name, val, status := strings.TrimSpace(p[0]), strings.TrimSpace(p[1]), strings.TrimSpace(p[2])
		deg := strings.Contains(val, "degrees")
		if status == "ns" || !deg && !strings.Contains(val, "RPM") {
			continue
		}
		v := number(strings.Fields(val)[0])
		if v == nil {
			continue
		}
		r.values[name], r.temps[name] = *v, deg
		if status != "ok" {
			r.alarms = append(r.alarms, name)
		}
	}
	return r
}

func readBMC() (bmcReading, error) {
	out, err := run(20*time.Second, "ipmitool", "sdr")
	if err != nil {
		return bmcReading{}, err
	}
	r := parseSDR(out)
	if len(r.values) == 0 {
		return r, errors.New("ipmitool: no sensor answered")
	}
	return r, nil
}

func (r bmcReading) dimms(prefix string) []DIMM {
	var d []DIMM
	for k, v := range r.values {
		if r.temps[k] && prefix != "" && strings.HasPrefix(k, prefix) {
			slot := k[strings.LastIndex(k, "_")+1:]
			d = append(d, DIMM{slot, v})
		}
	}
	sort.Slice(d, func(i, j int) bool { return d[i].Slot < d[j].Slot })
	return d
}

const gpuFields = "name,pstate,temperature.gpu,power.draw,power.limit,utilization.gpu,memory.used,memory.total,fan.speed,clocks.sm,clocks.mem,pcie.link.gen.current,pcie.link.width.current,utilization.memory"

func parseGPUs(out string) []GPU {
	r := csv.NewReader(strings.NewReader(out))
	r.TrimLeadingSpace = true
	r.FieldsPerRecord = -1
	rows, _ := r.ReadAll()
	var gpus []GPU
	for _, f := range rows {
		if len(f) != 14 {
			continue
		}
		g := GPU{Name: strings.NewReplacer("NVIDIA ", "", "GeForce ", "").Replace(f[0]), PState: f[1]}
		for i, p := range []**float64{&g.Temp, &g.Watts, &g.Limit, &g.Use, &g.MemUsed, &g.MemTotal, &g.Fan, &g.ClockSM, &g.ClockMem, &g.Gen, &g.Lanes, &g.MemUse} {
			*p = number(f[i+2])
		}
		gpus = append(gpus, g)
	}
	return gpus
}

func readGPUs() ([]GPU, error) {
	out, err := run(8*time.Second, "nvidia-smi", "--query-gpu="+gpuFields, "--format=csv,noheader,nounits")
	if err != nil {
		return nil, err
	}
	g := parseGPUs(out)
	if len(g) == 0 {
		return nil, errors.New("nvidia-smi: no card answered")
	}
	return g, nil
}

func readFile(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// hwmon returns the labelled temperatures of every sensor chip with this driver name.
func hwmon(kind string) map[string]float64 {
	out := map[string]float64{}
	dirs, _ := filepath.Glob("/sys/class/hwmon/hwmon*")
	for _, d := range dirs {
		if readFile(d+"/name") != kind {
			continue
		}
		files, _ := filepath.Glob(d + "/temp*_input")
		for _, f := range files {
			label := readFile(strings.TrimSuffix(f, "_input") + "_label")
			if label == "" {
				label = filepath.Base(f)
			}
			if v := number(readFile(f)); v != nil {
				if old, ok := out[label]; !ok || *v/1000 > old { // the hottest, if several chips share a label
					out[label] = *v / 1000
				}
			}
		}
	}
	return out
}

// cpuTemp is fresher than the BMC's copy.
func cpuTemp() (*float64, []CCD) {
	if m := hwmon("k10temp"); len(m) > 0 {
		var ccds []CCD
		for i := 1; i <= 16; i++ {
			if v, ok := m[fmt.Sprintf("Tccd%d", i)]; ok {
				ccds = append(ccds, CCD{strconv.Itoa(i), v})
			}
		}
		for _, k := range []string{"Tctl", "Tdie", "temp1_input"} {
			if v, ok := m[k]; ok {
				return &v, ccds
			}
		}
	}
	for k, v := range hwmon("coretemp") {
		if strings.HasPrefix(k, "Package") {
			return &v, nil
		}
	}
	return nil, nil
}

const raplDir = "/sys/class/powercap/intel-rapl:0"

// hostSampler keeps the counters that need a previous value.
type hostSampler struct {
	name         string
	cores        int
	cpu          [][2]uint64
	energy, wrap float64
	energyAt     time.Time
	link         string
	rx, tx       float64
	netAt        time.Time
}

func newHostSampler() *hostSampler {
	h := &hostSampler{}
	cores := map[string]bool{}
	pkg := ""
	for _, l := range strings.Split(readFile("/proc/cpuinfo"), "\n") {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "model name":
			h.name = shortCPU(v)
		case "physical id":
			pkg = v
		case "core id":
			cores[pkg+"/"+v] = true
		}
	}
	h.cores = len(cores)
	return h
}

func shortCPU(s string) string {
	s = strings.NewReplacer("(R)", "", "(TM)", "").Replace(s)
	s = strings.NewReplacer("AMD ", "", "Intel ", "", " Processor", "", " CPU", "").Replace(s)
	var keep []string
	for _, w := range strings.Fields(s) {
		if strings.HasSuffix(w, "-Core") || w == "@" {
			break
		}
		keep = append(keep, w)
	}
	return strings.Join(keep, " ")
}

func (h *hostSampler) read() System {
	s := System{CPUName: h.name, Cores: h.cores}
	now := time.Now()
	if f := strings.Fields(readFile("/proc/uptime")); len(f) > 0 {
		if v := number(f[0]); v != nil {
			s.Uptime = *v
		}
	}
	for i, f := range strings.Fields(readFile("/proc/loadavg")) {
		if v := number(f); i < 3 && v != nil {
			s.Load[i] = *v
		}
	}
	h.readCPU(&s)
	s.CPUTemp, s.CCDs = cpuTemp()
	h.readEnergy(&s, now)
	nv := hwmon("nvme")
	for _, k := range []string{"Composite", "Sensor 1", "Sensor 2"} {
		if v, ok := nv[k]; ok {
			s.NVMe = append(s.NVMe, v)
		}
	}
	mem := map[string]float64{}
	for _, l := range strings.Split(readFile("/proc/meminfo"), "\n") {
		if f := strings.Fields(l); len(f) > 1 {
			if v := number(f[1]); v != nil {
				mem[strings.TrimSuffix(f[0], ":")] = *v / 1048576
			}
		}
	}
	s.RAMTotal, s.RAMUsed = mem["MemTotal"], mem["MemTotal"]-mem["MemAvailable"]
	s.SwapTotal, s.SwapUsed = mem["SwapTotal"], mem["SwapTotal"]-mem["SwapFree"]
	var fs syscall.Statfs_t
	if syscall.Statfs("/", &fs) == nil {
		gib := float64(fs.Bsize) / (1 << 30)
		s.DiskTotal, s.DiskFree = float64(fs.Blocks)*gib, float64(fs.Bavail)*gib
		s.DiskUsed = float64(fs.Blocks-fs.Bfree) * gib
	}
	h.readNet(&s, now)
	return s
}

func (h *hostSampler) readCPU(s *System) {
	var cur [][2]uint64
	for _, l := range strings.Split(readFile("/proc/stat"), "\n") {
		if !strings.HasPrefix(l, "cpu") {
			break
		}
		f := strings.Fields(l)
		var total, idle uint64
		for i := 1; i < len(f) && i <= 8; i++ {
			v, _ := strconv.ParseUint(f[i], 10, 64)
			total += v
			if i == 4 || i == 5 {
				idle += v
			}
		}
		cur = append(cur, [2]uint64{total, idle})
	}
	s.Threads = max(0, len(cur)-1)
	if len(cur) > 1 && len(cur) == len(h.cpu) {
		for i := range cur {
			use := 0.0
			if dt := float64(cur[i][0]) - float64(h.cpu[i][0]); dt > 0 {
				use = min(100, max(0, 100*(1-(float64(cur[i][1])-float64(h.cpu[i][1]))/dt)))
			}
			if i == 0 {
				s.Busy = &use
			} else {
				s.PerThread = append(s.PerThread, use)
			}
		}
	}
	h.cpu = cur
}

func (h *hostSampler) readEnergy(s *System, now time.Time) {
	e := number(readFile(raplDir + "/energy_uj"))
	if e == nil {
		return
	}
	if h.wrap == 0 {
		if v := number(readFile(raplDir + "/max_energy_range_uj")); v != nil {
			h.wrap = *v
		}
	}
	if dt := now.Sub(h.energyAt).Seconds(); !h.energyAt.IsZero() && dt > 0.2 && dt < 60 {
		d := *e - h.energy
		if d < 0 {
			d += h.wrap
		}
		if w := d / 1e6 / dt; w >= 0 && w < 1000 {
			s.CPUWatts = &w
		}
	}
	h.energy, h.energyAt = *e, now
}

func (h *hostSampler) readNet(s *System, now time.Time) {
	lines := strings.Split(readFile("/proc/net/dev"), "\n")
	for _, l := range lines {
		k, v, ok := strings.Cut(strings.TrimSpace(l), ":")
		if !ok || !strings.HasPrefix(k, "e") || readFile("/sys/class/net/"+k+"/operstate") != "up" {
			continue
		}
		f := strings.Fields(v)
		if len(f) < 9 {
			continue
		}
		rx, tx := number(f[0]), number(f[8])
		if rx == nil || tx == nil {
			continue
		}
		if dt := now.Sub(h.netAt).Seconds(); h.link == k && dt > 0 {
			s.Rx, s.Tx = max(0, *rx-h.rx)/dt/1048576, max(0, *tx-h.tx)/dt/1048576
		}
		s.Link = k
		h.link, h.rx, h.tx, h.netAt = k, *rx, *tx, now
		return
	}
}
