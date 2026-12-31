package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// silent is a terminal that shows what it is sent and never answers a question,
// as a serial console or a recorder may be.
type silent struct {
	f    *os.File
	mu   sync.Mutex
	seen strings.Builder
}

func (s *silent) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seen.String()
}

func startOnSilentTerminal(t *testing.T, cmd *exec.Cmd) *silent {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminals here: %v", err)
	}
	t.Cleanup(func() { master.Close() })
	if err := unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 40, Col: 120})
	tty, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer tty.Close()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill() })
	s := &silent{f: master}
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := master.Read(b)
			s.mu.Lock()
			s.seen.Write(b[:n])
			s.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return s
}

func (s *silent) shows(t *testing.T, what string) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if strings.Contains(s.String(), what) {
			return
		}
	}
	t.Fatalf("never showed %q: %q", what, s.String())
}

func asks(out string) bool {
	return strings.Contains(out, "\x1b]11;?") || strings.Contains(out, "\x1b]10;?") || strings.Contains(out, "\x1b[6n")
}

// Bubble Tea v1 asked every terminal for its colours as the program started, and
// waited five seconds for one that didn't answer. v2 asks nothing until the view
// is opened, and then doesn't wait for the answers.
func TestNothingAsksTheTerminalAQuestion(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "code-pantry")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	// Not the test's own environment: the library never asks when CI is set.
	env := []string{"PATH=/usr/bin:/bin", "HOME=" + dir, "TERM=xterm-256color"}

	t.Run("a printed command", func(t *testing.T) {
		cmd := exec.Command(bin, "version")
		cmd.Env = env
		start := time.Now()
		term := startOnSilentTerminal(t, cmd)
		term.shows(t, "code-pantry dev")
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
		if took := time.Since(start); took > 4*time.Second {
			t.Errorf("took %s", took)
		}
		if out := term.String(); strings.Contains(out, "\x1b") {
			t.Errorf("sent the terminal more than its answer: %q", out)
		}
	})

	t.Run("without colours", func(t *testing.T) {
		cmd := exec.Command(bin, "-base", filepath.Join(dir, "pantry"), "-config", filepath.Join(dir, "settings.yaml"),
			"-inventory", filepath.Join(dir, "none.yaml"))
		cmd.Env = append(env, "NO_COLOR=yes")
		term := startOnSilentTerminal(t, cmd)
		term.shows(t, "READY.")
		term.f.WriteString("q")
		term.shows(t, "SYSTEM HALTED")
		if out := term.String(); regexp.MustCompile(`\x1b\[([0-9;]*;)?([34]8;[25];[0-9]+|([349]|10)[0-7])(;[0-9;]*)?m`).MatchString(out) {
			t.Errorf("NO_COLOR is set: %.300q", out)
		}
	})

	t.Run("the interactive view", func(t *testing.T) {
		cmd := exec.Command(bin, "-base", filepath.Join(dir, "pantry"), "-config", filepath.Join(dir, "settings.yaml"),
			"-inventory", filepath.Join(dir, "none.yaml"))
		cmd.Env = env
		term := startOnSilentTerminal(t, cmd)
		term.shows(t, "READY.")
		term.f.WriteString("q")
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
		out := term.String()
		if asks(out) {
			t.Errorf("asked the terminal a question: %.200q", out)
		}
		if !strings.Contains(out, "\x1b[38;5;") && !strings.Contains(out, ";38;5;") {
			t.Errorf("the view has lost its colours: %.400q", out)
		}
	})
}
