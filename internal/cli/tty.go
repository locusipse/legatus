package cli

import (
	"syscall"
	"unsafe"
)

// isTerminal asks the system for the descriptor's terminal settings, which
// only a terminal has.
func isTerminal(fd uintptr) bool {
	var t syscall.Termios
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(getTermios), uintptr(unsafe.Pointer(&t)))
	return errno == 0
}
