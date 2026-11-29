package main

import (
	"io"
	"slices"
	"testing"
)

func TestFlagsMayComeAfterTheFolder(t *testing.T) {
	f := newSessionFlags("launch", io.Discard)
	trust := f.fs.Bool("trust", false, "")
	name := f.fs.String("name", "", "")

	pos, err := f.parse([]string{"--name", "x", "/work/app", "--trust"})
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(pos, []string{"/work/app"}) || !*trust || *name != "x" {
		t.Errorf("pos %v, trust %v, name %q", pos, *trust, *name)
	}
}
