package ui

import (
	"fmt"
	"strconv"
	"strings"
)

// palette holds the escape sequence that starts each role.
type palette [roleCount]string

// themeColours are the Hatband colours a terminal can show, by role. They
// match assets/theme.json, which a test checks. Hatband has no success or
// warning colour, so those borrow the teal and amber workspace bands.
type themeColours struct {
	accent, danger, muted string
	bands                 [4]string
}

var (
	lightTheme = themeColours{
		accent: "#2F5FDE", danger: "#B3261E", muted: "#5A6070",
		bands: [4]string{"#2F5FDE", "#E0A11B", "#12857A", "#B83A7C"},
	}
	darkTheme = themeColours{
		accent: "#8FB0FF", danger: "#FFB4A9", muted: "#A9AFBD",
		bands: [4]string{"#8FB0FF", "#F2C14E", "#4FC7B8", "#F08CBF"},
	}
)

// ownColours uses the terminal's own 16 colours, which suit any background.
var ownColours = palette{
	Accent: sgr("36"), Success: sgr("32"), Warning: sgr("33"), Danger: sgr("31"),
	Dim: sgr("2"), Strong: sgr("1"),
	Band0: sgr("36"), Band1: sgr("33"), Band2: sgr("32"), Band3: sgr("35"),
}

func sgr(code string) string { return "\x1b[" + code + "m" }

// themed is the palette for a theme, exact or in the nearest of 256 colours.
func themed(t themeColours, exact bool) *palette {
	c := func(hex string) string { return foreground(hex, exact) }
	return &palette{
		Accent: c(t.accent), Success: c(t.bands[2]), Warning: c(t.bands[1]), Danger: c(t.danger),
		Dim: c(t.muted), Strong: sgr("1"),
		Band0: c(t.bands[0]), Band1: c(t.bands[1]), Band2: c(t.bands[2]), Band3: c(t.bands[3]),
	}
}

func foreground(hex string, exact bool) string {
	v, _ := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 32)
	r, g, b := int(v>>16), int(v>>8&0xff), int(v&0xff)
	if exact {
		return sgr(fmt.Sprintf("38;2;%d;%d;%d", r, g, b))
	}
	return sgr(fmt.Sprintf("38;5;%d", nearest256(r, g, b)))
}

// nearest256 is the closest colour of the 6x6x6 cube and the grey ramp. The
// first 16 are left out: terminals redefine them.
func nearest256(r, g, b int) int {
	level := func(i int) int {
		if i == 0 {
			return 0
		}
		return 55 + 40*i
	}
	best, bestDist := 0, 1<<30
	for i := 16; i < 256; i++ {
		var cr, cg, cb int
		if i < 232 {
			n := i - 16
			cr, cg, cb = level(n/36), level(n/6%6), level(n%6)
		} else {
			cr = 8 + 10*(i-232)
			cg, cb = cr, cr
		}
		d := (r-cr)*(r-cr) + (g-cg)*(g-cg) + (b-cb)*(b-cb)
		if d < bestDist {
			best, bestDist = i, d
		}
	}
	return best
}

func wantColour(getenv func(string) string) bool {
	term := getenv("TERM")
	return getenv("NO_COLOR") == "" && term != "" && term != "dumb"
}

// choosePalette picks the colours for a terminal. background is asked for
// only when the answer matters; ok is false when the terminal doesn't say.
func choosePalette(getenv func(string) string, background func() (light, ok bool)) *palette {
	term, colorterm := getenv("TERM"), getenv("COLORTERM")
	exact := colorterm == "truecolor" || colorterm == "24bit" || strings.HasSuffix(term, "-direct")
	if !exact && !strings.Contains(term, "256color") {
		return &ownColours
	}
	light, ok := background()
	switch {
	case !ok:
		return &ownColours
	case light:
		return themed(lightTheme, exact)
	default:
		return themed(darkTheme, exact)
	}
}

// parseBackground reads the answer to an OSC 11 query, such as
// "\x1b]11;rgb:1111/1313/1818\x07".
func parseBackground(answer string) (light, ok bool) {
	_, rest, found := strings.Cut(answer, "]11;rgb:")
	if !found {
		return false, false
	}
	if i := strings.IndexAny(rest, "\x07\x1b"); i >= 0 {
		rest = rest[:i]
	} else {
		return false, false
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 3 {
		return false, false
	}
	var c [3]float64
	for i, p := range parts {
		v, err := strconv.ParseUint(p, 16, 16)
		if err != nil {
			return false, false
		}
		c[i] = float64(v) / float64(uint64(1)<<(4*len(p))-1)
	}
	return 0.299*c[0]+0.587*c[1]+0.114*c[2] > 0.5, true
}
