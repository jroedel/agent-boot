package tmux_test

// These run a real tmux, on a socket of their own in a temporary directory,
// and are skipped where tmux isn't installed. Nothing here touches another
// tmux server.

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jroedel/agent-boot/foundation/tmux"
)

func server(t *testing.T) tmux.Server {
	t.Helper()

	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux isn't installed")
	}

	// A socket path must be short (108 bytes), and t.TempDir can be long.
	dir, err := os.MkdirTemp("", "abtmux")
	if err != nil {
		t.Fatal(err)
	}

	s := tmux.Server{Socket: filepath.Join(dir, "s")}

	args := s.ServerArgs(path)
	cmd := exec.Command(args[0], args[1:]...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = os.RemoveAll(dir)
	})

	waitFor(t, func() bool { return s.Up(t.Context()) })

	return s
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()

	for range 100 {
		if ok() {
			return
		}

		time.Sleep(50 * time.Millisecond)
	}

	t.Fatal("timed out")
}

func TestAWindowRunsItsCommandWithoutAShell(t *testing.T) {
	s := server(t)
	ctx := t.Context()

	if s.HasSession(ctx) {
		t.Fatal("a fresh server already has the session")
	}

	dir := t.TempDir()

	// $HOME stays literal: no shell expands it.
	w, err := s.NewWindow(ctx, "one", dir, []string{"sh", "-c", `echo "in $(pwd) as" "$0"; sleep 30`, "$HOME"})
	if err != nil {
		t.Fatal(err)
	}

	if !strings.HasPrefix(w.ID, "@") || w.PID <= 0 {
		t.Errorf("window = %+v", w)
	}

	waitFor(t, func() bool {
		screen, _ := s.Screen(ctx, w.ID)
		return strings.Contains(screen, "in "+dir+" as $HOME")
	})

	if st := s.WindowState(ctx, w.ID); !st.Open || st.Dead {
		t.Errorf("state = %+v", st)
	}

	// A second window joins the same session.
	w2, err := s.NewWindow(ctx, "two", dir, []string{"sleep", "30"})
	if err != nil || w2.ID == w.ID {
		t.Fatalf("second window: %+v, %v", w2, err)
	}

	if err := s.Kill(ctx, w.ID); err != nil {
		t.Fatal(err)
	}

	if st := s.WindowState(ctx, w.ID); st.Open {
		t.Error("a killed window is still open")
	}
}

func TestAFailedCommandLeavesItsOutputToRead(t *testing.T) {
	s := server(t)
	ctx := t.Context()

	w, err := s.NewWindow(ctx, "bad", t.TempDir(), []string{"sh", "-c", "echo it went wrong; exit 3"})
	if err != nil {
		t.Fatal(err)
	}

	waitFor(t, func() bool { return s.WindowState(ctx, w.ID).Dead })

	if st := s.WindowState(ctx, w.ID); st.Status != "status 3" {
		t.Errorf("state = %+v", st)
	}

	tail, _ := s.Tail(ctx, w.ID, 50)
	if !strings.Contains(tail, "it went wrong") {
		t.Errorf("tail = %q", tail)
	}
}

func TestKeysReachTheWindow(t *testing.T) {
	s := server(t)
	ctx := t.Context()

	w, err := s.NewWindow(ctx, "cat", t.TempDir(), []string{"cat"})
	if err != nil {
		t.Fatal(err)
	}

	if err := s.Send(ctx, w.ID, "hello", "Enter"); err != nil {
		t.Fatal(err)
	}

	waitFor(t, func() bool {
		screen, _ := s.Screen(ctx, w.ID)
		return strings.Count(screen, "hello") == 2 // typed, and echoed back by cat
	})
}

func TestAnArgumentTmuxWouldSplitIsRefused(t *testing.T) {
	s := tmux.Server{Socket: "/nonexistent/s"}

	_, err := s.NewWindow(context.Background(), "x", "/", []string{"echo", "a;"})
	if !errors.Is(err, tmux.ErrUnsafeArgument) {
		t.Errorf("err = %v", err)
	}
}

// An opening prompt can be 8 KiB of text over several lines; tmux carries
// a command in one message of at most 16 KiB.
func TestALongMultiLineArgumentArrivesWhole(t *testing.T) {
	s := server(t)
	ctx := t.Context()

	arg := strings.Repeat("line of a long prompt, with $dollars and \"quotes\"\n", 160) // ~8 KiB
	out := filepath.Join(t.TempDir(), "got")

	w, err := s.NewWindow(ctx, "long", t.TempDir(), []string{"sh", "-c", `printf %s "$1" > "$2"; sleep 30`, "sh", arg, out})
	if err != nil {
		t.Fatal(err)
	}

	defer s.Kill(ctx, w.ID)

	waitFor(t, func() bool {
		b, err := os.ReadFile(out)
		return err == nil && string(b) == arg
	})
}
