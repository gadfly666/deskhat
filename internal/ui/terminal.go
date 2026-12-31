package ui

import (
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// queryTimeout bounds the wait for a terminal that answers nothing. One that
// answers takes milliseconds, or a round trip over SSH.
const queryTimeout = 400 * time.Millisecond

var askTerminal = true

// DontAskTerminal stops deskhat from asking the terminal for its background,
// for runs that share it with other programs, such as git or a pager. They
// get the terminal's own colours.
func DontAskTerminal() { askTerminal = false }

// terminalPalette is decided once, the first time something is coloured.
var terminalPalette = sync.OnceValue(func() *palette {
	return choosePalette(os.Getenv, queryBackground)
})

func ioctl(fd int, req uintptr, arg unsafe.Pointer) error {
	for {
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), req, uintptr(arg))
		switch errno {
		case 0:
			return nil
		case syscall.EINTR:
		default:
			return errno
		}
	}
}

func isTerminal(fd int) bool {
	var t syscall.Termios
	return ioctl(fd, getTermios, unsafe.Pointer(&t)) == nil
}

func columns(fd int) int {
	var size struct{ rows, cols, x, y uint16 }
	if ioctl(fd, syscall.TIOCGWINSZ, unsafe.Pointer(&size)) != nil {
		return 0
	}
	return int(size.cols)
}

// queryBackground asks the terminal for its background colour (OSC 11). A
// request for its attributes follows, which every terminal answers, so one
// that doesn't know OSC 11 is noticed without waiting for the timeout.
func queryBackground() (light, ok bool) {
	if !askTerminal {
		return false, false
	}
	fd, err := syscall.Open("/dev/tty", syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return false, false
	}
	defer syscall.Close(fd)

	// In the background, touching the terminal would stop the process.
	var group int32
	if ioctl(fd, syscall.TIOCGPGRP, unsafe.Pointer(&group)) != nil || int(group) != syscall.Getpgrp() {
		return false, false
	}
	var old syscall.Termios
	if ioctl(fd, getTermios, unsafe.Pointer(&old)) != nil {
		return false, false
	}
	raw := old
	raw.Lflag &^= syscall.ECHO | syscall.ICANON | syscall.ISIG
	raw.Cc[syscall.VMIN] = 0
	raw.Cc[syscall.VTIME] = 1 // tenths of a second
	if ioctl(fd, setTermios, unsafe.Pointer(&raw)) != nil {
		return false, false
	}
	defer ioctl(fd, setTermios, unsafe.Pointer(&old))

	if _, err := syscall.Write(fd, []byte("\x1b]11;?\x07\x1b[c")); err != nil {
		return false, false
	}
	var answer strings.Builder
	buf := make([]byte, 256)
	for deadline := time.Now().Add(queryTimeout); time.Now().Before(deadline); {
		n, err := syscall.Read(fd, buf)
		if err != nil && err != syscall.EINTR {
			break
		}
		if n > 0 {
			answer.Write(buf[:n])
			if attributesAnswered(answer.String()) {
				break
			}
		}
	}
	return parseBackground(answer.String())
}

// attributesAnswered reports whether s holds a whole "\x1b[?...c" answer.
func attributesAnswered(s string) bool {
	_, rest, ok := strings.Cut(s, "\x1b[?")
	return ok && strings.Contains(rest, "c")
}
