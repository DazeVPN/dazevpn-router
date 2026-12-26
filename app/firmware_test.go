package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMain(m *testing.M) { retryPause = time.Millisecond; os.Exit(m.Run()) }

// Разовый сбой сайта переживаем, постоянный – сообщаем, отсутствие файла ведёт к ручному подбору
func TestDownloadRetries(t *testing.T) {
	fails := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/none":
			w.WriteHeader(404)
		case fails > 0:
			fails--
			w.WriteHeader(503)
		default:
			io.WriteString(w, "ok")
		}
	}))
	defer s.Close()
	fails = 2
	if data, err := download(s.URL+"/x", 10); err != nil || string(data) != "ok" {
		t.Fatal(err)
	}
	fails = 9
	if _, err := download(s.URL+"/x", 10); err == nil || helpOf(err) != "" {
		t.Fatal(err)
	}
	if _, err := download(s.URL+"/none", 10); helpOf(err) != "model" {
		t.Fatal(err)
	}
}

func TestSaveFileFallsBack(t *testing.T) {
	good := t.TempDir()
	if p, err := saveFile("a", []byte("x"), filepath.Join(good, "нет"), good); err != nil || p != filepath.Join(good, "a") {
		t.Fatal(p, err)
	}
}

func TestInternalErrorKeepsProgram(t *testing.T) {
	a := &App{}
	if err := a.job(func(io.Writer) error { panic("x") }); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200; i++ {
		a.mu.Lock()
		done, text := a.done, a.err
		a.mu.Unlock()
		if done {
			if text == "" {
				t.Fatal("ошибка не показана")
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("действие не завершилось")
}
