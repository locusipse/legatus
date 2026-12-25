//go:build darwin || linux

// Package faketerm runs a command of a test on a pseudo-terminal.
package faketerm

import (
	"encoding/binary"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// Terminal is a command running on a pseudo-terminal.
type Terminal struct {
	t    testing.TB
	cmd  *exec.Cmd
	main *os.File
	done chan struct{}
	err  error

	mu  sync.Mutex
	out strings.Builder
}

func ioctl(f *os.File, request uintptr, arg unsafe.Pointer) error {
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), request, uintptr(arg)); errno != 0 {
		return errno
	}
	return nil
}

// Start runs cmd on a terminal of 100 columns and 40 rows. It ends the
// process, by its own handle, when the test does.
func Start(t testing.TB, cmd *exec.Cmd) *Terminal {
	t.Helper()
	main, sub, err := open()
	if err != nil {
		t.Fatalf("open a pseudo-terminal: %v", err)
	}
	size := make([]byte, 8)
	binary.NativeEndian.PutUint16(size, 40)
	binary.NativeEndian.PutUint16(size[2:], 100)
	if err := ioctl(main, uintptr(syscall.TIOCSWINSZ), unsafe.Pointer(&size[0])); err != nil {
		t.Fatal(err)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = sub, sub, sub
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	sub.Close()
	x := &Terminal{t: t, cmd: cmd, main: main, done: make(chan struct{})}
	read := make(chan struct{})
	go func() {
		defer close(read)
		buf := make([]byte, 4096)
		for {
			n, err := main.Read(buf)
			x.mu.Lock()
			x.out.Write(buf[:n])
			x.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	go func() {
		x.err = cmd.Wait()
		select {
		case <-read:
		case <-time.After(time.Second):
		}
		close(x.done)
	}()
	t.Cleanup(func() {
		select {
		case <-x.done:
		default:
			_ = cmd.Process.Kill()
			<-x.done
		}
		main.Close()
	})
	return x
}

var escapes = regexp.MustCompile("\x1b\\[[0-9;?<>=]*[ -/]*[@-~]|\x1b\\][^\x07\x1b]*(\x07|\x1b\\\\)|\x1b[@-_]")

// Text is everything written so far, without escape sequences. A screen is
// drawn in parts, so look for words it writes whole.
func (x *Terminal) Text() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return escapes.ReplaceAllString(x.out.String(), "")
}

// Raw is everything written so far, as it was written.
func (x *Terminal) Raw() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.out.String()
}

// Signal signals the command, the process Start started.
func (x *Terminal) Signal(sig os.Signal) error { return x.cmd.Process.Signal(sig) }

// Wait waits for text to have been written.
func (x *Terminal) Wait(text string) {
	x.t.Helper()
	for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if strings.Contains(x.Text(), text) {
			return
		}
	}
	x.t.Fatalf("the terminal never showed %q:\n%s", text, x.Text())
}

// Send types keys, after the pause a prompt asks for before it takes them.
func (x *Terminal) Send(keys string) {
	x.t.Helper()
	time.Sleep(800 * time.Millisecond)
	if _, err := x.main.WriteString(keys); err != nil {
		x.t.Fatal(err)
	}
}

// Exit waits for the command to end and returns its exit code.
func (x *Terminal) Exit() int {
	x.t.Helper()
	select {
	case <-x.done:
		return x.cmd.ProcessState.ExitCode()
	case <-time.After(90 * time.Second):
		x.t.Fatalf("still running:\n%s", x.Text())
		return -1
	}
}
