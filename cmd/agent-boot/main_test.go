package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// The smoke test after a download and the release gate both read this line
// word by word: the version must be a whole word, and the key's fingerprint
// the last one.
func TestVersionIsOneLineTheUpdaterCanRead(t *testing.T) {
	var out, errs bytes.Buffer

	if code := run([]string{"version"}, &out, &errs); code != 0 {
		t.Fatalf("version exited %d: %s", code, errs.String())
	}

	fields := strings.Fields(out.String())
	if len(fields) != 5 || fields[0] != "agent-boot" || fields[1] != version || !strings.HasPrefix(fields[4], "key:") {
		t.Errorf("version printed %q", out.String())
	}
}

func TestAnUnknownCommandIsAUsageError(t *testing.T) {
	var out, errs bytes.Buffer

	if code := run([]string{"lauch"}, &out, &errs); code != 2 {
		t.Errorf("exit = %d, want 2", code)
	}

	if !strings.Contains(errs.String(), "lauch") {
		t.Errorf("stderr = %q, want it to name the command", errs.String())
	}
}

func TestAFailedUpdateCheckIsTriedAgainSoonThenLessOften(t *testing.T) {
	want := []time.Duration{time.Hour, 5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 40 * time.Minute, time.Hour, time.Hour}

	for failures, w := range want {
		if got := nextUpdateCheck(failures); got != w {
			t.Errorf("after %d failures: %v, want %v", failures, got, w)
		}
	}

	if got := nextUpdateCheck(1000); got != time.Hour {
		t.Errorf("after many failures: %v", got)
	}
}
