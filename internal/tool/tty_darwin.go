package tool

import (
	"syscall"
	"unsafe"
)

const (
	getTermios = syscall.TIOCGETA
	setTermios = syscall.TIOCSETA
)

// FlushInput throws away what was typed at the terminal fd and not yet read.
func FlushInput(fd uintptr) error {
	input := int32(1) // FREAD
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TIOCFLUSH, uintptr(unsafe.Pointer(&input))); errno != 0 {
		return errno
	}
	return nil
}
