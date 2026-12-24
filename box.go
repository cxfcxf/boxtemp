package main

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

// This file draws the server as a picture for the live screen, like the web page does.

type cell struct {
	r rune
	c string
}

type canvas struct {
	w, h  int
	cells []cell
}

func newCanvas(w, h int) *canvas {
	c := &canvas{w, h, make([]cell, w*h)}
	c.fill(0, 0, w, h, text)
	return c
}

func (c *canvas) put(x, y int, s, style string) {
	for _, r := range s {
		if x >= 0 && x < c.w && y >= 0 && y < c.h {
			c.cells[y*c.w+x] = cell{r, style}
		}
		x++
	}
}

func (c *canvas) fill(x, y, w, h int, style string) {
	for i := 0; i < h; i++ {
		c.put(x, y+i, strings.Repeat(" ", max(0, w)), style)
	}
}

func (c *canvas) middle(x, y, w int, s, style string) {
	s = cut(s, w)
	c.put(x+(w-width(s))/2, y, s, style)
}

func (c *canvas) rows() []row {
	out := make([]row, c.h)
	for y := range out {
		var r row
		var b strings.Builder
		line := c.cells[y*c.w : (y+1)*c.w]
		for i, x := range line {
			b.WriteRune(x.r)
			if i+1 == len(line) || line[i+1].c != x.c {
				r = append(r, span{b.String(), x.c})
				b.Reset()
			}
		}
		out[y] = r
	}
	return out
}

// closeness is 0 for cool, 0.5 where the fans start to speed up and 1 where they reach full speed.
func closeness(c Curve, temp *float64) float64 {
	if temp == nil || len(c) == 0 {
		return 0
	}
	start, full := c[0].Temp, c[len(c)-1].Temp
	if *temp <= start {
		return .5 * min(1, max(0, (*temp-20)/max(1, start-20)))
	}
	return min(1, .5+.5*(*temp-start)/max(1, full-start))
}

// partColour goes from grey to orange, in the 256 colours every terminal has.
func partColour(c Curve, temp *float64) int {
	steps := []int{236, 236, 237, 94, 130, 130, 166, 202}
	return steps[int(math.Round(closeness(c, temp)*float64(len(steps)-1)))]
}

func on(tone string, back int) string {
	fg := map[string]string{bright: "1;38;5;231", muted: "38;5;250"}[tone]
	if back < 232 && tone == muted {
		fg = "38;5;230"
	}
	if fg == "" {
		fg = "38;5;254"
	}
	return fmt.Sprintf("%s;48;5;%d", fg, back)
}

// past marks a part that asks for more air, so that colour is not the only sign.
func past(c Curve, temp *float64) string {
	if temp != nil && len(c) > 0 && *temp > c[0].Temp {
		return deg(temp) + "▲"
	}
	return deg(temp)
}

const wheelW, wheelH = 8, 4

// The box keeps its shape in a wide window. What is left beside it holds the history and the numbers.
const (
	boxMin = 78
	boxMax = 92
	sideBy = 39
)

// boxWidth is the width of the box, and of the part beside it when there is room for one.
func (v view) boxWidth(w int) (box, side int) {
	least, most := boxMin, boxMax
	if _, _, rear, _ := v.fanSpots(); len(rear) > 0 {
		least, most = least+sideW+1, most+sideW+1
	}
	if w >= least+sideBy {
		box = min(most, w-sideBy)
		return box, w - box
	}
	return min(w, most), 0
}

// history is the short form of the traces, for the part beside the box.
func history(lines []traceLine, w int) []row {
	out := []row{section("HISTORY", w, "highest")}
	for _, l := range lines {
		top := "—"
		if len(l.vals) > 0 {
			top = fmt.Sprintf("%.0f%s", slices.Max(l.vals), l.unit)
		}
		n := max(0, w-20)
		vals := l.vals[max(0, len(l.vals)-n):]
		lo, hi := 0.0, 1.0
		if len(vals) > 0 {
			lo, hi = slices.Min(vals), slices.Max(vals)
		}
		out = append(out, row{{" " + padR(cut(l.name, 10), 11), muted}, {spark(vals, n, lo, max(hi, lo+4)), l.tone}, t(padL(top, 7))})
	}
	return out
}

// pair puts right next to left, line by line.
func pair(left, right []row, w int) []row {
	for i := range left {
		if i < len(right) {
			left[i] = append(append(left[i].fit(w), t("  ")), right[i]...)
		}
	}
	return left
}

// wheel is a fan of 16 x 16 dots, turned by a part of a full turn.
func wheel(turn float64) [wheelH]string {
	bits := [4][2]rune{{0x01, 0x08}, {0x02, 0x10}, {0x04, 0x20}, {0x40, 0x80}}
	var out [wheelH]string
	for y := range out {
		for x := 0; x < wheelW; x++ {
			ch := rune(0x2800)
			for j := range bits {
				for i := range bits[j] {
					dx, dy := float64(2*x+i)-7.5, float64(4*y+j)-7.5
					r := math.Hypot(dx, dy)
					a := math.Atan2(dy, dx)/(2*math.Pi) - turn - r*.018
					blade := math.Mod(4*a+80+4*math.Ceil(turn), 1) < .5
					if r > 6.9 && r < 8 || r < 1.6 || r < 5.8 && blade {
						ch |= bits[j][i]
					}
				}
			}
			out[y] += string(ch)
		}
	}
	return out
}

type fanSpot struct {
	key, name string
	count     int
	out       bool
}

func (v view) fanSpots() (front, roof, rear []fanSpot, roofBack bool) {
	roofBack = true
	for _, k := range v.CaseFans {
		i := v.FanInfo[k]
		f := fanSpot{k, i.Name, max(1, min(6, i.Count)), i.Out}
		if f.name == "" {
			f.name = k
		}
		switch i.Place {
		case "top", "top-rear":
			roof = append(roof, f)
			roofBack = roofBack && i.Place == "top-rear"
		case "rear":
			rear = append(rear, f)
		default:
			front = append(front, f)
		}
	}
	return
}

const sideW = 14 // columns for the fans at the front or the rear

func sideHeight(fans []fanSpot, wheels bool) int {
	n := 0
	for _, f := range fans {
		n += 3
		if wheels {
			n += wheelH * f.count
		}
	}
	return max(0, n-1)
}

func (v view) sideFans(c *canvas, x, y, h int, fans []fanSpot, wheels bool) {
	free := h - sideHeight(fans, wheels)
	for i, f := range fans {
		y += free/(len(fans)+1) + min(1, i)
		if wheels {
			for range f.count {
				for j, s := range wheel(v.turn[f.key]) {
					c.put(x+(sideW-wheelW)/2, y+j, s, bright)
				}
				y += wheelH
			}
		}
		c.middle(x, y, sideW, f.name, text)
		c.middle(x, y+1, sideW, num(v.sensor(f.key), 0)+" rpm", muted)
		y += 2
	}
}

// box is the picture, or nil when it does not fit.
func (v view) box(w, room int) []row {
	w, _ = v.boxWidth(w)
	front, roof, rear, roofBack := v.fanSpots()
	left, right := 0, 0
	if len(front) > 0 {
		left = sideW + 1
	}
	if len(rear) > 0 {
		right = sideW + 1
	}
	bw := w - 2 - left - right // the board
	const partsH = 6
	n := len(v.DIMMs)
	half := (n + 1) / 2
	stick := 5
	if bw-2-n*(stick+1) < 26 {
		stick = 4
	}
	cpuW := min(44, bw-2-2*half*(stick+1))
	if cpuW < 18 {
		return nil
	}
	need := 2 + partsH + 1 + 4*len(v.GPUs)
	if len(v.System.NVMe) > 0 {
		need += 2
	}
	roofH := 0
	if len(roof) > 0 {
		roofH = wheelH + 1
	}
	label := 0
	if len(v.FanInfo) > 0 {
		label = 1
	}
	wheels := true
	sides := func() int { return max(sideHeight(front, wheels), sideHeight(rear, wheels)) }
	if label+2+roofH+max(need, sides()) > room {
		wheels = false
	}
	bh := max(need, sides())
	h := label + 2 + roofH + bh
	if h > room {
		return nil
	}

	c := newCanvas(w, h)
	if label > 0 {
		c.put(1, 0, "Front of the box", muted)
		c.put(w-1-len("Rear of the box"), 0, "Rear of the box", muted)
	}
	// The case.
	y0, y1 := label, h-1
	c.put(0, y0, "╭"+strings.Repeat("─", w-2)+"╮", rule)
	c.put(0, y1, "╰"+strings.Repeat("─", w-2)+"╯", rule)
	for y := y0 + 1; y < y1; y++ {
		c.put(0, y, "│", rule)
		c.put(w-1, y, "│", rule)
	}
	top := y0 + 1
	if roofH > 0 {
		v.roofFans(c, top, roof, roofBack)
		c.put(0, top+wheelH, "├"+strings.Repeat("─", w-2)+"┤", rule)
		top += roofH
	}
	for y := top - 1; y <= y1; y++ {
		s := "│"
		if y == top-1 {
			s = "┬"
		} else if y == y1 {
			s = "┴"
		}
		if left > 0 {
			c.put(left, y, s, rule)
		}
		if right > 0 {
			c.put(w-1-right, y, s, rule)
		}
	}
	v.sideFans(c, 1, top, bh, front, wheels)
	v.sideFans(c, w-1-sideW, top, bh, rear, wheels)

	// The air moves as fast as the fans.
	bx := 1 + left
	if rpm := v.caseRPM(); rpm != nil && *rpm > 0 {
		shift := int(v.turn["air"] * 16)
		for y := 0; y < bh; y++ {
			for x := 0; x < bw; x++ {
				if ((x-shift+y*7)%14+14)%14 < 4 {
					c.put(bx+x, top+y, "─", "38;5;238")
				}
			}
		}
	}

	x, y := bx+1, top
	var air *float64
	if v.Fan != nil {
		if a, ok := v.Fan.Temps["inlet"]; ok {
			air = &a
		}
	}
	tone := bright
	if closeness(v.Curves["inlet"], air) > .5 {
		tone = gold
	}
	c.put(x, y, " Air in the box "+past(v.Curves["inlet"], air)+" ", tone)
	if o := v.sensor("SYS_Air_Outlet"); o != nil {
		s := " Air going out " + deg(o) + " "
		c.put(bx+bw-1-width(s), y, s, text)
	}
	y += 2

	// Memory sticks on both sides of the processor.
	used := cpuW + 2*half*(stick+1)
	sx := x + (bw-2-used)/2
	for i, d := range v.DIMMs {
		at := sx + i*(stick+1)
		if i >= half {
			at += cpuW + 1
		}
		back := partColour(v.Curves["dimm"], &d.Temp)
		c.fill(at, y, stick, partsH, on(text, back))
		c.middle(at, y, stick, d.Slot, on(muted, back))
		c.middle(at, y+partsH-1, stick, past(v.Curves["dimm"], &d.Temp), on(bright, back))
	}
	v.processor(c, sx+half*(stick+1), y, cpuW, partsH)
	y += partsH + 1

	for _, g := range v.GPUs {
		v.gpuPart(c, x, y, bw-2, g)
		y += 4
	}
	if len(v.System.NVMe) > 0 {
		s := " SSD  " + deg(&v.System.NVMe[0]) + " "
		c.put(x, y, s, on(bright, 236))
	}
	return c.rows()
}

func (v view) roofFans(c *canvas, y int, fans []fanSpot, back bool) {
	total := 0
	for _, f := range fans {
		total += f.count*(wheelW+1) + max(width(f.name), 13) + 8
	}
	x := max(2, (c.w-total)/2)
	if back {
		x = max(2, c.w-2-total)
	}
	for _, f := range fans {
		tw := max(width(f.name), 13)
		c.put(x, y, f.name, text)
		c.put(x, y+1, num(v.sensor(f.key), 0)+" rpm", muted)
		if f.out {
			c.put(x, y+2, "blows air out", muted)
			if s := v.sensor(f.key); s != nil && *s > 0 {
				shift := int(v.turn[f.key] * 12)
				for i := 0; i < 3; i++ {
					for j := 0; j < wheelH; j++ {
						if (j+shift+i*2)%4 < 2 {
							c.put(x+tw+1+i, y+j, "╵", "38;5;244")
						}
					}
				}
			}
		}
		x += tw + 6
		for range f.count {
			for j, s := range wheel(v.turn[f.key]) {
				c.put(x, y+j, s, bright)
			}
			x += wheelW + 1
		}
		x += 2
	}
}

func (v view) processor(c *canvas, x, y, w, h int) {
	s := v.System
	temp := s.CPUTemp
	if temp == nil && v.Fan != nil {
		if a, ok := v.Fan.Temps["cpu"]; ok {
			temp = &a
		}
	}
	back := partColour(v.Curves["cpu"], temp)
	c.fill(x, y, w, h, on(text, back))
	name := s.CPUName
	if name == "" {
		name = "Processor"
	}
	c.middle(x, y, w, name, on(muted, back))
	c.middle(x, y+1, w, past(v.Curves["cpu"], temp), on(bright, back))
	c.middle(x, y+2, w, num(s.CPUWatts, 0)+" W, "+num(v.sensor(v.CPUFan), 0)+" rpm", on(muted, back))
	// One light per thread, brighter when it is busier.
	cells := perCore(s.PerThread, 2*(w-2))
	per := (len(cells) + 1) / 2
	for i, busy := range cells {
		level := 244 + int(11*math.Sqrt(min(1, max(0, busy/100))))
		c.put(x+(w-per)/2+i%max(1, per), y+4+i/max(1, per), "▪", fmt.Sprintf("38;5;%d;48;5;%d", level, back))
	}
}

func (v view) gpuPart(c *canvas, x, y, w int, g GPU) {
	back := partColour(v.Curves["gpu"], g.Temp)
	c.fill(x, y, w, 3, on(text, back))
	c.put(x+2, y, past(v.Curves["gpu"], g.Temp), on(bright, back))
	watts := num(g.Watts, 0) + " W"
	c.put(x+8, y, cut(g.Name, w-20), on(bright, back))
	c.put(x+w-2-width(watts), y, watts, on(text, back))
	use := "Idle"
	if g.Use != nil && *g.Use > 0 {
		use = num(g.Use, 0) + "% busy"
	}
	use += ", " + num(gib(g.MemUsed), 1) + " of " + num(gib(g.MemTotal), 1) + " GiB used"
	if g.Fan != nil && *g.Fan > 0 {
		use += ", own fan " + num(g.Fan, 0) + "%"
	} else if g.Fan != nil {
		use += ", own fan off"
	}
	c.put(x+8, y+1, cut(use, w-10), on(muted, back))
	size := max(1, w-10)
	n := 0
	if p := share(g.MemUsed, g.MemTotal); p != nil {
		n = int(math.Round(min(100, max(0, *p)) / 100 * float64(size)))
	}
	c.put(x+8, y+2, strings.Repeat("━", n), on(text, back))
	c.put(x+8+n, y+2, strings.Repeat("─", size-n), fmt.Sprintf("38;5;245;48;5;%d", back))
}

// spin moves the drawn fans on by dt seconds, at 1/40 of their real speed so that the eye can follow.
func (v view) spin(dt float64) (moving bool) {
	step := func(key string, rpm *float64) {
		if rpm != nil && *rpm > 0 {
			v.turn[key] = math.Mod(v.turn[key]+*rpm/60/40*dt, 840)
			moving = true
		}
	}
	for _, k := range v.CaseFans {
		step(k, v.sensor(k))
	}
	step("air", v.caseRPM())
	return
}
