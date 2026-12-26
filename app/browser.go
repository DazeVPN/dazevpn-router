package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

// Browser – отдельное окно Edge или Chrome с чистым временным профилем. Программа управляет только им:
// вкладки, пароли и история человека не затрагиваются
type Browser struct {
	cmd      *exec.Cmd
	ws       *websocket.Conn
	dir      string
	mu       sync.Mutex
	n        int
	answers  map[int]chan answer
	sessions map[string]string // вкладка → подключение к ней
	session  string
	accept   bool     // подтверждать системные вопросы страницы. Когда работает человек, отвечает он сам
	dialogs  []string // что спрашивала страница
	basic    string   // пароль для роутеров, которые спрашивают его средствами браузера. Уходит только на адрес роутера
	gone     chan struct{}
	hidden   bool // только чтение модели: на вопросы страниц ответ «нет»
}

type answer struct {
	Result json.RawMessage
	Error  *struct{ Message string }
}

var errBrowser = errors.New("Окно управления роутером закрыто")

func browserPath() string {
	if p := os.Getenv("DAZE_LAB_BROWSER"); p != "" && os.Getenv("DAZE_LAB") == "1" {
		return p
	}
	list := []string{}
	switch runtime.GOOS {
	case "windows":
		for _, root := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LocalAppData")} {
			for _, p := range []string{`Microsoft\Edge\Application\msedge.exe`, `Google\Chrome\Application\chrome.exe`, `Yandex\YandexBrowser\Application\browser.exe`} {
				if root != "" {
					list = append(list, filepath.Join(root, p))
				}
			}
		}
	case "darwin":
		home, _ := os.UserHomeDir()
		for _, root := range []string{"/Applications", filepath.Join(home, "Applications")} {
			for _, n := range []string{"Google Chrome", "Microsoft Edge", "Yandex", "Brave Browser", "Chromium"} {
				list = append(list, filepath.Join(root, n+".app", "Contents", "MacOS", n))
			}
		}
	default:
		for _, n := range []string{"google-chrome", "chromium", "microsoft-edge"} {
			if p, err := exec.LookPath(n); err == nil {
				list = append(list, p)
			}
		}
	}
	for _, p := range list {
		if s, err := os.Stat(p); err == nil && !s.IsDir() {
			return p
		}
	}
	return ""
}

func openBrowser() (*Browser, error) { return launch(false) }

// launch: hidden – без окна, когда нужно только прочитать страницу
func launch(hidden bool) (*Browser, error) {
	path := browserPath()
	if path == "" {
		return nil, errors.New("Не найден браузер Edge или Chrome")
	}
	dir, err := os.MkdirTemp("", "daze-browser-")
	if err != nil {
		return nil, err
	}
	args := []string{"--user-data-dir=" + dir, "--remote-debugging-port=0", "--remote-allow-origins=http://127.0.0.1", "--no-first-run", "--no-default-browser-check",
		"--no-proxy-server", "--ignore-certificate-errors", "--disable-sync", "--disable-extensions", "--disable-features=HttpsUpgrades,HttpsFirstBalancedModeAutoEnable,Translate", "--new-window", "about:blank"}
	if hidden || os.Getenv("DAZE_LAB") == "1" {
		args = append([]string{"--headless=new"}, args...)
	}
	b := &Browser{hidden: hidden, cmd: exec.Command(path, args...), dir: dir, answers: map[int]chan answer{}, sessions: map[string]string{}, gone: make(chan struct{})}
	if err = b.cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	go b.cmd.Wait()
	for end := time.Now().Add(40 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		data, _ := os.ReadFile(filepath.Join(dir, "DevToolsActivePort"))
		if f := strings.Fields(string(data)); len(f) == 2 {
			if b.ws, err = websocket.Dial("ws://127.0.0.1:"+f[0]+f[1], "", "http://127.0.0.1"); err == nil {
				go b.read()
				if err = b.attach(); err == nil {
					return b, nil
				}
				break
			}
		}
	}
	b.Close()
	return nil, errors.New("Не удалось открыть окно управления роутером")
}

func (b *Browser) Close() {
	if b.ws != nil {
		b.send("Browser.close", nil, "", nil)
		select {
		case <-b.gone:
		case <-time.After(5 * time.Second):
		}
		b.ws.Close()
	}
	b.cmd.Process.Kill()
	for i := 0; i < 10 && os.RemoveAll(b.dir) != nil; i++ { // Windows отпускает файлы не сразу
		time.Sleep(300 * time.Millisecond)
	}
}

func (b *Browser) read() {
	defer close(b.gone)
	for {
		var m struct {
			ID        int
			Method    string
			SessionID string
			Params    struct {
				Message, RequestID string
				Request            struct{ Headers map[string]string }
			}
			answer
		}
		if websocket.JSON.Receive(b.ws, &m) != nil {
			return
		}
		if m.Method == "Page.javascriptDialogOpening" {
			b.mu.Lock()
			b.dialogs = append(b.dialogs, m.Params.Message)
			accept := b.accept
			b.mu.Unlock()
			if accept {
				b.send("Page.handleJavaScriptDialog", map[string]any{"accept": true}, m.SessionID, nil)
			} else if b.hidden { // окна не видно, ответить некому
				b.send("Page.handleJavaScriptDialog", map[string]any{"accept": false}, m.SessionID, nil)
			}
		}
		if m.Method == "Fetch.requestPaused" {
			headers := []map[string]string{{"name": "Authorization", "value": b.basic}}
			for k, v := range m.Params.Request.Headers {
				if !strings.EqualFold(k, "Authorization") {
					headers = append(headers, map[string]string{"name": k, "value": v})
				}
			}
			b.send("Fetch.continueRequest", map[string]any{"requestId": m.Params.RequestID, "headers": headers}, m.SessionID, nil)
		}
		if m.ID > 0 {
			b.mu.Lock()
			c := b.answers[m.ID]
			delete(b.answers, m.ID)
			b.mu.Unlock()
			if c != nil {
				c <- m.answer
			}
		}
	}
}

func (b *Browser) send(method string, params any, session string, c chan answer) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.n++
	m := map[string]any{"id": b.n, "method": method}
	if params != nil {
		m["params"] = params
	}
	if session != "" {
		m["sessionId"] = session
	}
	if c != nil {
		b.answers[b.n] = c
	}
	return websocket.JSON.Send(b.ws, m)
}

func (b *Browser) call(method string, params any, session string, out any) error {
	c := make(chan answer, 1)
	if b.send(method, params, session, c) != nil {
		return errBrowser
	}
	select {
	case a := <-c:
		if a.Error != nil {
			return errors.New(a.Error.Message)
		}
		if out != nil {
			return json.Unmarshal(a.Result, out)
		}
		return nil
	case <-b.gone:
		return errBrowser
	case <-time.After(15 * time.Second):
		return errors.New("Страница роутера не отвечает")
	}
}

// attach следит за последней открытой вкладкой: часть роутеров открывает разделы в новом окне
func (b *Browser) attach() error {
	var t struct {
		TargetInfos []struct{ TargetID, Type, URL, OpenerID string }
	}
	if err := b.call("Target.getTargets", nil, "", &t); err != nil {
		return err
	}
	found := ""
	for _, x := range t.TargetInfos {
		if x.Type != "page" {
			continue
		}
		if b.sessions[x.TargetID] == "" {
			if len(b.sessions) > 0 && b.sessions[x.OpenerID] == "" {
				continue // служебная вкладка браузера, роутер её не открывал
			}
			var s struct{ SessionID string }
			if b.call("Target.attachToTarget", map[string]any{"targetId": x.TargetID, "flatten": true}, "", &s) != nil {
				continue
			}
			b.sessions[x.TargetID] = s.SessionID
			b.call("Page.enable", nil, s.SessionID, nil)
			b.session, found = s.SessionID, s.SessionID
		}
		if b.sessions[x.TargetID] == b.session {
			found = b.session
		} else if found == "" {
			found = b.sessions[x.TargetID]
		}
	}
	if found == "" {
		return errBrowser
	}
	b.session = found
	return nil
}

// signIn добавляет пароль ко всем запросам на адрес роутера сразу: иначе роутер обрывает передачу файла, пока браузер ждёт вопроса о пароле
func (b *Browser) signIn(origin, user, password string) error {
	b.basic = "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
	return b.call("Fetch.enable", map[string]any{"patterns": []map[string]string{{"urlPattern": origin + "*"}}}, b.session, nil)
}

func (b *Browser) open(url string) error {
	return b.call("Page.navigate", map[string]any{"url": url}, b.session, nil)
}

// page выполняет действие driver.js на странице роутера
func (b *Browser) page(op string, arg, out any) error {
	code, err := assets.ReadFile("assets/driver.js")
	if err != nil {
		return err
	}
	if err = b.attach(); err != nil {
		return err
	}
	a, _ := json.Marshal(arg)
	var r struct {
		Result struct {
			Value    json.RawMessage
			ObjectID string
		}
		ExceptionDetails *struct{ Text string }
	}
	params := map[string]any{"expression": "(" + string(code) + ")(" + `"` + op + `",` + string(a) + ")", "returnByValue": op != "file", "userGesture": true}
	if err = b.call("Runtime.evaluate", params, b.session, &r); err != nil {
		return err
	}
	if r.ExceptionDetails != nil {
		return errors.New("page: " + r.ExceptionDetails.Text)
	}
	if op == "file" {
		*out.(*string) = r.Result.ObjectID
		return nil
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(r.Result.Value, out)
}

func (b *Browser) do(op string, arg any) string {
	s := ""
	b.page(op, arg, &s)
	return s
}

// typeText печатает как с клавиатуры: так ввод видят страницы на любом движке
func (b *Browser) typeText(s string) {
	b.call("Input.insertText", map[string]any{"text": s}, b.session, nil)
}

func (b *Browser) pressEnter() {
	for _, t := range []string{"keyDown", "keyUp"} {
		b.call("Input.dispatchKeyEvent", map[string]any{"type": t, "key": "Enter", "code": "Enter", "windowsVirtualKeyCode": 13, "text": "\r"}, b.session, nil)
	}
}

func (b *Browser) auto(on bool) {
	b.mu.Lock()
	b.accept = on
	b.mu.Unlock()
	if !on && b.basic != "" { // человек входит сам, прежний пароль не подставляем
		b.call("Fetch.disable", nil, b.session, nil)
	}
}

func (b *Browser) asked() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string{}, b.dialogs...)
}
