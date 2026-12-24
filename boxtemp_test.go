package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func noFans([]int, int) error { return nil }

// The recorded decisions come from the Python service this program replaces.
func TestSameDecisionsAsBefore(t *testing.T) {
	b, err := os.ReadFile("testdata/decisions.json")
	if err != nil {
		t.Fatal(err)
	}
	var want []struct {
		T                 map[string]float64
		Duty, Target, CPU int
	}
	if err := json.Unmarshal(b, &want); err != nil || len(want) < 1000 {
		t.Fatal(err, len(want))
	}
	c := newController(defaultConfig(), noFans)
	for i, w := range want {
		if f := c.step(w.T); f.Duty != w.Duty || f.Target != w.Target || f.CPUDuty != w.CPU {
			t.Fatalf("step %d %v: got %d/%d/%d, want %d/%d/%d", i, w.T, f.Duty, f.Target, f.CPUDuty, w.Duty, w.Target, w.CPU)
		}
	}
}

func TestSensorPastItsLimitStillCounts(t *testing.T) {
	b, _ := os.ReadFile("testdata/sdr.txt")
	r, cfg := parseSDR(string(b)), defaultConfig()
	temps := gather(cfg, r, []GPU{{Temp: ptr(56.)}, {Temp: ptr(61.)}, {}}, ptr(60.5))
	want := map[string]float64{"inlet": 51, "dimm": 86, "gpu": 61, "cpu": 60.5}
	for k, v := range want {
		if temps[k] != v {
			t.Errorf("%s = %v, want %v", k, temps[k], v)
		}
	}
	if len(temps) != 4 || len(r.alarms) != 2 || r.values["SYS_FAN_1"] != 828 {
		t.Errorf("temps %v alarms %v", temps, r.alarms)
	}
	if f := newController(cfg, noFans).step(temps); f.Duty != 100 || f.Driver != "dimm" {
		t.Errorf("hot RAM gives %d%% by %s", f.Duty, f.Driver)
	}
}

func TestFansAreSetAgainAfterAnError(t *testing.T) {
	fail, calls := true, 0
	c := newController(defaultConfig(), func([]int, int) error {
		calls++
		if fail {
			return errors.New("busy")
		}
		return nil
	})
	temps := map[string]float64{"inlet": 40, "cpu": 40, "gpu": 40, "dimm": 40}
	if f := c.step(temps); f.SetError == "" {
		t.Error("the error is not reported")
	}
	fail = false
	if f := c.step(temps); f.SetError != "" || calls != 4 {
		t.Errorf("no retry: %q after %d calls", f.SetError, calls)
	}
	if c.step(temps); calls != 4 {
		t.Error("steady fans are set again")
	}
}

func TestWatchOnlyNeverRunsAnything(t *testing.T) {
	t.Setenv("PATH", "")
	cfg := defaultConfig()
	if exitFans(cfg) == nil {
		t.Error("control mode should have tried ipmitool")
	}
	cfg.WatchOnly = true
	if err := exitFans(cfg); err != nil {
		t.Error("watch only ran something:", err)
	}
}

func TestParseGPUs(t *testing.T) {
	g := parseGPUs("NVIDIA GeForce RTX 3090, P2, 55, 199.38, 200.00, 41, 23820, 24576, [N/A], 1605, 9501, 4, 16, 32\nbroken\n")
	if len(g) != 1 || g[0].Name != "RTX 3090" || *g[0].Temp != 55 || g[0].Fan != nil || *g[0].MemUse != 32 {
		t.Errorf("%+v", g)
	}
}

func TestConfig(t *testing.T) {
	load := func(s string) (Config, error) {
		p := filepath.Join(t.TempDir(), "c.json")
		os.WriteFile(p, []byte(s), 0o600)
		return loadConfig(p)
	}
	if c, err := loadConfig("/does/not/exist"); err != nil || c.Curves["gpu"].At(65) != 37.5 {
		t.Error("defaults", err)
	}
	c, err := load(`{"watch_only": true, "curves": {"gpu": [{"temp": 50, "duty": 30}, {"temp": 80, "duty": 100}]}}`)
	if err != nil || !c.WatchOnly || c.Curves["gpu"][0].Temp != 50 || len(c.Curves["inlet"]) != 5 {
		t.Error("partial file", err, c.Curves)
	}
	for _, bad := range []string{`{`, `{"min_dutty": 30}`, `{"min_duty": 0}`, `{"failsafe_duty": 10}`, `{"curves": {"disk": []}}`,
		`{"curves": {"gpu": [{"temp": 50, "duty": 30}]}}`, `{"curves": {"gpu": [{"temp": 50, "duty": 90}, {"temp": 80, "duty": 30}]}}`} {
		if _, err := load(bad); err == nil {
			t.Error("accepted", bad)
		}
	}
	if (Config{}).check() == nil {
		t.Error("accepted an empty config")
	}
}

func sample(f *FanState) State {
	now := time.Now()
	if f != nil && f.Time.IsZero() {
		f.Time = now
	}
	st := State{Version: "v1.2.3", Host: "box", Now: now, Fan: f, Curves: defaultConfig().Curves, BMCTime: now, GPUTime: now,
		BMC:      map[string]float64{"MB_Air_Inlet": 44, "SYS_Air_Outlet": 44, "CPU_MOSFET": 46, "CPU_FAN": 966, "SYS_FAN_1": 828, "SYS_FAN_3": 828, "SYS_FAN_4": 828},
		CaseFans: defaultConfig().CaseFans, CPUFan: "CPU_FAN",
		System: System{CPUName: "EPYC 7443", Cores: 24, Threads: 48, Uptime: 1e5, Busy: ptr(40.), PerThread: make([]float64, 48), CPUTemp: ptr(60.),
			CPUWatts: ptr(100.), CCDs: []CCD{{"1", 50}, {"3", 51}, {"5", 52}, {"7", 53}}, NVMe: []float64{56, 57}, RAMUsed: 40, RAMTotal: 251, DiskUsed: 500, DiskTotal: 1800, DiskFree: 1200, Link: "eno2"},
		History: History{CPUWatts: make([]float64, 180), CPUTemp: []float64{50, 60}, Duty: []float64{30}, GPUWatts: [][]float64{{1, 2}, {3}}, GPUTemp: [][]float64{{50}, {60}}}}
	for _, s := range []string{"A0", "B0", "C0", "D0", "E0", "F0", "G0", "H0"} {
		st.DIMMs = append(st.DIMMs, DIMM{s, 40 + float64(s[0]-'A')*2.5})
	}
	for _, n := range []string{"RTX 3090", "RTX 5070 Ti"} {
		st.GPUs = append(st.GPUs, GPU{Name: n, PState: "P2", Temp: ptr(float64(50 + len(n))), Watts: ptr(190.), Limit: ptr(250.), Use: ptr(99.), MemUsed: ptr(14000.), MemTotal: ptr(16000.), Fan: ptr(63.)})
	}
	return st
}

func TestScreenSaysWhatSetsTheFans(t *testing.T) {
	cool := map[string]float64{"inlet": 44, "cpu": 60, "gpu": 58, "dimm": 57}
	hot := map[string]float64{"inlet": 44, "cpu": 60, "gpu": 67, "dimm": 57}
	for name, c := range map[string]struct {
		f    *FanState
		want []string
	}{
		"cool":     {&FanState{State: stateOK, Driver: "floor", Duty: 30, Target: 30, MinDuty: 30, Temps: cool}, []string{"44° OK", "CASE FANS  30%", "minimum speed", "Nothing is hot enough", "2° to spare"}},
		"gpu":      {&FanState{State: stateOK, Driver: "gpu", Duty: 40, Target: 40, MinDuty: 30, Temps: hot}, []string{"RTX 5070 Ti at 67° sets the fan speed", "◀ wants 40%", "steady"}},
		"easing":   {&FanState{State: stateOK, Driver: "floor", Duty: 45, Target: 30, MinDuty: 30, Temps: cool}, []string{"slowing to 30%", "easing back"}},
		"warm box": {&FanState{State: stateOK, Driver: "inlet", Duty: 48, Target: 48, MinDuty: 30, Temps: map[string]float64{"inlet": 52}}, []string{"52° WARM", "Box air at 52° sets the fan speed", "no reading for cpu, gpu, dimm"}},
		"failsafe": {&FanState{State: stateFailsafe, Duty: 80, Target: 80, MinDuty: 30}, []string{"safe 80%"}},
		"refused":  {&FanState{State: stateOK, Driver: "floor", Duty: 30, Target: 30, MinDuty: 30, Temps: cool, SetError: "x"}, []string{"did not accept", "could not set the fans"}},
		"old":      {&FanState{State: stateOK, Driver: "floor", Duty: 30, Target: 30, MinDuty: 30, Temps: cool, Time: time.Now().Add(-95 * time.Second)}, []string{"No fan decision for 00:01:35"}},
		"watching": {&FanState{State: stateOK, WatchOnly: true, Driver: "floor", Duty: 30, Target: 30, MinDuty: 30, Temps: cool}, []string{"WOULD SET FANS TO  30%", "Watch only"}},
		"starting": {nil, []string{"Reading the sensors"}},
	} {
		s := plain(sample(c.f), 106, 37)
		for _, w := range c.want {
			if !strings.Contains(s, w) {
				t.Errorf("%s: %q is missing in\n%s", name, w, s)
			}
		}
	}
}

func TestScreenFitsEveryWindow(t *testing.T) {
	cool := &FanState{State: stateOK, Driver: "gpu", Duty: 40, Target: 32, MinDuty: 30, Temps: map[string]float64{"inlet": 44, "cpu": 60, "gpu": 67, "dimm": 57}}
	one := sample(cool)
	one.GPUs = one.GPUs[:1]
	none := State{Now: time.Now()}
	for name, st := range map[string]State{"full": sample(cool), "one card": one, "empty": none} {
		for w := 1; w <= 200; w += 3 {
			for h := 1; h <= 60; h += 2 {
				rows := view{State: st, peaks: map[string]float64{}}.render(w, h)
				if len(rows) > h {
					t.Fatalf("%s %dx%d: %d rows", name, w, h, len(rows))
				}
				for _, r := range rows {
					if r.width() != w {
						t.Fatalf("%s %dx%d: row is %d wide: %q", name, w, h, r.width(), r)
					}
				}
			}
		}
	}
}

func TestPicture(t *testing.T) {
	f := &FanState{State: stateOK, Driver: "gpu", Duty: 40, Target: 40, MinDuty: 30, Temps: map[string]float64{"inlet": 44, "cpu": 60, "gpu": 67, "dimm": 57}}
	placed, one := sample(f), sample(f)
	placed.FanInfo = map[string]FanInfo{"SYS_FAN_1": {Name: "Top fan", Place: "top-rear", Out: true}, "SYS_FAN_3": {Name: "Front pair", Count: 2}, "SYS_FAN_4": {Name: "Back fan", Place: "rear"}}
	one.GPUs, one.DIMMs = one.GPUs[:1], nil
	for name, st := range map[string]State{"placed": placed, "one card": one, "plain": sample(f), "empty": {Now: time.Now()}} {
		v := view{State: st, drawn: true, turn: map[string]float64{}}
		for w := 1; w <= 200; w += 3 {
			for h := 1; h <= 70; h += 2 {
				v.spin(.1)
				rows := v.render(w, h)
				if len(rows) > h {
					t.Fatalf("%s %dx%d: %d rows", name, w, h, len(rows))
				}
				for _, r := range rows {
					if r.width() != w {
						t.Fatalf("%s %dx%d: row is %d wide: %q", name, w, h, r.width(), r)
					}
				}
			}
		}
	}
	var b strings.Builder
	for _, r := range (view{State: placed, drawn: true}).render(134, 40) {
		b.WriteString(r.String() + "\n")
	}
	for _, want := range []string{"Front of the box", "Top fan", "blows air out", "Front pair", "Back fan", "EPYC", "RTX 3090", "67", "H0", "HISTORY", "NUMBERS", "b numbers"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("%q is missing in\n%s", want, b.String())
		}
	}
}

func TestFanLooksTheSameAfterFullTurns(t *testing.T) {
	for _, at := range []float64{0, .1, .2} {
		if wheel(at) != wheel(at+500) {
			t.Errorf("the fan at %.1f changes after 500 turns", at)
		}
	}
	if wheel(0) == wheel(.1) {
		t.Error("the fan does not turn")
	}
}

func TestOnlyChangedLinesAreSent(t *testing.T) {
	var p painter
	p.paint([]row{{t2("a")}, {t2("b")}}, 9, 2)
	if got := p.paint([]row{{t2("a")}, {t2("c")}}, 9, 2); got != "\x1b[2;1Hc\x1b[K" {
		t.Errorf("%q", got)
	}
}

func t2(s string) span { return span{s, text} }

func TestStatusPageOnlyReads(t *testing.T) {
	s := &server{cfg: defaultConfig(), st: sample(nil)}
	srv := httptest.NewServer(s.handler())
	defer srv.Close()
	st, err := fetch(srv.URL)
	if err != nil || st.Host != "box" || len(st.GPUs) != 2 {
		t.Fatal(err, st.Host)
	}
	for _, c := range []struct {
		method, path string
		code         int
	}{{"GET", "/", 200}, {"GET", "/text", 200}, {"POST", "/text", 405}, {"POST", "/state", 405}, {"PUT", "/", 405}, {"DELETE", "/state", 405}, {"GET", "/fans", 404}} {
		req, _ := http.NewRequest(c.method, srv.URL+c.path, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != c.code {
			t.Errorf("%s %s: %d, want %d", c.method, c.path, resp.StatusCode, c.code)
		}
	}
}

func TestFanInfo(t *testing.T) {
	for in, ok := range map[string]bool{
		`{"SYS_FAN_1": {"name": "Top fan", "place": "top-rear"}, "SYS_FAN_3": {"place": "front", "count": 2}}`: true,
		`{"SYS_FAN_9": {"place": "top"}}`:   false,
		`{"SYS_FAN_1": {"place": "under"}}`: false,
		`{"SYS_FAN_1": {"count": 7}}`:       false,
	} {
		path := filepath.Join(t.TempDir(), "c.json")
		if err := os.WriteFile(path, []byte(`{"fan_info": `+in+`}`), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := loadConfig(path)
		if (err == nil) != ok {
			t.Errorf("%s: %v", in, err)
		}
		if ok && c.FanInfo["SYS_FAN_3"].Count != 2 {
			t.Errorf("not read: %+v", c.FanInfo)
		}
	}
}

func TestBrowsersGetThePage(t *testing.T) {
	s := &server{cfg: defaultConfig(), st: sample(nil)}
	for accept, want := range map[string]string{"text/html,application/xhtml+xml": "text/html", "*/*": "text/plain", "": "text/plain"} {
		req := httptest.NewRequest("GET", "/", nil)
		req.Header.Set("Accept", accept)
		rec := httptest.NewRecorder()
		s.handler().ServeHTTP(rec, req)
		if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, want) {
			t.Errorf("Accept %q: got %s, want %s", accept, got, want)
		}
	}
	for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "src=\"http", "@import"} {
		if strings.Contains(page, bad) {
			t.Errorf("the page must not use %s", bad)
		}
	}
}

func TestNamesCannotSendControlCodes(t *testing.T) {
	st := State{Host: "a\x1b[2Jb\u009b", GPUs: []GPU{{Name: "x\ny"}}}
	clean(&st)
	if st.Host != "a?[2Jb?" || st.GPUs[0].Name != "x?y" {
		t.Errorf("%q %q", st.Host, st.GPUs[0].Name)
	}
}

func TestShortCPU(t *testing.T) {
	for in, want := range map[string]string{"AMD EPYC 7443 24-Core Processor": "EPYC 7443", "Intel(R) Xeon(R) CPU E5-2680 v4 @ 2.40GHz": "Xeon E5-2680 v4"} {
		if got := shortCPU(in); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}
