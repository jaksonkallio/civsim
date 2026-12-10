package site

import (
	"fmt"
	"strings"
	"time"

	"github.com/jaksonkallio/civilization-simulator/web/internal/store"
)

// Charts and the activity heatmap are computed here and drawn as inline SVG by the templates, so
// they need no client-side code.

// chartRange is a selectable time window for the vitals charts.
type chartRange struct {
	Key   string
	Label string
	Span  time.Duration
	Tick  time.Duration // spacing of x-axis labels
	Fmt   string        // x-axis label layout
}

// Vitals swing up and down within minutes, so windows longer than a day only produce noise.
var chartRanges = []chartRange{
	{Key: "1h", Label: "1h", Span: time.Hour, Tick: 10 * time.Minute, Fmt: "15:04"},
	{Key: "6h", Label: "6h", Span: 6 * time.Hour, Tick: time.Hour, Fmt: "15:04"},
	{Key: "24h", Label: "24h", Span: 24 * time.Hour, Tick: 4 * time.Hour, Fmt: "15:04"},
}

const defaultRange = "24h"

func findRange(key string) chartRange {
	for _, r := range chartRanges {
		if r.Key == key {
			return r
		}
	}
	return findRange(defaultRange)
}

// Line chart geometry, in SVG user units (the SVG scales to its container).
const (
	chartW    = 640.0
	chartH    = 170.0
	chartPadL = 40.0
	chartPadR = 10.0
	chartPadT = 10.0
	chartPadB = 24.0
	// A gap between samples longer than this is time offline: the line breaks rather than
	// drawing a misleading straight segment across it.
	chartGap = 3 * time.Minute
)

type tick struct {
	Pos   float64
	Label string
}

type lineChart struct {
	W, H                   float64
	Left, Right, Top, Base float64
	YLabelX, XLabelY       float64 // where axis labels sit
	MidX, MidY             float64 // centre of the plot, for the empty-state text
	Line                   string  // SVG path data
	Area                   string  // SVG path data for the fill under the line
	YTicks                 []tick
	XTicks                 []tick
	Empty                  bool
}

// buildLineChart plots one value from the series over [end-span, end]. yMax is the top of the
// y-axis; points above it are clipped to the top.
func buildLineChart(series []store.SeriesPoint, value func(store.SeriesPoint) *float64, end time.Time, r chartRange, yMax float64, loc *time.Location) lineChart {
	c := lineChart{
		W: chartW, H: chartH,
		Left: chartPadL, Right: chartW - chartPadR, Top: chartPadT, Base: chartH - chartPadB,
	}
	c.YLabelX, c.XLabelY = c.Left-6, c.Base+16
	c.MidX, c.MidY = (c.Left+c.Right)/2, (c.Top+c.Base)/2
	start := end.Add(-r.Span)
	if yMax <= 0 {
		yMax = 1
	}
	x := func(t time.Time) float64 {
		return c.Left + (c.Right-c.Left)*float64(t.Sub(start))/float64(r.Span)
	}
	y := func(v float64) float64 {
		if v > yMax {
			v = yMax
		}
		if v < 0 {
			v = 0
		}
		return c.Base - (c.Base-c.Top)*v/yMax
	}

	var line, area strings.Builder
	var segStartX, prevX float64
	var prevAt time.Time
	inSeg := false
	closeSeg := func() {
		if !inSeg {
			return
		}
		fmt.Fprintf(&area, "L%.1f %.1fL%.1f %.1fZ", prevX, c.Base, segStartX, c.Base)
		inSeg = false
	}
	for _, p := range series {
		v := value(p)
		if v == nil || p.At.Before(start) || p.At.After(end) {
			continue
		}
		px, py := x(p.At), y(*v)
		if inSeg && p.At.Sub(prevAt) > chartGap {
			closeSeg()
		}
		if !inSeg {
			// A lone sample still shows: a zero-length segment draws as a dot with round caps.
			fmt.Fprintf(&line, "M%.1f %.1fh0.01", px, py)
			fmt.Fprintf(&area, "M%.1f %.1f", px, py)
			segStartX = px
			inSeg = true
		} else {
			fmt.Fprintf(&line, "L%.1f %.1f", px, py)
			fmt.Fprintf(&area, "L%.1f %.1f", px, py)
		}
		prevX, prevAt = px, p.At
	}
	closeSeg()
	c.Line, c.Area = line.String(), area.String()
	c.Empty = c.Line == ""

	for _, f := range []float64{0, 0.5, 1} {
		c.YTicks = append(c.YTicks, tick{Pos: y(yMax * f), Label: trimFloat(yMax * f)})
	}
	for t := firstTick(start, r.Tick, loc); !t.After(end); t = nextTick(t, r.Tick, loc) {
		c.XTicks = append(c.XTicks, tick{Pos: x(t), Label: t.In(loc).Format(r.Fmt)})
	}
	return c
}

// firstTick returns the first tick at or after start, aligned to local midnight so labels land on
// round times (00:00, 04:00, ...) and day ticks on midnights.
func firstTick(start time.Time, step time.Duration, loc *time.Location) time.Time {
	s := start.In(loc)
	t := time.Date(s.Year(), s.Month(), s.Day(), 0, 0, 0, 0, loc)
	for t.Before(start) {
		t = nextTick(t, step, loc)
	}
	return t
}

func nextTick(t time.Time, step time.Duration, loc *time.Location) time.Time {
	if step%(24*time.Hour) == 0 {
		// Day steps by calendar date, so DST changes don't drift the ticks off midnight.
		l := t.In(loc)
		return time.Date(l.Year(), l.Month(), l.Day()+int(step/(24*time.Hour)), 0, 0, 0, 0, loc)
	}
	return t.Add(step)
}

// Heatmap geometry: GitHub-style, one column per week, one row per weekday (Sunday first).
const (
	heatCellSize = 11
	heatGap      = 3
	heatLabelW   = 30
	heatHeaderH  = 16
	heatMinWeek  = 12
	heatMaxWeek  = 53
)

type heatCell struct {
	X, Y  int
	Level int // 0 (none) to 4 (most)
	Title string
}

type heatmap struct {
	W, H         int
	Size         int
	Cells        []heatCell
	MonthLabels  []tick
	DayLabels    []tick
	TotalMinutes int
	Weeks        int
}

// heatLevel buckets a day's online minutes into the 5 shades.
func heatLevel(minutes int) int {
	switch {
	case minutes <= 0:
		return 0
	case minutes < 30:
		return 1
	case minutes < 90:
		return 2
	case minutes < 180:
		return 3
	default:
		return 4
	}
}

// heatmapStart is the first day the heatmap shows: the Sunday starting the week that holds
// worldStart, but at least heatMinWeek and at most heatMaxWeek weeks back from today. It is
// exported to the handler so the query fetches exactly the shown range.
func heatmapStart(now, worldStart time.Time, loc *time.Location) (time.Time, int) {
	thisWeek := weekStart(now, loc)
	weeks := int(thisWeek.Sub(weekStart(worldStart, loc)).Hours()/(24*7)+0.5) + 1
	weeks = max(heatMinWeek, min(heatMaxWeek, weeks))
	l := thisWeek.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day()-7*(weeks-1), 0, 0, 0, 0, loc), weeks
}

func weekStart(t time.Time, loc *time.Location) time.Time {
	l := t.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day()-int(l.Weekday()), 0, 0, 0, 0, loc)
}

// buildHeatmap lays out online minutes per local day, from first (a Sunday) through today.
func buildHeatmap(hours []store.HourMinutes, first time.Time, weeks int, now time.Time, loc *time.Location) heatmap {
	perDay := map[time.Time]int{}
	total := 0
	for _, h := range hours {
		l := h.Hour.In(loc)
		day := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, loc)
		perDay[day] += h.Minutes
		total += h.Minutes
	}

	step := heatCellSize + heatGap
	hm := heatmap{
		W:     heatLabelW + weeks*step,
		H:     heatHeaderH + 7*step,
		Size:  heatCellSize,
		Weeks: weeks, TotalMinutes: total,
	}
	n := now.In(loc)
	today := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, loc)
	f := first.In(loc)
	lastLabelWeek := -10
	for w := 0; w < weeks; w++ {
		for d := 0; d < 7; d++ {
			day := time.Date(f.Year(), f.Month(), f.Day()+w*7+d, 0, 0, 0, 0, loc)
			if day.After(today) {
				continue
			}
			mins := perDay[day]
			title := day.Format("Mon, Jan 2") + ": "
			if mins > 0 {
				title += formatMinutes(mins) + " in the realm"
			} else {
				title += "not seen"
			}
			hm.Cells = append(hm.Cells, heatCell{
				X: heatLabelW + w*step, Y: heatHeaderH + d*step,
				Level: heatLevel(mins), Title: title,
			})
			// Label a month above the week its first day falls in, unless too close to the last.
			if day.Day() == 1 && w-lastLabelWeek >= 3 {
				hm.MonthLabels = append(hm.MonthLabels, tick{Pos: float64(heatLabelW + w*step), Label: day.Format("Jan")})
				lastLabelWeek = w
			}
		}
	}
	for _, d := range []struct {
		row   int
		label string
	}{{1, "Mon"}, {3, "Wed"}, {5, "Fri"}} {
		hm.DayLabels = append(hm.DayLabels, tick{Pos: float64(heatHeaderH + d.row*step + heatCellSize - 2), Label: d.label})
	}
	return hm
}
