package ui

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func plain(width int) (*Printer, *bytes.Buffer) {
	var b bytes.Buffer
	return &Printer{w: &b, width: width, paint: func() *palette { return nil }}, &b
}

func TestWrapKeepsCommandsWhole(t *testing.T) {
	p, b := plain(30)
	p.Warn("the shims are not first on PATH here", "Open a new shell, or run "+Code("export PATH=/a/very/long/path to/shims")+".\n1. a numbered step that is long enough to wrap")
	want := `! The shims are not first on
  PATH here
  Open a new shell, or run
  export PATH=/a/very/long/path to/shims.
  1. a numbered step that is
     long enough to wrap
`
	if b.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", b, want)
	}
}

func TestNoWrappingWithoutATerminal(t *testing.T) {
	var b bytes.Buffer
	long := strings.Repeat("word ", 60) + "end"
	New(&b).Done(long, "")
	if got := b.String(); strings.Count(got, "\n") != 1 || strings.Contains(got, "\x1b") {
		t.Errorf("piped output was wrapped or coloured: %q", got)
	}
}

func TestDevNullIsNotATerminal(t *testing.T) {
	f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if New(f).Terminal() {
		t.Error("/dev/null was taken for a terminal")
	}
}

func TestColourAndControlCharacters(t *testing.T) {
	var b bytes.Buffer
	p := &Printer{w: &b, paint: func() *palette { return themed(darkTheme, true) }}
	p.Text("run " + Code("deskhat list") + " \x1b[31mred\x07")
	if want := "run \x1b[38;2;143;176;255mdeskhat list\x1b[0m [31mred\n"; b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}
}

func TestSpin(t *testing.T) {
	p, b := plain(20)
	p.Spin(Muted("Waiting."))()
	if want := "- Waiting.\n"; b.String() != want {
		t.Errorf("without a terminal: got %q, want %q", b.String(), want)
	}

	p, b = plain(20)
	p.redraw = true
	stop := p.Spin("Waiting for a very long time.")
	time.Sleep(3 * spinInterval)
	stop()
	stop() // harmless
	got := b.String()
	if !strings.HasPrefix(got, "\r⣾ Waiting for a ver\r⣽ ") || !strings.HasSuffix(got, "\r\x1b[K") || strings.Contains(got, "\n") {
		t.Errorf("on a terminal: %q", got)
	}
}

func TestTableAlignsStyledCells(t *testing.T) {
	p, b := plain(0)
	p.Table([]string{"A", "B"}, [][]string{{Band(0, "/a b"), "x"}, {"/c", "y"}})
	if want := "A     B\n/a b  x\n/c    y\n"; b.String() != want {
		t.Errorf("got:\n%s", b)
	}
}

func TestExplain(t *testing.T) {
	sentinel := errors.New("sentinel")
	p := &Problem{Err: sentinel, Head: "it is locked", Body: "Unlock it.", Text: "it is locked; unlock it"}
	err := fmt.Errorf("storing the token: %w", p)
	head, body := Explain(err)
	if head != "storing the token: it is locked" || body != "Unlock it." {
		t.Errorf("head %q, body %q", head, body)
	}
	if err.Error() != "storing the token: it is locked; unlock it" || !errors.Is(err, sentinel) {
		t.Errorf("plain text or chain lost: %v", err)
	}
	out, b := plain(0)
	out.Fail(errors.Join(errors.New("one"), Under("two", p)))
	if want := "X One\nX Two\n  It is locked\n  Unlock it.\n"; b.String() != want {
		t.Errorf("got:\n%s", b)
	}
}

func TestChoosePalette(t *testing.T) {
	answer := func(light, ok bool) func() (bool, bool) { return func() (bool, bool) { return light, ok } }
	cases := []struct {
		name, term, colorterm string
		light, ok             bool
		want                  string // accent
	}{
		{"dark, exact", "xterm-256color", "truecolor", false, true, "\x1b[38;2;143;176;255m"},
		{"light, exact", "xterm-256color", "truecolor", true, true, "\x1b[38;2;47;95;222m"},
		{"dark, 256", "xterm-256color", "", false, true, "\x1b[38;5;111m"},
		{"no answer", "xterm-256color", "truecolor", false, false, "\x1b[36m"},
		{"16 colours", "xterm", "", false, true, "\x1b[36m"},
	}
	for _, c := range cases {
		env := map[string]string{"TERM": c.term, "COLORTERM": c.colorterm}
		got := choosePalette(func(k string) string { return env[k] }, answer(c.light, c.ok))
		if got[Accent] != c.want {
			t.Errorf("%s: accent %q, want %q", c.name, got[Accent], c.want)
		}
	}
}

func TestWantColour(t *testing.T) {
	for _, c := range []struct {
		term, noColour string
		want           bool
	}{{"xterm", "", true}, {"xterm", "1", false}, {"dumb", "", false}, {"", "", false}} {
		env := map[string]string{"TERM": c.term, "NO_COLOR": c.noColour}
		if got := wantColour(func(k string) string { return env[k] }); got != c.want {
			t.Errorf("TERM=%q NO_COLOR=%q: %v", c.term, c.noColour, got)
		}
	}
}

func TestParseBackground(t *testing.T) {
	for in, want := range map[string][2]bool{
		"\x1b]11;rgb:1111/1313/1818\x07\x1b[?1;2c":   {false, true},
		"\x1b]11;rgb:ffff/ffff/ffff\x1b\\\x1b[?62;c": {true, true},
		"\x1b]11;rgb:e9/ec/f1\x07":                   {true, true},
		"\x1b[?1;2c":                                 {false, false},
		"\x1b]11;rgb:zz/00/00\x07":                   {false, false},
		"\x1b]11;rgb:ffff/ff":                        {false, false},
	} {
		if light, ok := parseBackground(in); light != want[0] || ok != want[1] {
			t.Errorf("%q: light %v, ok %v", in, light, ok)
		}
	}
}

// The colours in Go are a copy of assets/theme.json, which can't be embedded
// from this folder.
func TestThemeMatchesTheAsset(t *testing.T) {
	b, err := os.ReadFile("../../assets/theme.json")
	if err != nil {
		t.Fatal(err)
	}
	type colours struct {
		Accent, Danger, TextMuted string
		WorkspaceBands            [4]string
	}
	var asset struct{ Light, Dark colours }
	if err := json.Unmarshal(b, &asset); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		file colours
		code themeColours
	}{"light": {asset.Light, lightTheme}, "dark": {asset.Dark, darkTheme}} {
		if got := (themeColours{c.file.Accent, c.file.Danger, c.file.TextMuted, c.file.WorkspaceBands}); got != c.code {
			t.Errorf("%s: theme.json has %+v, the code %+v", name, got, c.code)
		}
	}
}
