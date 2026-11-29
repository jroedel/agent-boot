package main

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jroedel/agent-boot/business/sdk/eumaeus"
	"github.com/jroedel/agent-boot/business/sdk/eumaeus/eumaeustest"
)

func TestTheTokenGoesOnlyToHTTPSOrThisMachine(t *testing.T) {
	for url, ok := range map[string]bool{
		"https://eumaeus.example.org":         true,
		"https://eumaeus.example.org/":        true,
		"http://127.0.0.1:8710":               true,
		"http://localhost:8710":               true,
		"http://[::1]:8710":                   true,
		"http://eumaeus.example.org":          false,
		"ftp://eumaeus.example.org":           false,
		"eumaeus.example.org":                 false,
		"https://user:pw@eumaeus.example.org": false,
		"https://eumaeus.example.org/?x=1":    false,
	} {
		err := config{Roots: []string{"/opt/projects"}, EumaeusURL: url}.checkEumaeus()
		if (err == nil) != ok {
			t.Errorf("%s: err = %v", url, err)
		}
	}
}

func TestEumaeusOnNeedsAnAddress(t *testing.T) {
	if err := (config{Eumaeus: eumaeusConfig{Enabled: true}}).checkEumaeus(); err == nil || !strings.Contains(err.Error(), "eumaeus_url is empty") {
		t.Errorf("err = %v", err)
	}
}

func TestEnrollingSavesTheTokenForThisUserOnly(t *testing.T) {
	srv := eumaeustest.New(t, "desk")
	path := configFile(t, "roots = [\"/opt/projects\"]\neumaeus_url = \""+srv.URL+"\"\n")

	var out, errs bytes.Buffer
	if code := enrollCommand([]string{"--config", path, srv.Code()}, &out, &errs); code != 0 {
		t.Fatalf("exit %d: %s", code, errs.String())
	}

	if !strings.Contains(out.String(), `Enrolled as "desk"`) || !strings.Contains(out.String(), "enabled = true") {
		t.Errorf("out = %s", out.String())
	}

	tokenPath := filepath.Join(filepath.Dir(path), "state", tokenFile)

	info, err := os.Stat(tokenPath)
	if err != nil {
		t.Fatal(err)
	}

	if info.Mode().Perm() != 0o600 {
		t.Errorf("token mode = %v", info.Mode().Perm())
	}

	b, _ := os.ReadFile(tokenPath)
	if !strings.HasPrefix(string(b), "wt_") || strings.Contains(out.String(), strings.TrimSpace(string(b))) {
		t.Errorf("token %q, or it was printed", b)
	}
}

func TestAUsedCodeIsRefusedInEumaeussWords(t *testing.T) {
	srv := eumaeustest.New(t, "desk")
	path := configFile(t, "roots = [\"/opt/projects\"]\neumaeus_url = \""+srv.URL+"\"\n")
	code := srv.Code()

	var out, errs bytes.Buffer
	enrollCommand([]string{"--config", path, code}, &out, &errs)

	errs.Reset()

	if exit := enrollCommand([]string{"--config", path, code}, &out, &errs); exit != 1 || !strings.Contains(errs.String(), "already been used") {
		t.Errorf("exit %d: %s", exit, errs.String())
	}
}

// TestTheDaemonsWiringTalksToEumaeus runs what the daemon runs, from the
// config down, against the fake: the real scan's inventory has to pass the
// contract's required fields, and a request has to come back answered.
func TestTheDaemonsWiringTalksToEumaeus(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home) // never the real ~/.claude
	t.Setenv("PATH", "")   // no claude, no tmux, no systemd-run

	projects := filepath.Join(home, "projects", "app", ".git")
	if err := os.MkdirAll(projects, 0o755); err != nil {
		t.Fatal(err)
	}

	srv := eumaeustest.New(t, "desk")
	path := configFile(t, "roots = [\""+filepath.Join(home, "projects")+"\"]\neumaeus_url = \""+srv.URL+"\"\n[eumaeus]\nenabled = true\n")

	dirs, err := resolveDirs(path)
	if err != nil {
		t.Fatal(err)
	}

	cfg, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}

	if err := writeToken(dirs, srv.Token()); err != nil {
		t.Fatal(err)
	}

	log := slog.New(slog.DiscardHandler)
	w := wire(cfg, dirs, path, log)
	talk := &talker{cfg: cfg, dirs: dirs, w: w, inv: &scanner{cfg: w.scan, log: log}, log: log}

	first := talk.first(t.Context())
	if first == nil {
		t.Fatal("no conversation, with eumaeus on and a token")
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})

	go func() {
		talk.run(ctx, first)
		close(done)
	}()

	t.Cleanup(func() {
		cancel()
		<-done
	})

	id := srv.Queue(eumaeus.Request{Kind: eumaeus.KindStop, Driver: "claude-code", SessionID: "8c1f2a9e-4b7d-4e2a-9f3c-6d5e1b0a7c42"})

	var res eumaeus.Result
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		var ok bool
		if res, ok = srv.Result(id); ok && len(srv.Inventory()) > 0 {
			break
		}
	}

	if res.Status != eumaeus.Failed || !strings.Contains(res.Error, "isn't running on") {
		t.Errorf("result = %+v", res)
	}

	inv := string(srv.Inventory())
	if !strings.Contains(inv, `"logged_in":false`) || !strings.Contains(inv, `"path":"`+filepath.Join(home, "projects", "app")+`"`) {
		t.Errorf("inventory = %s", inv)
	}
}
