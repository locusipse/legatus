// Package tool is what the code that works through the tools shares: running
// their commands and git, making a change that is not cut off by a signal, and
// wording text that a project or a repository gave.
package tool

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

// CommandWait is how long one command may take.
const CommandWait = time.Minute

// Run runs a command and returns what it wrote on stdout. Its error holds
// what it wrote on stderr.
func Run(ctx context.Context, stdin []byte, program string, args ...string) ([]byte, error) {
	return RunEnv(ctx, nil, stdin, program, args...)
}

// RunEnv is Run with env as the command's environment; nil is this process's.
func RunEnv(ctx context.Context, env []string, stdin []byte, program string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, CommandWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.WaitDelay = time.Second
	cmd.Env = env
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	if a, ok := ctx.Value(holdingKey{}).(*holding); ok {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.ExtraFiles = []*os.File{a.lock}
	}
	var errw bytes.Buffer
	cmd.Stderr = &errw
	out, err := cmd.Output()
	if err == nil {
		Tell(ctx, errw.String())
	}
	if err != nil {
		said := strings.TrimSpace(errw.String())
		if said == "" {
			said = err.Error()
		}
		return out, errors.New(said)
	}
	return out, nil
}

type tellingKey struct{}

// Telling has each command run under ctx that succeeds give tell the lines it
// wrote on stderr, which are otherwise dropped.
func Telling(ctx context.Context, tell func(line string)) context.Context {
	return context.WithValue(ctx, tellingKey{}, tell)
}

// Tell gives what Telling asked for the lines of stderr, for a command that is
// not run here.
func Tell(ctx context.Context, stderr string) {
	if tell, ok := ctx.Value(tellingKey{}).(func(string)); ok {
		for line := range strings.Lines(stderr) {
			tell(strings.TrimSpace(line))
		}
	}
}

// GitEnv is this process's environment without the GIT_ variables, which can
// point git at another repository. Those that say who commits and which
// configuration files are read stay.
func GitEnv() []string {
	var env []string
	for _, v := range os.Environ() {
		name, _, _ := strings.Cut(v, "=")
		if !strings.HasPrefix(name, "GIT_") || strings.HasPrefix(name, "GIT_AUTHOR_") || strings.HasPrefix(name, "GIT_COMMITTER_") ||
			name == "GIT_CONFIG_GLOBAL" || name == "GIT_CONFIG_NOSYSTEM" || name == "GIT_CONFIG_SYSTEM" {
			env = append(env, v)
		}
	}
	return env
}

// Git runs git in a folder with no hook and no signing, as forma does.
func Git(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := RunEnv(ctx, GitEnv(), nil, "git", append([]string{"-C", dir,
		"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
		"-c", "commit.gpgsign=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false"}, args...)...)
	if err != nil {
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return strings.TrimSpace(string(out)), nil
}

// GitRead runs a git command that only reads, in a repository that may
// configure anything: no program it names is started, nothing is fetched and
// no index is refreshed. No inherited variable can name another repository.
func GitRead(ctx context.Context, dir string, stdin []byte, args ...string) ([]byte, error) {
	env := append(GitEnv(), "LC_ALL=C", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	return RunEnv(ctx, env, stdin, "git", append([]string{"-C", dir, "--no-pager",
		"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "log.showSignature=false"}, args...)...)
}

// What the commands of a change in progress share: run gives each a process
// group of its own, so that a stop sent to this process does not end it half
// way, and the lock, so that the lock is held while it lives.
type holding struct {
	lock *os.File
	stop chan os.Signal
}

type holdingKey struct{}

// Stopped reports, once, that this process was asked to stop.
func Stopped(ctx context.Context) bool {
	a, ok := ctx.Value(holdingKey{}).(*holding)
	if !ok {
		return false
	}
	select {
	case <-a.stop:
		return true
	default:
		return false
	}
}

// Exclusive runs change while no other holder of the lock file does, so that
// what it reads stays true until it has written. An interrupt waits for its
// end.
func Exclusive(ctx context.Context, file string, change func(context.Context) error) error {
	held := make(chan os.Signal, 1)
	signal.Notify(held, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(held)

	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("lock %s: %w", lock.Name(), err)
	}
	a := &holding{lock, held}
	return change(context.WithValue(context.WithoutCancel(ctx), holdingKey{}, a))
}

// ErrLocked is what WaitFree gives when the lock is still held at its limit.
var ErrLocked = errors.New("the lock is held")

// WaitFree waits until no holder of the lock file does its change, at most
// limit, and holds nothing on return. It takes no signal, so that a stop ends
// the process as it would without the wait.
func WaitFree(ctx context.Context, file string, limit time.Duration) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	until := time.After(limit)
	for {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return fmt.Errorf("lock %s: %w", lock.Name(), err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-until:
			return ErrLocked
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// MaxName is how many bytes of a name are shown.
const MaxName = 200

// Plain reports whether a name is one line as it is, so that it is shown as
// what it is.
func Plain(name string) bool { return Line(name, MaxName) == name }

// Quoted is a name in quotes on one line.
func Quoted(name string) string { return strconv.Quote(Line(name, MaxName)) }

// Line makes text one line of at most max bytes, so that it cannot pose as
// other lines of what a person is shown.
func Line(text string, max int) string {
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	if len(text) <= max {
		return text
	}
	for max > 0 && !utf8.RuneStart(text[max]) {
		max--
	}
	return text[:max] + " [cut]"
}

// SameFile reports whether two paths name one file or folder that is there.
func SameFile(a, b string) bool {
	x, errx := os.Stat(a)
	y, erry := os.Stat(b)
	return errx == nil && erry == nil && os.SameFile(x, y)
}

// Digest names a value by its content.
func Digest(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err) // only plain values are given
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Random is a name no one else has.
func Random() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
