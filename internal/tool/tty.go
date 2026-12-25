package tool

import (
	"context"
	"errors"
	"os"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// IsTerminal asks the system for the descriptor's terminal settings, which
// only a terminal has.
func IsTerminal(fd uintptr) bool {
	var t syscall.Termios
	return ioctl(fd, getTermios, &t) == 0
}

// SaveTerminal returns what puts the terminal's settings back as they are now.
// It does nothing for what is no terminal.
func SaveTerminal(fd uintptr) (restore func()) {
	var t syscall.Termios
	if ioctl(fd, getTermios, &t) != 0 {
		return func() {}
	}
	return func() { ioctl(fd, setTermios, &t) }
}

func ioctl(fd, request uintptr, t *syscall.Termios) syscall.Errno {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(unsafe.Pointer(t)))
	return errno
}

// AwaitEnter waits for the person to press Enter on the terminal fd, for the
// end of its input, for a signal of stop or for ctx. It leaves nothing reading
// the terminal, and puts its settings back. stopped says that a signal came.
//
// Ctrl-C and Ctrl-\ are read as keys, and count as Enter. As signals they would
// reach every listener of this process, each in its own time.
func AwaitEnter(ctx context.Context, fd uintptr, stop <-chan os.Signal) (stopped bool) {
	var t syscall.Termios
	if ioctl(fd, getTermios, &t) != 0 {
		return false
	}
	defer SaveTerminal(fd)()
	// A read returns after a tenth of a second with what there is.
	t.Lflag &^= syscall.ICANON | syscall.ISIG
	t.Cc[syscall.VMIN], t.Cc[syscall.VTIME] = 0, 1
	if ioctl(fd, setTermios, &t) != 0 {
		return false
	}
	var b [1]byte
	for {
		select {
		case <-ctx.Done():
			return false
		case <-stop:
			return true
		default:
		}
		start := time.Now()
		n, err := syscall.Read(int(fd), b[:])
		switch {
		case errors.Is(err, syscall.EINTR):
		case err != nil:
			return false
		case n == 1 && strings.IndexByte("\n\r\x03\x04\x1c", b[0]) >= 0:
			return false
		case n == 0 && time.Since(start) < 50*time.Millisecond:
			return false // the input ended: there was no wait
		}
	}
}
