package main

import (
	"io"
	"os"
	"testing"
)

func TestFitIsKnownBeforeFlashing(t *testing.T) {
	for id, want := range map[string]string{"openwrt_one": "yes", "openwrt_one-ubootmod": "yes", "tplink_archer-c7-v5": "no", "absent": "unknown"} {
		if f := fits(id); f.State != want || f.Why == "" {
			t.Fatal(id, f)
		}
	}
}

func TestUnfitRouterGetsNoFirmware(t *testing.T) {
	dir := t.TempDir()
	if err := fetchImage("tplink_archer-c7-v5", "a/b", "factory", dir, t.TempDir(), io.Discard); err == nil {
		t.Fatal("прошивка скачана на неподходящий роутер")
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Fatal(files)
	}
}
