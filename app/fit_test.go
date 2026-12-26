package main

import (
	"io"
	"os"
	"testing"
)

func TestMain(m *testing.M) { flash = "1"; os.Exit(m.Run()) }

func TestFitIsKnownBeforeFlashing(t *testing.T) {
	for id, want := range map[string]string{"openwrt_one": "yes", "openwrt_one-ubootmod": "yes", "tplink_archer-c7-v5": "no", "absent": "unknown"} {
		if f := fits(id); f.State != want || f.Why == "" {
			t.Fatal(id, f)
		}
	}
}

func TestUnfitRouterGetsNoFirmware(t *testing.T) {
	dir := t.TempDir()
	if err := fetchFactory("tplink_archer-c7-v5", "a/b", dir, t.TempDir(), io.Discard); err == nil {
		t.Fatal("прошивка скачана на неподходящий роутер")
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Fatal(files)
	}
}

func TestPublicBuildCannotFlash(t *testing.T) {
	flash = ""
	defer func() { flash = "1" }()
	a := &App{dir: t.TempDir()}
	for act := range untested {
		if _, err := a.handle(act, Request{Agree: true, Host: "192.168.1.1"}); err == nil || err != errUntested {
			t.Fatal(act, err)
		}
	}
}
