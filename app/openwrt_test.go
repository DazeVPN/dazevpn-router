package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const board = "acme,x1-v2"

func fakeOpenWrt(t *testing.T, image []byte, sum string) {
	mux := http.NewServeMux()
	mux.HandleFunc("/.versions.json", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{"stable_version":"25.12.7"}`) })
	mux.HandleFunc("/releases/25.12.7/.overview.json", func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"profiles":[{"id":"acme_x1-v1","target":"a/b","titles":[{"vendor":"Acme","model":"X-1","variant":"v1"}]},
		{"id":"acme_x1-v2","target":"a/b","titles":[{"vendor":"Acme","model":"X-1","variant":"v2"}]},{"id":"other","target":"a/b","titles":[{"title":"Other Z9"}]}]}`)
	})
	mux.HandleFunc("/releases/25.12.7/targets/a/b/profiles.json", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"profiles":{"acme_x1-v2":{"supported_devices":[%q],"images":[{"type":"sysupgrade","name":"openwrt-x1-sys.bin","sha256":%q},{"type":"factory","name":"openwrt-x1-fac.bin","sha256":%q}]},
		"acme_x1-v1":{"supported_devices":["acme,x1-v1"],"images":[{"type":"factory","name":"openwrt-a.bin","sha256":%q},{"type":"factory","name":"openwrt-b.bin","sha256":%q}]}}}`, board, sum, sum, sum, sum)
	})
	for _, f := range []string{"sys", "fac"} {
		mux.HandleFunc("/releases/25.12.7/targets/a/b/openwrt-x1-"+f+".bin", func(w http.ResponseWriter, _ *http.Request) { w.Write(image) })
	}
	s := httptest.NewServer(mux)
	old := owBase
	owBase = s.URL
	t.Cleanup(func() { s.Close(); owBase = old })
}

func sumOf(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func TestSearchFindsExactRevisions(t *testing.T) {
	fakeOpenWrt(t, nil, sumOf(nil))
	for q, n := range map[string]int{"acme x1": 2, "Acme X-1 V2": 1, "z9 other": 1, "acme x7": 0} {
		if _, d, err := search(q); err != nil || len(d) != n {
			t.Fatal(q, d, err)
		}
	}
	if _, _, err := search("x"); err == nil {
		t.Fatal("too short query accepted")
	}
}

func TestFactoryFileIsCheckedAndNeverGuessed(t *testing.T) {
	image := []byte("factory")
	fakeOpenWrt(t, image, sumOf(image))
	dir, cache := t.TempDir(), t.TempDir()
	if err := fetchImage("acme_x1-v2", "a/b", "factory", dir, cache, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "openwrt-x1-fac.bin")); !bytes.Equal(got, image) {
		t.Fatal("wrong file")
	}
	for _, c := range [][2]string{{"acme_x1-v1", "a/b"}, {"nope", "a/b"}, {"acme_x1-v2", "../../evil"}, {"../x", "a/b"}} {
		if fetchImage(c[0], c[1], "factory", dir, cache, io.Discard) == nil {
			t.Fatal(c, "accepted")
		}
	}
	fakeOpenWrt(t, []byte("tampered"), sumOf(image))
	if empty := t.TempDir(); fetchImage("acme_x1-v2", "a/b", "factory", empty, cache, io.Discard) == nil {
		t.Fatal("tampered file accepted")
	}
}

func TestUpgradeWritesOnlyWhenEverythingMatches(t *testing.T) {
	image := []byte("sysupgrade")
	good := map[string]string{"DISTRIB_RELEASE": "24.10.4", "DISTRIB_TARGET": "a/b", "board_name": board, "sysupgrade -b": "\x1f\x8bcopy", "sha256sum": sumOf(image) + "  x"}
	for name, c := range map[string]struct {
		key, value string
		codes      map[string]uint32
		file       []byte
		ok         bool
	}{
		"всё совпало":             {ok: true},
		"с DazeVPN":               {key: "/usr/bin/daze-router ]", value: "yes", ok: true},
		"DazeVPN не удалился":     {key: "/usr/bin/daze-router ]", value: "yes", codes: map[string]uint32{"daze-router uninstall": 1}},
		"уже свежая":              {key: "DISTRIB_RELEASE", value: "25.12.7"},
		"новее нашей":             {key: "DISTRIB_RELEASE", value: "26.06.0"},
		"слишком старая":          {key: "DISTRIB_RELEASE", value: "22.03.7"},
		"снимок":                  {key: "DISTRIB_RELEASE", value: "SNAPSHOT"},
		"другая ревизия":          {key: "board_name", value: "acme,x1-v3"},
		"другая платформа":        {key: "DISTRIB_TARGET", value: "a/c"},
		"временная система":       {key: "/proc/mounts", value: "yes"},
		"копия не снялась":        {key: "sysupgrade -b", value: ""},
		"передан с ошибкой":       {key: "sha256sum", value: strings.Repeat("0", 64) + "  x"},
		"файл на сайте подменён":  {file: []byte("tampered")},
		"OpenWrt не приняла файл": {codes: map[string]uint32{"sysupgrade -T": 1}},
	} {
		t.Run(name, func(t *testing.T) {
			file := image
			if c.file != nil {
				file = c.file
			}
			fakeOpenWrt(t, file, sumOf(image))
			a := map[string]string{}
			for k, v := range good {
				a[k] = v
			}
			if c.key != "" {
				a[c.key] = c.value
			}
			_, seen := fakeRouter(t, a, c.codes)
			r, err := dial("127.0.0.1", "secret")
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			err = r.upgrade(dir, io.Discard)
			all := strings.Join(*seen, "\n")
			if wrote := strings.Contains(all, "sysupgrade /tmp/"); wrote != c.ok || (err == nil) != c.ok {
				t.Fatalf("wrote=%v err=%v", wrote, err)
			}
			if c.ok {
				if b, _ := filepath.Glob(filepath.Join(dir, "router-backup-*")); len(b) != 1 {
					t.Fatal("нет копии настроек")
				}
			}
			// DazeVPN удаляем только после всех проверок файла
			if x := strings.Index(all, "daze-router uninstall"); x >= 0 && x < strings.Index(all, "sysupgrade -T") {
				t.Fatal("DazeVPN удалён до проверки прошивки")
			}
		})
	}
}
