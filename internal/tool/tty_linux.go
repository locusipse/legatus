package tool

import "syscall"

const (
	getTermios = syscall.TCGETS
	setTermios = syscall.TCSETS
)

// FlushInput throws away what was typed at the terminal fd and not yet read.
func FlushInput(fd uintptr) error {
	const tcflsh, tciflush = 0x540B, 0
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, tcflsh, tciflush); errno != 0 {
		return errno
	}
	return nil
}
