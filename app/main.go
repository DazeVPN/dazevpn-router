// DazeVPN для роутера: программа для компьютера. Ставит OpenWrt на модели из официального списка
// и подключение DazeVPN: VLESS, WireGuard или AmneziaWG – то, что выбрано в профиле
package main

import (
	"bytes"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

//go:embed assets/*
var assets embed.FS

// only: «openwrt» – отдельная программа, которая ставит только OpenWrt. Задаётся при сборке, см. build.sh
var only = ""

type App struct {
	mu            sync.Mutex
	busy          bool
	log           bytes.Buffer
	err           string
	help          string // чем продолжить после ошибки, см. helpOf
	done          bool
	dir           string
	key           string
	host          string
	stop, writing bool // остановка первой установки: доступна, пока не началась запись
}

type lockedLog struct{ a *App }

func (l lockedLog) Write(p []byte) (int, error) {
	l.a.mu.Lock()
	defer l.a.mu.Unlock()
	return l.a.log.Write(p)
}

// job запускает долгую операцию. Одновременно только одна: две записи на роутер недопустимы
// safely: внутренняя ошибка в одном действии не закрывает программу
func safely(f func() error) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("Внутренняя ошибка программы. Повторите действие или продолжите по инструкции")
		}
	}()
	return f()
}

func (a *App) job(f func(io.Writer) error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy {
		return errors.New("Дождитесь завершения текущей операции")
	}
	a.busy, a.done, a.err, a.help, a.stop, a.writing = true, false, "", "", false, false
	a.log.Reset()
	go func() {
		err := safely(func() error { return f(lockedLog{a}) })
		a.mu.Lock()
		defer a.mu.Unlock()
		a.busy, a.done = false, true
		if err != nil {
			a.err, a.help = err.Error(), helpOf(err)
		}
	}()
	return nil
}

type Request struct {
	Host, Password, Link, Name string
	ID, Target, Query, Kind    string
	User, Way                  string
	Agree, Sure, Quick         bool
	Home                       Home
}

func (a *App) with(q Request, f func(*Router, io.Writer) error) error {
	return a.job(func(log io.Writer) error {
		r, err := dial(q.Host, q.Password)
		if err != nil {
			return err
		}
		defer r.Close()
		return f(r, log)
	})
}

// saveManual кладёт инструкцию рядом с загрузками: она нужна, когда интернета нет
func saveManual(dirs ...string) (string, error) {
	page, err := assets.ReadFile("assets/manual.html")
	if err != nil {
		return "", err
	}
	path, err := saveFile("DazeVPN-роутер-инструкция.html", page, dirs...)
	if err != nil {
		return "", errors.New("Не удалось сохранить инструкцию на компьютер. Ничего не изменено. Освободите место на диске и повторите")
	}
	return path, nil
}

func (a *App) handle(action string, q Request) (any, error) {
	q.Host = cleanHost(q.Host)
	if only != "" && (action == "install" || action == "command") {
		return nil, errors.New("Эта программа устанавливает только OpenWrt. Для установки DazeVPN используйте телефон или программу «DazeVPN для роутера»")
	}
	needAgree := map[string]bool{"install": true, "firmware-write": true, "upgrade": true, "first": true}
	if (needAgree[action] || action == "command" && q.Name == "remove") && !q.Agree {
		return nil, errors.New("Требуется согласие на выполнение операции")
	}
	if needAgree[action] {
		// Дальше интернет может пропасть: инструкция должна уже лежать на компьютере
		if _, err := saveManual(downloads(), a.dir, os.TempDir()); err != nil {
			return nil, err
		}
	}
	switch action {
	case "manual":
		path, err := saveManual(downloads(), a.dir, os.TempDir())
		if err == nil {
			openPath(path)
		}
		return map[string]any{"path": path}, err
	case "find":
		return map[string]any{"hosts": findRouters()}, nil
	case "check":
		return checkRouter(q.Host, q.Password)
	case "search", "identify":
		var ver string
		var found []Device
		var err error
		stock := stockOf(stockRows, q.Query)
		if action == "search" {
			ver, found, err = search(q.Query)
		} else {
			f := &first{a: a, host: q.Host, password: q.Password, user: strings.TrimSpace(q.User)}
			if os.Getenv("DAZE_LAB") == "1" {
				f.port = os.Getenv("DAZE_LAB_WEB")
			}
			ver, found, err = f.identify(q.Quick)
			stock = f.stock
		}
		if err != nil {
			return nil, err
		}
		type row struct {
			Device
			Fit
			Page  string   `json:"page"`
			Files string   `json:"files"`
			Ways  []string `json:"ways"`
		}
		rows := []row{}
		for _, d := range found {
			rows = append(rows, row{d, fits(d.ID), devicePage(d), allFiles(ver, d), ways(d.ID)})
		}
		return map[string]any{"version": ver, "devices": rows, "stock": stock}, nil
	case "fetch":
		return nil, a.job(func(log io.Writer) error { return fetchImage(q.ID, q.Target, q.Kind, downloads(), a.dir, log) })
	case "first":
		return nil, a.job(func(log io.Writer) error {
			return (&first{a: a, host: q.Host, password: q.Password, user: strings.TrimSpace(q.User), id: q.ID, target: q.Target, name: q.Name, way: q.Way, sure: q.Sure, log: log}).run()
		})
	case "stop":
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.writing {
			return nil, errors.New("Запись уже началась, остановка недоступна. Не отключайте питание роутера")
		}
		a.stop = true
		return nil, nil
	case "upgrade":
		return nil, a.with(q, func(r *Router, log io.Writer) error { return r.upgrade(a.dir, log) })
	case "install":
		return nil, a.with(q, func(r *Router, log io.Writer) error { return r.installVPN(q.Link, log) })
	case "command":
		return nil, a.with(q, func(r *Router, log io.Writer) error { return r.command(q.Name, log) })
	case "setup":
		return nil, a.with(q, func(r *Router, log io.Writer) error { return r.setup(q.Home, log) })
	case "firmware-write":
		return nil, a.with(q, func(r *Router, log io.Writer) error { return r.writeFirmware(q.ID, q.Target, a.dir, log) })
	}
	return nil, errors.New("Неизвестное действие")
}

func (a *App) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'none'; font-src 'self' data:; img-src 'self' data:; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'")
	// Чужой сайт в браузере не должен управлять программой: свой адрес, одноразовый ключ, свой источник
	if req.Host != a.host || req.Header.Get("Origin") != "" && req.Header.Get("Origin") != "http://"+a.host {
		http.Error(w, "forbidden", 403)
		return
	}
	if req.Method == "GET" && (req.URL.Path == "/"+a.key || req.URL.Path == "/"+a.key+"/manual") {
		name := "assets/index.html"
		if req.URL.Path != "/"+a.key {
			name = "assets/manual.html"
		}
		page, _ := assets.ReadFile(name)
		page = bytes.Replace(page, []byte("<html "), []byte(`<html data-only="`+only+`" `), 1)
		h.Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
		return
	}
	if kind := map[string]string{"/manrope.ttf": "font/ttf", "/duck.webp": "image/webp"}[req.URL.Path]; kind != "" && req.Method == "GET" {
		data, _ := assets.ReadFile("assets" + req.URL.Path)
		h.Set("Content-Type", kind)
		w.Write(data)
		return
	}
	if req.Header.Get("X-Daze-Key") != a.key {
		http.Error(w, "forbidden", 403)
		return
	}
	reply := func(v any) { h.Set("Content-Type", "application/json"); json.NewEncoder(w).Encode(v) }
	if req.URL.Path == "/api/progress" {
		a.mu.Lock()
		defer a.mu.Unlock()
		reply(map[string]any{"busy": a.busy, "done": a.done, "error": a.err, "help": a.help, "log": a.log.String(), "writing": a.writing})
		return
	}
	var q Request
	if req.Method != "POST" || json.NewDecoder(io.LimitReader(req.Body, 1<<16)).Decode(&q) != nil {
		http.Error(w, "bad request", 400)
		return
	}
	var v any
	err := safely(func() (err error) { v, err = a.handle(strings.TrimPrefix(req.URL.Path, "/api/"), q); return })
	if err != nil {
		reply(map[string]any{"error": err.Error(), "help": helpOf(err)})
		return
	}
	reply(map[string]any{"ok": true, "data": v})
}

func main() {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Println("Не удалось запустить программу:", err)
		os.Exit(1)
	}
	b := make([]byte, 16)
	rand.Read(b)
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	a := &App{key: hex.EncodeToString(b), host: l.Addr().String(), dir: filepath.Join(base, "DazeVPN-Router")}
	os.MkdirAll(a.dir, 0o755)
	url := "http://" + a.host + "/" + a.key
	fmt.Println("Программа для роутера открыта в браузере. Не закрывайте это окно до завершения настройки")
	fmt.Println("Если страница не открылась, введите в браузере адрес:", url)
	openPath(url)
	http.Serve(l, a)
}
