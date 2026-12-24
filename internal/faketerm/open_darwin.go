package faketerm

import (
	"bytes"
	"os"
	"syscall"
	"unsafe"
)

func open() (main, sub *os.File, err error) {
	main, err = os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, nil, err
	}
	var name [128]byte
	err = ioctl(main, uintptr(syscall.TIOCPTYGRANT), nil)
	if err == nil {
		err = ioctl(main, uintptr(syscall.TIOCPTYUNLK), nil)
	}
	if err == nil {
		err = ioctl(main, uintptr(syscall.TIOCPTYGNAME), unsafe.Pointer(&name[0]))
	}
	if err == nil {
		sub, err = os.OpenFile(string(name[:bytes.IndexByte(name[:], 0)]), os.O_RDWR|syscall.O_NOCTTY, 0)
	}
	if err != nil {
		main.Close()
		return nil, nil, err
	}
	return main, sub, nil
}
