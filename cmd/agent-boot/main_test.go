package main

import (
	"bytes"
	"strings"
	"testing"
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
