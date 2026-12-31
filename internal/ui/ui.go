// Package ui prints deskhat's text for people: short lines led by a symbol,
// details indented below, wrapped between words, in the colours of the
// Hatband theme (assets/theme.json).
//
// Text carries its styling as markup made by Code, Path, Bold, Muted and
// Band. A Printer turns the markup into colours, or drops it when its writer
// isn't a terminal that shows them.
package ui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Role is what a piece of text is, which decides its colour.
type Role byte

const (
	Plain   Role = iota
	Accent       // commands, URLs, login codes
	Success      // the done symbol
	Warning      // the warning symbol
	Danger       // the error symbol
	Dim          // hints, table headings
	Strong       // bold, in the terminal's own colour
	Literal      // the terminal's own colour, but never split
	Band0        // workspace bands
	Band1
	Band2
	Band3
	roleCount
)

const (
	spanStart = '\x0e' // followed by one rune, the role
	spanEnd   = '\x0f'
	roleBase  = 'A'

	maxWidth = 80
	minWidth = 20
)

func span(r Role, s string) string {
	return string(spanStart) + string(rune(roleBase+rune(r))) + s + string(spanEnd)
}

// Code marks a command, URL or login code. It is never split across lines.
func Code(s string) string { return span(Accent, s) }

// Path marks a path or other value that is never split across lines.
func Path(s string) string { return span(Literal, s) }

// Bold marks emphasised text.
func Bold(s string) string { return span(Strong, s) }

// Muted marks text of lesser importance.
func Muted(s string) string { return span(Dim, s) }

// Band marks the i-th workspace; the theme's four bands take turns.
func Band(i int, s string) string { return span(Band0+Role(i%4), s) }

// unsplittable roles keep their spaces: a command or path stays on one line.
func (r Role) unsplittable() bool {
	return r == Accent || r == Literal || r >= Band0
}

// Strip removes the markup.
func Strip(s string) string {
	var b strings.Builder
	for _, line := range strings.SplitAfter(s, "\n") {
		text, nl := strings.CutSuffix(line, "\n")
		for _, p := range parse(text) {
			b.WriteString(p.text)
		}
		if nl {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// Problem is an error with a headline and, below it, how to fix it. Both may
// hold markup.
type Problem struct {
	Head string
	Body string
	// Text is the error in one plain line, for JSON output and for wrapping
	// in other errors; Head when empty.
	Text string
	Err  error // what errors.Is sees; may be nil
}

func (p *Problem) Error() string {
	if p.Text != "" {
		return p.Text
	}
	return Strip(p.Head)
}

func (p *Problem) Unwrap() error { return p.Err }

// Explain splits an error into a headline and the details below it. An error
// that wraps a Problem keeps its own words around the Problem's headline.
func Explain(err error) (head, body string) {
	var p *Problem
	if !errors.As(err, &p) {
		return err.Error(), ""
	}
	if err == error(p) {
		return p.Head, p.Body
	}
	return strings.Replace(err.Error(), p.Error(), p.Head, 1), p.Body
}

// Under puts err below a headline of its own.
func Under(head string, err error) *Problem {
	h, b := Explain(err)
	return &Problem{Head: head, Body: Lines(sentence(h), b), Text: Strip(head) + ": " + err.Error(), Err: err}
}

// Lines joins the non-empty parts of a message, one below the other.
func Lines(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), "\n")
}

// names start sentences in lower case.
var names = map[string]bool{
	"deskhat": true, "gh": true, "glab": true, "git": true, "security": true, "secret-tool": true, "busctl": true,
}

// sentence capitalises the first word of an error unless it is a name, a
// host or a path.
func sentence(s string) string {
	word, _, _ := strings.Cut(s, " ")
	if word == "" || names[word] {
		return s
	}
	for _, r := range word {
		if r < 'a' || r > 'z' {
			return s
		}
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// Printer writes styled text to one writer.
type Printer struct {
	w      io.Writer
	tty    bool
	redraw bool            // a terminal that can rewrite its current line
	width  int             // columns to wrap at; 0 for no wrapping
	paint  func() *palette // nil palette for no colour; asked for on first use
}

// New makes a printer for w. Colour and wrapping are only for terminals.
func New(w io.Writer) *Printer {
	p := &Printer{w: w, paint: func() *palette { return nil }}
	f, ok := w.(*os.File)
	if !ok || !isTerminal(int(f.Fd())) {
		return p
	}
	p.tty = true
	term := os.Getenv("TERM")
	p.redraw = term != "" && term != "dumb"
	p.width = maxWidth
	if cols := columns(int(f.Fd())); cols > 0 {
		p.width = max(minWidth, min(cols, maxWidth))
	}
	if wantColour(os.Getenv) {
		p.paint = terminalPalette
	}
	return p
}

// Terminal reports whether the printer writes to a terminal.
func (p *Printer) Terminal() bool { return p.tty }

// Done reports something finished, with optional details below.
func (p *Printer) Done(head, body string) { p.entry(Success, "✓", 0, head, body) }

// Warn reports something to look at that didn't stop the command.
func (p *Printer) Warn(head, body string) { p.entry(Warning, "!", 0, head, body) }

// Info reports a neutral fact.
func (p *Printer) Info(head, body string) { p.entry(Dim, "-", 0, head, body) }

// Fail reports an error; joined errors are reported one by one.
func (p *Printer) Fail(err error) {
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		all := j.Unwrap()
		if errors.Join(all...).Error() == err.Error() { // not an fmt.Errorf with words of its own
			for _, e := range all {
				p.Fail(e)
			}
			return
		}
	}
	head, body := Explain(err)
	p.entry(Danger, "X", 0, head, body)
}

// Item reports one entry of a list, indented, by its status.
func (p *Printer) Item(status, head, body string) {
	switch status {
	case "ok":
		p.entry(Success, "✓", 2, head, body)
	case "warn":
		p.entry(Warning, "!", 2, head, body)
	case "fail":
		p.entry(Danger, "X", 2, head, body)
	default:
		p.entry(Dim, "-", 2, head, body)
	}
}

func (p *Printer) entry(role Role, symbol string, indent int, head, body string) {
	pad := strings.Repeat(" ", indent)
	out := p.wrap(pad+p.colour(role, symbol)+" ", indent+2, sentence(head))
	if body != "" {
		if strings.Contains(body, "\n\n") {
			out += "\n"
		}
		out += p.format(indent+2, body)
	}
	io.WriteString(p.w, out)
}

// Text prints lines of text. A line's own indent, and the marker of a
// numbered or "- " list, also indent the lines it wraps to.
func (p *Printer) Text(text string) { io.WriteString(p.w, p.format(0, text)) }

// Ask prints a question and leaves the cursor after it.
func (p *Printer) Ask(question string) {
	io.WriteString(p.w, strings.TrimSuffix(p.wrap(p.colour(Accent, "?")+" ", 2, question), "\n")+" ")
}

const spinInterval = 100 * time.Millisecond

var spinFrames = []string{"⣾", "⣽", "⣻", "⢿", "⡿", "⣟", "⣯", "⣷"}

// Spin shows a turning icon before a one-line message until stop is called,
// which clears the line. Where a line can't be redrawn, it prints the message
// once instead.
func (p *Printer) Spin(message string) (stop func()) {
	if !p.redraw {
		p.Info(message, "")
		return func() {}
	}
	// A line that wraps can't be redrawn in place, so it is cut to fit.
	if rs := []rune(Strip(message)); len(rs) > p.width-3 {
		message = string(rs[:p.width-3])
	}
	draw := func(frame int) {
		icon := spinFrames[frame%len(spinFrames)]
		fmt.Fprintf(p.w, "\r%s %s", p.colour(Accent, icon), p.line(message))
	}
	draw(0)
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(spinInterval)
		defer t.Stop()
		for frame := 1; ; frame++ {
			select {
			case <-quit:
				io.WriteString(p.w, "\r\x1b[K")
				return
			case <-t.C:
				draw(frame)
			}
		}
	}()
	return sync.OnceFunc(func() {
		close(quit)
		<-done
	})
}

// Rows prints label and description pairs in two columns, descriptions
// wrapped within theirs.
func (p *Printer) Rows(rows [][2]string) {
	col := 0
	for _, r := range rows {
		col = max(col, 2+textWidth(r[0])+2)
	}
	for _, r := range rows {
		left := "  " + p.line(r[0]) + strings.Repeat(" ", col-2-textWidth(r[0]))
		io.WriteString(p.w, p.wrap(left, col, r[1]))
	}
}

// Table prints aligned columns under muted headings, never wrapped.
func (p *Printer) Table(head []string, rows [][]string) {
	width := make([]int, len(head))
	headings := make([]string, len(head))
	for i, h := range head {
		headings[i] = Muted(h)
	}
	all := append([][]string{headings}, rows...)
	for _, r := range all {
		for i, c := range r {
			width[i] = max(width[i], textWidth(c))
		}
	}
	for _, r := range all {
		var b strings.Builder
		for i, c := range r {
			b.WriteString(p.line(c))
			if i < len(r)-1 {
				b.WriteString(strings.Repeat(" ", width[i]-textWidth(c)+2))
			}
		}
		fmt.Fprintln(p.w, b.String())
	}
}

func (p *Printer) format(indent int, text string) string {
	var b strings.Builder
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		rest := strings.TrimLeft(line, " ")
		if rest == "" {
			b.WriteByte('\n')
			continue
		}
		lead := indent + len(line) - len(rest)
		prefix := strings.Repeat(" ", lead)
		if m := marker(rest); m != "" {
			prefix += m
			rest = rest[len(m):]
		}
		b.WriteString(p.wrap(prefix, len(prefix), rest))
	}
	return b.String()
}

// marker is the "1. " or "- " that starts a list line, if any.
func marker(s string) string {
	if strings.HasPrefix(s, "- ") {
		return "- "
	}
	n := strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' })
	if n > 0 && strings.HasPrefix(s[n:], ". ") {
		return s[:n+2]
	}
	return ""
}

// wrap writes text after prefix, which is hang columns wide, breaking
// between words and indenting the following lines by hang.
func (p *Printer) wrap(prefix string, hang int, text string) string {
	var b strings.Builder
	b.WriteString(prefix)
	col, first := hang, true
	for _, word := range words(parse(text)) {
		n := 0
		for _, pc := range word {
			n += utf8.RuneCountInString(pc.text)
		}
		switch {
		case first:
		case p.width > 0 && col+1+n > p.width:
			b.WriteString("\n" + strings.Repeat(" ", hang))
			col = hang
		default:
			b.WriteByte(' ')
			col++
		}
		first = false
		for _, pc := range word {
			b.WriteString(p.colour(pc.role, pc.text))
		}
		col += n
	}
	b.WriteByte('\n')
	return b.String()
}

// line renders one line of markup with its spacing kept.
func (p *Printer) line(text string) string {
	var b strings.Builder
	for _, pc := range parse(text) {
		b.WriteString(p.colour(pc.role, pc.text))
	}
	return b.String()
}

func (p *Printer) colour(r Role, s string) string {
	if r == Plain || r == Literal || s == "" {
		return s
	}
	pal := p.paint()
	if pal == nil {
		return s
	}
	return pal[r] + s + "\x1b[0m"
}

type piece struct {
	role Role
	text string
}

// parse splits one line of markup into pieces. Control characters are
// dropped, so text from a service can't drive the terminal.
func parse(s string) []piece {
	var out []piece
	var b strings.Builder
	role := Plain
	flush := func() {
		if b.Len() > 0 {
			out = append(out, piece{role, b.String()})
			b.Reset()
		}
	}
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		switch r := rs[i]; {
		case r == spanStart && i+1 < len(rs) && rs[i+1] >= roleBase && rs[i+1] < roleBase+rune(roleCount):
			flush()
			i++
			role = Role(rs[i] - roleBase)
		case r == spanEnd:
			flush()
			role = Plain
		case r == '\n' || r == '\t':
			b.WriteByte(' ')
		case unicode.IsControl(r):
		default:
			b.WriteRune(r)
		}
	}
	flush()
	return out
}

func textWidth(s string) int {
	n := 0
	for _, p := range parse(s) {
		n += utf8.RuneCountInString(p.text)
	}
	return n
}

// words groups pieces into words: runs with no space between them, where the
// spaces of an unsplittable piece don't count.
func words(pieces []piece) [][]piece {
	var out [][]piece
	var cur []piece
	end := func() {
		if len(cur) > 0 {
			out = append(out, cur)
			cur = nil
		}
	}
	for _, p := range pieces {
		if p.role.unsplittable() {
			cur = append(cur, p)
			continue
		}
		for i, part := range strings.Split(p.text, " ") {
			if i > 0 {
				end()
			}
			if part != "" {
				cur = append(cur, piece{p.role, part})
			}
		}
	}
	end()
	return out
}
