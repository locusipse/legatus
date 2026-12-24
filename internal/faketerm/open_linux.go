package faketerm

import (
	"os"
	"strconv"
	"syscall"
	"unsafe"
)

func open() (main, sub *os.File, err error) {
	main, err = os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, nil, err
	}
	var unlock, number int32
	err = ioctl(main, uintptr(syscall.TIOCSPTLCK), unsafe.Pointer(&unlock))
	if err == nil {
		err = ioctl(main, uintptr(syscall.TIOCGPTN), unsafe.Pointer(&number))
	}
	if err == nil {
		sub, err = os.OpenFile("/dev/pts/"+strconv.Itoa(int(number)), os.O_RDWR|syscall.O_NOCTTY, 0)
	}
	if err != nil {
		main.Close()
		return nil, nil, err
	}
	return main, sub, nil
}
