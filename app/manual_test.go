package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Инструкция обязана лежать на компьютере до любого действия, после которого может пропасть интернет
func TestManualIsSavedBeforeChanges(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	os.Mkdir(filepath.Join(home, "Downloads"), 0o755)
	path := filepath.Join(home, "Downloads", "DazeVPN-роутер-инструкция.html")
	a := &App{dir: t.TempDir()}
	a.handle("install", Request{Host: "192.0.2.1"})
	if _, err := os.Stat(path); err == nil {
		t.Fatal("без согласия ничего не делаем")
	}
	a.handle("install", Request{Host: "192.0.2.1", Agree: true})
	page, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{`id="rescue"`, `id="openwrt"`, `id="auto"`, "daze-router off", "192.168.1.1", "firstboot"} {
		if !strings.Contains(string(page), part) {
			t.Error("нет", part)
		}
	}
	for _, bad := range []string{"src=", "@import", "<script"} {
		if strings.Contains(string(page), bad) {
			t.Error("инструкция зависит от интернета:", bad)
		}
	}
}

func TestNoManualNoChanges(t *testing.T) {
	if _, err := saveManual(filepath.Join(t.TempDir(), "нет")); err == nil || !strings.Contains(err.Error(), "Ничего не изменено") {
		t.Fatal(err)
	}
}
