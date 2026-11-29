package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jroedel/agent-boot/app/domain/requestapp"
)

// statusRig is a development config in a temporary directory, with no
// claude on PATH and an empty home, so status reads nothing real.
type statusRig struct {
	path string
	dirs struct{ data string }
}

func newStatusRig(t *testing.T, extra string) statusRig {
	t.Helper()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "")

	path := configFile(t, "machine_name = \"desk\"\nroots = [\""+home+"\"]\neumaeus_url = \"https://eumaeus.example.org\"\n"+extra)

	r := statusRig{path: path}
	r.dirs.data = filepath.Join(filepath.Dir(path), "state")

	if err := os.MkdirAll(r.dirs.data, 0o700); err != nil {
		t.Fatal(err)
	}

	return r
}

func (r statusRig) write(t *testing.T, name, body string) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(r.dirs.data, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// serve answers /healthz as the daemon does and writes its address down.
func (r statusRig) serve(t *testing.T) {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok v0.1.0\n")) }))
	t.Cleanup(srv.Close)

	r.write(t, "healthz.addr", strings.TrimPrefix(srv.URL, "http://")+"\n")
}

func (r statusRig) status(t *testing.T, st daemonStatus) (int, string) {
	t.Helper()

	if st.Version != "" {
		b, err := jsonIndent(st)
		if err != nil {
			t.Fatal(err)
		}

		r.write(t, statusFileName, b)
	}

	var out, errs bytes.Buffer

	code := statusCommand([]string{"--config", r.path}, &out, &errs)
	if errs.Len() > 0 {
		t.Errorf("stderr: %s", errs.String())
	}

	return code, out.String()
}

func TestStatusSaysTheServiceIsDown(t *testing.T) {
	r := newStatusRig(t, "")

	code, out := r.status(t, daemonStatus{})
	if code != 1 || !strings.Contains(out, "service   not running (agent-boot daemon --config") ||
		!strings.Contains(out, "eumaeus   off") || !strings.Contains(out, "machine   desk, not enrolled") ||
		!strings.Contains(out, "sessions  none started by agent-boot") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestStatusOfAHealthyEnrolledMachine(t *testing.T) {
	r := newStatusRig(t, "[eumaeus]\nenabled = true\n")
	r.serve(t)
	r.write(t, tokenFile, "wt_secretsecretsecretK3F9\n")

	now := time.Now()
	code, out := r.status(t, daemonStatus{
		Version: "v0.1.0", StartedAt: now.Add(-2 * time.Hour), WrittenAt: now.Add(-10 * time.Second),
		Eumaeus: eumaeusOn,
		Talk: &requestapp.Stats{
			Machine: "desk", LastPoll: now.Add(-3 * time.Second), LastHeartbeat: now.Add(-41 * time.Second),
			LastInventory: now.Add(-3 * time.Minute),
		},
		Inventory: inventoryStatus{Folders: 61, Running: 2, Resumable: 14, ScannedAt: now.Add(-2 * time.Minute)},
		Updates:   updateStatus{CheckedAt: now.Add(-41 * time.Minute), NextAt: now.Add(19 * time.Minute)},
	})

	for _, want := range []string{
		"service   running, ok v0.1.0, up 2h00m",
		"machine   desk, enrolled (token …K3F9)",
		"eumaeus   last request poll 3s ago (every 5s), heartbeat 41s ago",
		"inventory 61 folders, 2 running, 14 resumable; scanned 2m ago, sent 3m ago",
		"drivers   claude-code: Claude Code isn't installed",
		"updates   checked 41m ago, next in 1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}

	if code != 0 || strings.Contains(out, "secret") {
		t.Errorf("exit %d, or the token was shown:\n%s", code, out)
	}
}

func TestStatusNeedsAPersonWhenTheTokenWasRefused(t *testing.T) {
	r := newStatusRig(t, "[eumaeus]\nenabled = true\n")
	r.serve(t)
	r.write(t, tokenFile, "wt_x\n")

	code, out := r.status(t, daemonStatus{Version: "v0.1.0", WrittenAt: time.Now(), Eumaeus: eumaeusRetired})
	if code != 1 || !strings.Contains(out, "enroll it again") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestStatusNeedsAPersonOnlyAfterTenMinutesOfFailing(t *testing.T) {
	r := newStatusRig(t, "[eumaeus]\nenabled = true\n")
	r.serve(t)
	r.write(t, tokenFile, "wt_x\n")

	for since, want := range map[time.Duration]int{2 * time.Minute: 0, 15 * time.Minute: 1} {
		code, out := r.status(t, daemonStatus{
			Version: "v0.1.0", WrittenAt: time.Now(), Eumaeus: eumaeusOn,
			Talk: &requestapp.Stats{FailingSince: time.Now().Add(-since), LastError: "dial tcp: connection refused"},
		})
		if code != want || !strings.Contains(out, "failing for") || !strings.Contains(out, "connection refused") {
			t.Errorf("after %v: exit %d:\n%s", since, code, out)
		}
	}
}

func TestTheStatusFileIsWrittenForThisUserOnly(t *testing.T) {
	r := newStatusRig(t, "")
	log := slog.New(slog.DiscardHandler)
	cfg, err := loadConfig(r.path)
	if err != nil {
		t.Fatal(err)
	}

	f := newStatusFile(r.dirs.data, &talker{cfg: cfg}, &scanner{log: log}, log)
	f.updated(nil, time.Hour)

	info, err := os.Stat(filepath.Join(r.dirs.data, statusFileName))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("status.json: %v %v", info, err)
	}

	dirs, _ := resolveDirs(r.path)

	st, ok := readStatus(dirs)
	if !ok || st.Eumaeus != eumaeusOff || st.Updates.CheckedAt.IsZero() || st.PID != os.Getpid() {
		t.Errorf("read back %+v", st)
	}
}

func TestAgesAreSaidAsAPersonWould(t *testing.T) {
	for d, want := range map[time.Duration]string{
		41 * time.Second: "41s", 3 * time.Minute: "3m", 72 * time.Minute: "1h12m", 50 * time.Hour: "2d", -time.Second: "0s",
	} {
		if got := ago(d); got != want {
			t.Errorf("ago(%v) = %q, want %q", d, got, want)
		}
	}
}

func jsonIndent(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	return string(b), err
}
