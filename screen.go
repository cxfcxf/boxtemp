package main

import (
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

// A row is a list of coloured pieces of text, so the live screen and the plain snapshot share one layout.
type span struct{ s, c string }
type row []span

const (
	text   = ""
	muted  = "muted"
	bright = "bright"
	mint   = "mint"
	gold   = "gold"
	red    = "red"
	cyan   = "cyan"
	blue   = "blue"
	head   = "head"
	rule   = "rule"
	banner = "banner"
)

func t(s string) span    { return span{s, text} }
func width(s string) int { return utf8.RuneCountInString(s) }
func (r row) width() (n int) {
	for _, x := range r {
		n += width(x.s)
	}
	return
}
func (r row) String() string {
	var b strings.Builder
	for _, x := range r {
		b.WriteString(x.s)
	}
	return b.String()
}
func cut(s string, w int) string {
	if r := []rune(s); len(r) > w {
		return string(r[:max(0, w)])
	}
	return s
}
func padR(s string, w int) string { return s + strings.Repeat(" ", max(0, w-width(s))) }
func padL(s string, w int) string { return strings.Repeat(" ", max(0, w-width(s))) + s }

func (r row) fit(w int) row {
	var out row
	for _, x := range r {
		if w <= 0 {
			break
		}
		x.s = cut(x.s, w)
		out = append(out, x)
		w -= width(x.s)
	}
	if w > 0 {
		out = append(out, t(strings.Repeat(" ", w)))
	}
	return out
}

func num(v *float64, digits int) string {
	if v == nil {
		return "—"
	}
	return fmt.Sprintf("%.*f", digits, *v)
}

func deg(v *float64) string {
	if v == nil {
		return "—"
	}
	return num(v, 0) + "°"
}

func heat(v *float64, warm, hot float64) string {
	switch {
	case v == nil:
		return muted
	case *v >= hot:
		return red
	case *v >= warm:
		return gold
	}
	return mint
}

func hotDeg(v *float64, warm, hot float64) span { return span{deg(v), heat(v, warm, hot)} }

func bar(v *float64, w int) string {
	n := 0
	if v != nil {
		n = int(math.Round(min(100, max(0, *v)) * float64(w) / 100))
	}
	return strings.Repeat("█", n) + strings.Repeat("·", max(0, w-n))
}

func spark(v []float64, w int, lo, hi float64) string {
	levels := []rune("▁▂▃▄▅▆▇█")
	v = v[max(0, len(v)-max(0, w)):]
	var b strings.Builder
	for _, x := range v {
		b.WriteRune(levels[min(7, max(0, int(math.Round((x-lo)/max(.001, hi-lo)*7))))])
	}
	return strings.Repeat("·", max(0, w-len(v))) + b.String()
}

func section(title string, w int, detail string) row {
	l, r := " "+title+" ", ""
	if detail != "" {
		r = " " + detail + " "
	}
	if width(l)+width(r) > w {
		r = ""
	}
	return row{{l, head}, {strings.Repeat("─", max(0, w-width(l)-width(r))), rule}, {r, muted}}.fit(w)
}

// split puts left and right at the two ends; the right side goes first when there is no room.
func split(left, right row, w int) row {
	gap := w - left.width() - right.width() - 1
	if gap < 0 {
		return left.fit(w)
	}
	return append(append(append(row{}, left...), t(strings.Repeat(" ", gap))), append(append(row{}, right...), t(" "))...)
}

func clock(sec float64) string {
	s := int(max(0, sec))
	d := ""
	if s >= 86400 {
		d = fmt.Sprintf("%dd ", s/86400)
	}
	return d + fmt.Sprintf("%02d:%02d:%02d", s/3600%24, s/60%60, s%60)
}

func share(a, b *float64) *float64 {
	if a == nil || b == nil || *b == 0 {
		return nil
	}
	return ptr(100 * *a / *b)
}

func gib(v *float64) *float64 {
	if v == nil {
		return nil
	}
	return ptr(*v / 1024)
}

// view is one state plus what the screen itself knows.
type view struct {
	State
	peaks  map[string]float64
	paused bool
	lost   string // why the service cannot be reached

	drawn bool               // show the box as a picture
	turn  map[string]float64 // how far each drawn fan has turned
}

func (v view) sensor(name string) *float64 {
	if x, ok := v.BMC[name]; ok && !v.bmcOld() {
		return &x
	}
	return nil
}

func (v view) bmcOld() bool { return v.BMCTime.IsZero() || v.Now.Sub(v.BMCTime) > 60*time.Second }
func (v view) fanAge() float64 {
	if v.Fan == nil {
		return 0
	}
	return v.Now.Sub(v.Fan.Time).Seconds()
}

func (v view) hottestDIMM() (d DIMM, ok bool) {
	for _, x := range v.DIMMs {
		if !ok || x.Temp > d.Temp {
			d, ok = x, true
		}
	}
	return
}

func (v view) hottestGPU() string {
	name, top := "GPU", -1.0
	for _, g := range v.GPUs {
		if g.Temp != nil && *g.Temp > top {
			name, top = g.Name, *g.Temp
		}
	}
	return name
}

func (v view) peak(key string) *float64 {
	if p, ok := v.peaks[key]; ok {
		return &p
	}
	return nil
}

func (v view) issues() []string {
	var out []string
	if v.lost != "" {
		return []string{v.lost}
	}
	if v.Fan != nil {
		if v.Fan.SetError != "" {
			out = append(out, "could not set the fans")
		}
		var missing []string
		for _, k := range curveOrder {
			if _, ok := v.Fan.Temps[k]; !ok {
				missing = append(missing, k)
			}
		}
		if len(missing) > 0 {
			out = append(out, "no reading for "+strings.Join(missing, ", "))
		}
		if v.bmcOld() {
			out = append(out, "board sensors not answering")
		} else {
			for _, k := range append(append([]string{}, v.CaseFans...), v.CPUFan) {
				if x, ok := v.BMC[k]; !ok || x == 0 {
					out = append(out, k+" has no RPM")
				}
			}
		}
	}
	for _, a := range v.Alarms {
		out = append(out, a+" past the board's limit")
	}
	return out
}

// cooling is the top of every layout: box temperature, fan speed, the reason, then each sensor that can raise the fans.
func (v view) cooling(w int) []row {
	f := v.Fan
	if f == nil {
		f = &FanState{MinDuty: 30}
	}
	names := map[string]string{"inlet": "Box air", "cpu": "CPU", "gpu": v.hottestGPU(), "dimm": "RAM"}
	if d, ok := v.hottestDIMM(); ok {
		names["dimm"] = "RAM " + cut(d.Slot, 1)
	}
	temp := func(k string) *float64 {
		if x, ok := f.Temps[k]; ok {
			return &x
		}
		return nil
	}
	box, word, tone := temp("inlet"), "—", muted
	if c := v.Curves["inlet"]; box != nil && len(c) > 0 {
		switch {
		case *box >= c[len(c)-1].Temp:
			word, tone = "HOT", red
		case *box > c[0].Temp:
			word, tone = "WARM", gold
		default:
			word, tone = "OK", mint
		}
	}

	stale := v.fanAge() > 60
	broken := v.Fan == nil || stale || f.State != stateOK || f.SetError != ""
	why, whyTone, move := "", red, ""
	switch {
	case v.Fan == nil:
		why, whyTone = "Reading the sensors…", muted
	case stale:
		why = "No fan decision for " + clock(v.fanAge()) + ". Check: systemctl status boxtemp"
	case f.SetError != "":
		why = "The board did not accept the fan speed. Check: journalctl -u boxtemp"
	case f.State != stateOK:
		why = fmt.Sprintf("Sensors are not answering, so the fans run at a safe %d%%", f.Target)
	default:
		easing := f.Target < f.Duty && (f.Duty-f.Target >= 2 || f.Target == f.MinDuty)
		switch {
		case easing:
			move = fmt.Sprintf("slowing to %d%%", f.Target)
		case f.Driver == "floor":
			move = "minimum speed"
		default:
			move = "steady"
		}
		switch {
		case f.Driver != "floor":
			why, whyTone = names[f.Driver]+" at "+deg(temp(f.Driver))+" sets the fan speed", gold
		case easing:
			why, whyTone = "Everything has cooled down, so the fans are easing back", mint
		default:
			why, whyTone = "Nothing is hot enough to need more air", mint
		}
	}
	if width(why) >= w {
		why, _, _ = strings.Cut(why, ". ")
		why, _, _ = strings.Cut(why, ", so")
	}

	duty, dutyTone := "—", muted
	if v.Fan != nil {
		duty, dutyTone = fmt.Sprintf("%d%%", f.Duty), bright
		if broken {
			dutyTone = red
		}
	}
	label := "     CASE FANS  "
	if f.WatchOnly {
		label = "     WOULD SET FANS TO  "
	}
	first := row{t(" BOX  "), {deg(box) + " " + word, tone}, t(label), {duty, dutyTone}}
	if rpm := v.caseRPM(); rpm != nil && w >= 60 {
		first = append(first, span{"   " + num(rpm, 0) + " rpm", muted})
	}
	if move != "" && w >= 55 {
		first = append(first, span{"   " + move, cyan})
	}
	hint := ""
	if w >= 75 {
		hint = "│ = fans start to speed up"
	}
	if f.WatchOnly {
		if note := "Watch only, another program runs the fans"; w >= 100 {
			why = note + ". " + why
		} else {
			why, whyTone = note, cyan
		}
	}
	out := []row{first, {t(" "), {why, whyTone}}, section("WHAT SETS THE FAN SPEED", w, hint)}

	size := max(5, w-35)
	if w >= 75 {
		size = min(40, w-59)
	}
	for _, k := range curveOrder {
		x, c := temp(k), v.Curves[k]
		leads := k == f.Driver && !broken
		nameTone := text
		if leads {
			nameTone = bright
		}
		r := row{{" " + padR(cut(names[k], 12), 13), nameTone}}
		if len(c) == 0 {
			out = append(out, append(r, t(padL(deg(x), 4))))
			continue
		}
		start, full := c[0].Temp, c[len(c)-1].Temp
		const low = 20.0 // the bars run from 20 °C to the temperature of full fan speed
		mark := min(size-1, max(0, int(math.Round((start-low)*float64(size)/(full-low)))))
		fill := 0
		if x != nil {
			fill = int(math.Round(min(1, max(0, (*x-low)/(full-low))) * float64(size)))
			if *x <= start {
				fill = min(fill, mark)
			} else {
				fill = max(fill, mark+1)
			}
		}
		past := max(0, fill-mark-1)
		tone := heat(x, start+.01, full)
		r = append(r, span{padL(deg(x), 4) + "  ", tone},
			span{strings.Repeat("█", min(fill, mark)) + strings.Repeat("·", mark-min(fill, mark)), tone}, span{"│", bright},
			span{strings.Repeat("█", past) + strings.Repeat("·", max(0, size-mark-1-past)), tone})
		note := span{"no reading", muted}
		switch {
		case x == nil:
			if v.Fan != nil {
				note.c = red
			}
		case leads:
			note = span{fmt.Sprintf("◀ wants %.0f%%", c.At(*x)), gold}
		case *x > start:
			note = span{fmt.Sprintf("wants %.0f%%", c.At(*x)), text}
		case start-*x < .5:
			note = span{"at the edge", muted}
		default:
			note = span{fmt.Sprintf("%.0f° to spare", start-*x), muted}
		}
		r = append(r, t("  "))
		if w >= 75 {
			r = append(r, span{padR(fmt.Sprintf("starts %.0f°, full %.0f°", start, full), 23), muted})
		}
		out = append(out, append(r, note))
	}
	return out
}

func (v view) caseRPM() *float64 {
	sum, n := 0.0, 0.0
	for _, k := range v.CaseFans {
		if x := v.sensor(k); x != nil {
			sum, n = sum+*x, n+1
		}
	}
	if n == 0 {
		return nil
	}
	return ptr(sum / n)
}

func (v view) rpms() string {
	var s []string
	for _, k := range v.CaseFans {
		s = append(s, num(v.sensor(k), 0))
	}
	return strings.Join(s, " / ")
}

func (v view) gpuWatts() *float64 {
	sum := 0.0
	for _, g := range v.GPUs {
		if g.Watts == nil {
			return nil
		}
		sum += *g.Watts
	}
	if len(v.GPUs) == 0 {
		return nil
	}
	return &sum
}

func (v view) render(w, h int) []row {
	if w < 39 || h < 9 {
		return []row{row{t(" boxtemp: make this window at least 39 x 9")}.fit(w)}
	}
	status := "LIVE"
	if v.lost != "" {
		status = "NO CONNECTION"
	} else if v.paused {
		status = "PAUSED"
	}
	when := v.Now.Local().Format("15:04:05 MST")
	if v.Now.IsZero() {
		when = ""
	}
	if w >= 60 && v.System.Uptime > 0 {
		when = "up " + clock(v.System.Uptime) + "    " + when
	}
	title := split(row{t(" BOXTEMP   " + v.Host + "   " + status)}, row{t(when)}, w).String()
	rows := []row{{{padR(cut(title, w), w), banner}}}
	var drawing []row
	if v.drawn {
		drawing = v.picture(w, h)
	}
	switch {
	case drawing != nil:
		rows = append(rows, drawing...)
	case w < 75 || h < 22:
		rows = append(append(rows, v.cooling(w)...), v.small()...)
	default:
		rows = append(append(rows, v.cooling(w)...), v.large(w, h)...)
	}

	issues := v.issues()
	foot := span{fmt.Sprintf(" board %.0fs ago   decision %.0fs ago", max(0, v.Now.Sub(v.BMCTime).Seconds()), max(0, v.fanAge())), muted}
	switch {
	case len(issues) > 0:
		foot = span{" " + strings.Join(issues, "  ·  "), gold}
	case v.paused:
		foot = span{" PAUSED   Space resumes", gold}
	case v.Fan == nil || v.BMCTime.IsZero():
		foot = span{" Reading the sensors…", muted}
	}
	for len(rows) < h-2 {
		rows = append(rows, nil)
	}
	rows = append(rows[:h-2], row{foot}, split(row{{v.keys(drawing != nil), muted}}, row{{v.Version, muted}}, w))
	for i := range rows {
		rows[i] = rows[i].fit(w)
	}
	return rows
}

func (v view) keys(picture bool) string {
	switch {
	case picture:
		return " b numbers   Space pause   r reset highs   q quit"
	case v.drawn:
		return " a larger window shows the box   Space pause   r reset highs   q quit"
	}
	return " b box   Space pause   r reset highs   q quit"
}

func (v view) totalWatts() *float64 {
	g := v.gpuWatts()
	if g == nil || v.System.CPUWatts == nil {
		return nil
	}
	return ptr(*g + *v.System.CPUWatts)
}

// small is for narrow or short windows: the most useful lines first.
func (v view) small() []row {
	s := v.System
	rows := []row{
		{{" CPU + GPUs  ", muted}, {num(v.totalWatts(), 0) + " W", bright}, t("   CPU " + num(s.Busy, 0) + "%")},
		{t(" " + padR("CPU", 12)), hotDeg(s.CPUTemp, 75, 88), t("  " + num(s.CPUWatts, 0) + " W"), {fmt.Sprintf("  RAM %.0fG", s.RAMUsed), muted}},
	}
	for _, g := range v.GPUs {
		rows = append(rows, row{{" " + padR(cut(g.Name, 11), 12), bright}, hotDeg(g.Temp, 70, 83), t("  " + num(g.Watts, 0) + " W  " + num(g.Use, 0) + "%"), {"  fan " + num(g.Fan, 0) + "%", muted}})
	}
	cpuDuty := "—"
	if v.Fan != nil {
		cpuDuty = fmt.Sprint(v.Fan.CPUDuty)
	}
	rows = append(rows, row{t(" Case fans   " + v.rpms() + " rpm")}, row{t(" CPU cooler  " + num(v.sensor(v.CPUFan), 0) + " rpm at " + cpuDuty + "%")})
	for i := 0; i < len(v.DIMMs); i += 4 {
		r := row{t(" RAM  ")}
		for _, d := range v.DIMMs[i:min(i+4, len(v.DIMMs))] {
			r = append(r, t(" "+d.Slot+" "), hotDeg(&d.Temp, 68, 82))
		}
		rows = append(rows, r)
	}
	for _, g := range v.GPUs {
		rows = append(rows, row{t(" " + padR(cut(g.Name, 11), 12) + "VRAM " + num(gib(g.MemUsed), 1) + "/" + num(gib(g.MemTotal), 1) + " GiB")})
	}
	if len(s.NVMe) > 0 {
		rows = append(rows, row{t(" SSD         "), hotDeg(&s.NVMe[0], 65, 75), t(fmt.Sprintf("  %.0f GiB free", s.DiskFree))})
	}
	return append(rows, row{t(fmt.Sprintf(" Network     ↓ %.1f  ↑ %.1f MiB/s", s.Rx, s.Tx))})
}

func (v view) large(w, h int) []row {
	s := v.System
	l := (w - 3) / 2
	r := w - l - 3
	var rows []row
	both := func(a, b row) {
		rows = append(rows, append(append(append(row{}, a.fit(l)...), span{" │ ", rule}), b.fit(r)...))
	}
	line := func(z int, right span, left ...span) row { return split(row(left), row{right}, z) }
	gpuRows := (len(v.GPUs) + 1) / 2
	extra := h - 25 - 5*gpuRows // rows left once the fixed part and three power traces fit
	showDIMMs := h >= 22+5*gpuRows && len(v.DIMMs) > 0

	cpuDuty := "—"
	if v.Fan != nil {
		cpuDuty = fmt.Sprint(v.Fan.CPUDuty)
	}
	tail := ""
	if w >= 100 {
		tail = ", follows the CPU only"
	}
	rows = append(rows, row{{" Fan rpm  ", muted}, t("Case "), {v.rpms(), bright}, t("    CPU cooler "), {num(v.sensor(v.CPUFan), 0), bright}, {" at " + cpuDuty + "%" + tail, muted}})
	board := row{{" Board    ", muted}}
	for _, b := range []struct{ label, key string }{{"Air out ", "SYS_Air_Outlet"}, {"CPU VRM ", "CPU_MOSFET"}, {"SoC VRM ", "CPU_SOC_MOSFET"}, {"RAM VRMs ", "DIMM_MOSFET_1"}, {"/ ", "DIMM_MOSFET_2"}} {
		if x := v.sensor(b.key); x != nil {
			warm, hot := 70.0, 90.0
			if b.key == "SYS_Air_Outlet" {
				warm, hot = 55, 65
			}
			board = append(board, t(b.label), hotDeg(x, warm, hot), t("  "))
		}
	}
	rows = append(rows, board, section("POWER + LOAD", w, ""),
		split(row{{" CPU + GPUs  ", muted}, {num(v.totalWatts(), 1) + " W", bright}, {"    CPU " + num(s.CPUWatts, 1) + " W", cyan}, {"    GPUs " + num(v.gpuWatts(), 1) + " W", blue}},
			row{{fmt.Sprintf("Load  %.2f  %.2f  %.2f", s.Load[0], s.Load[1], s.Load[2]), muted}}, w))

	both(section(s.CPUName, l, fmt.Sprintf("%dC / %dT", s.Cores, s.Threads)), section("MEMORY + DISK", r, "GiB"))
	both(line(l, span{num(s.CPUWatts, 1) + " W", cyan}, t(" CPU  "), hotDeg(s.CPUTemp, 75, 88), span{"   high " + deg(v.peak("cpu")), muted}),
		line(r, t(fmt.Sprintf("%.1f / %.1f", s.RAMUsed, s.RAMTotal)), t(" RAM  "), span{bar(share(&s.RAMUsed, &s.RAMTotal), max(7, min(30, r-30))), blue}))
	both(line(l, t(num(s.Busy, 1)+"%"), t(" Load "), span{bar(s.Busy, min(36, l-18)), cyan}),
		line(r, t(fmt.Sprintf("Swap %.1f / %.1f", s.SwapUsed, s.SwapTotal)), t(fmt.Sprintf(" Free %.1f", s.RAMTotal-s.RAMUsed))))
	var ccd, ids []string
	for _, c := range s.CCDs {
		ccd, ids = append(ccd, deg(&c.Temp)), append(ids, c.Name)
	}
	var ssd *float64
	if len(s.NVMe) > 0 {
		ssd = &s.NVMe[0]
	}
	both(line(l, span{strings.Join(ids, "·"), muted}, t(" CCD  "), span{strings.Join(ccd, "   "), bright}),
		line(r, t(num(share(&s.DiskUsed, &s.DiskTotal), 0)+"% used"), t(" SSD  "), hotDeg(ssd, 65, 75), span{fmt.Sprintf("  %.0f free", s.DiskFree), muted}))
	if extra >= 1 {
		cores := perCore(s.PerThread, l-8)
		both(row{t(" Cores "), {spark(cores, len(cores), 0, 100), cyan}},
			line(r, t(fmt.Sprintf("↓ %.2f  ↑ %.2f MiB/s", s.Rx, s.Tx)), t(" "+s.Link)))
	}

	for i := 0; i < len(v.GPUs); i += 2 {
		a := v.card(i, l, extra)
		b := make([]row, len(a))
		if i+1 < len(v.GPUs) {
			b = v.card(i+1, r, extra)
		}
		for j := range a {
			both(a[j], b[j])
		}
	}

	if showDIMMs {
		hot, _ := v.hottestDIMM()
		rows = append(rows, section("RAM STICKS", w, fmt.Sprintf("%d reporting   /   hottest %s", len(v.DIMMs), deg(&hot.Temp))))
		slots, now, high := row{{" Slot    ", muted}}, row{{" Now     ", muted}}, row{{" High    ", muted}}
		n := len(v.DIMMs)
		for i, d := range v.DIMMs {
			col := (i+1)*(w-9)/n - i*(w-9)/n
			pad := func(s string) string { return padR(padL(s, (col+width(s))/2), col) }
			p := v.peak("dimm" + d.Slot)
			tone := heat(&d.Temp, 68, 82)
			if tone == mint && d.Temp == hot.Temp {
				tone = bright
			}
			slots, now, high = append(slots, span{pad(d.Slot), muted}), append(now, span{pad(deg(&d.Temp)), tone}), append(high, span{pad(deg(p)), heat(p, 68, 82)})
		}
		rows = append(rows, slots, now, high)
	}

	if extra >= 2 {
		rows = append(rows, section("HISTORY", w, "the last minutes   /   average · highest"))
	}
	trace := func(name string, vals []float64, unit, tone string) {
		if len(rows)+8 < h-2 { // 8 rows above this part
			rows = append(rows, trace(name, vals, unit, tone, w))
		}
	}
	trace("CPU", v.History.CPUWatts, " W", cyan)
	for i, g := range v.GPUs {
		if i < len(v.History.GPUWatts) {
			trace(strings.TrimPrefix(g.Name, "RTX "), v.History.GPUWatts[i], " W", blue)
		}
	}
	if extra >= 4 {
		trace("CPU °C", v.History.CPUTemp, "°", gold)
	}
	if extra >= 5 {
		trace("Fans %", v.History.Duty, "%", mint)
	}
	return rows
}

func trace(name string, vals []float64, unit, tone string, w int) row {
	n := w - 42
	vals = vals[max(0, len(vals)-n):]
	label := span{" " + padR(cut(name, 10), 11), muted}
	if len(vals) == 0 {
		return row{label, {strings.Repeat("·", n), tone}}
	}
	lo, hi, sum := vals[0], vals[0], 0.0
	for _, x := range vals {
		lo, hi, sum = min(lo, x), max(hi, x), sum+x
	}
	note := fmt.Sprintf("avg %.0f%s   max %.0f%s", sum/float64(len(vals)), unit, hi, unit)
	return row{label, {spark(vals, n, lo, max(hi, lo+4)), tone}, {padL(note, 28), muted}}
}

// picture is the box view: the drawing first, then as much of the rest as fits. Nil when the window is too small.
func (v view) picture(w, h int) []row {
	if w < 75 {
		return nil
	}
	cool := v.cooling(w)
	room := h - 3 // title and two rows at the bottom
	short := cool[:2]
	rows, drawing := cool, v.box(w, room-len(cool))
	if drawing == nil {
		rows, drawing = short, v.box(w, room-len(short))
	}
	if drawing == nil {
		return nil
	}
	box, side := v.boxWidth(w)
	if side > 0 {
		z := side - 2
		right := append(append(history(v.traces(), z), nil, section("NUMBERS", z, "")), v.small()...)
		if len(rows) > len(short) {
			drawing = append(v.cooling(box)[len(short):], drawing...)
		}
		return append(append([]row{}, short...), pair(drawing, right, box)...)
	}
	for i := range drawing {
		drawing[i] = append(row{t(strings.Repeat(" ", (w-box)/2))}, drawing[i]...)
	}
	rows = append(append([]row{}, rows...), drawing...)
	if room-len(rows) >= 2 {
		rows = append(rows, section("HISTORY", w, "the last minutes   /   average · highest"))
		for _, l := range v.traces() {
			if len(rows) < room {
				rows = append(rows, trace(l.name, l.vals, l.unit, l.tone, w))
			}
		}
	}
	return rows
}

type traceLine struct {
	name       string
	vals       []float64
	unit, tone string
}

// traces is the history the box view shows, the most useful first.
func (v view) traces() (out []traceLine) {
	short := func(i int) string { return strings.TrimPrefix(v.GPUs[i].Name, "RTX ") }
	for i := range min(len(v.GPUs), len(v.History.GPUTemp)) {
		out = append(out, traceLine{short(i) + " °C", v.History.GPUTemp[i], "°", gold})
	}
	out = append(out, traceLine{"CPU °C", v.History.CPUTemp, "°", gold}, traceLine{"Fans %", v.History.Duty, "%", mint},
		traceLine{"CPU W", v.History.CPUWatts, " W", cyan})
	for i := range min(len(v.GPUs), len(v.History.GPUWatts)) {
		out = append(out, traceLine{short(i) + " W", v.History.GPUWatts[i], " W", blue})
	}
	return out
}

// perCore joins neighbours until every thread fits in the width.
func perCore(v []float64, w int) []float64 {
	for step := 2; w > 0 && len(v) > w; {
		var out []float64
		for i := 0; i < len(v); i += step {
			m := v[i]
			for _, x := range v[i:min(i+step, len(v))] {
				m = max(m, x)
			}
			out = append(out, m)
		}
		v = out
	}
	return v
}

func (v view) card(i, z, extra int) []row {
	g := v.GPUs[i]
	key := fmt.Sprint("gpu", i)
	size := max(4, min(z-26, 35))
	line := func(right span, left ...span) row { return split(row(left), row{right}, z) }
	out := []row{
		section(g.Name, z, g.PState+"   Gen"+num(g.Gen, 0)+" ×"+num(g.Lanes, 0)),
		line(span{num(g.Watts, 0) + "/" + num(g.Limit, 0) + " W", cyan}, t(" Core "), hotDeg(g.Temp, 70, 83), span{"  high " + deg(v.peak(key)), muted}),
		line(t("Fan "+num(g.Fan, 0)+"%"), t(" GPU  "), span{bar(g.Use, size), mint}, t("  "+num(g.Use, 0)+"%")),
		line(t(num(gib(g.MemUsed), 1)+"/"+num(gib(g.MemTotal), 1)+" GiB"), t(" VRAM "), span{bar(share(g.MemUsed, g.MemTotal), size), blue}),
		line(span{"Mem " + num(g.MemUse, 0) + "%", muted}, t(" MHz  "+num(g.ClockSM, 0)+" / "+num(g.ClockMem, 0))),
	}
	if extra >= 3 && i < len(v.History.GPUTemp) {
		out = append(out, row{{" Temp ", muted}, {spark(v.History.GPUTemp[i], z-8, 25, 85), heat(g.Temp, 70, 83)}})
	} else if extra >= 3 {
		out = append(out, nil)
	}
	return out
}

func plain(st State, w, h int) string {
	var b strings.Builder
	for _, r := range (view{State: st}).render(w, h) {
		b.WriteString(strings.TrimRight(r.String(), " ") + "\n")
	}
	return b.String()
}
