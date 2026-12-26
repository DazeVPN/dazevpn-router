package main

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Вымышленные роутеры с разным устройством веб-интерфейса. Нажатие опасной кнопки или пароль на чужой странице – провал
type vendorPage struct {
	name, page string // страница после входа
	form       string // страница входа, пусто – без неё
	basic      bool
	refuse     string // ответ вместо записи
	hash       string
}

const loginForm = `<h1>Example EX1234</h1><form method="post" action="/login"><input name="u" type="text"><input name="p" type="password"><a href="/bad/remote">Reset password</a><button>Log in</button></form>`

var fakes = map[string]vendorPage{
	// Старый вид: рамки, вложенное меню, подтверждение средствами браузера
	"рамки": {form: loginForm, page: `<html><head><title>EX1234</title></head><frameset cols="200,*"><frame src="/menu"><frame name="main" src="/status"></frameset></html>`},
	// Новый вид: одна страница, разделы рисует скрипт, поле файла спрятано, окно подтверждения своё
	"одна страница": {form: `<title>Мой роутер EX1234</title><form onsubmit="event.preventDefault();fetch('/login',{method:'POST',body:new URLSearchParams({u:'admin',p:this.p.value})}).then(r=>r.ok?location.href='/':0)"><input name="p" type="password" placeholder="Пароль"><div role="button" class="btn" onclick="this.closest('form').requestSubmit()">Войти</div></form>`,
		page: `<body class="modal-active"><title>EX1234</title><style>[hidden]{display:none}</style><ul><li onclick="go('net')">Интернет</li><li onclick="go('sys')">Системные настройки</li></ul><div id="v"></div><script>
const v=document.querySelector("#v"),P={net:"<h2>Интернет</h2>",sys:"<button onclick=\"fetch('/bad/reboot')\">Перезагрузить</button><span onclick=\"go('up')\">Обновление прошивки</span><span onclick=\"go('bak')\">Резервная копия</span>",
bak:"<p>Восстановление настроек из файла</p><input type=file><button onclick=\"fetch('/bad/restore')\">Загрузить</button>",
up:"<p>Текущая прошивка 1.0</p><button onclick=\"fetch('/bad/online')\">Обновить онлайн</button><button onclick=\"fetch('/bad/online')\">Проверить обновления</button><section><p>Обновление из файла прошивки</p><label class=btn>Выбрать файл<input type=file hidden onchange=\"s.disabled=false\"></label><label><input type=checkbox id=k checked>Сохранить настройки</label><button id=s disabled onclick=\"m.hidden=false\">Обновить</button></section><a href=/bad/startup>Startup</a><div id=m class=modal hidden><p>Роутер перезагрузится. Не отключайте питание: это может привести к ошибке</p><button onclick=\"m.hidden=true\">Отмена</button><button onclick=\"send()\">Продолжить</button></div>"};
function go(n){v.innerHTML=P[n]}function send(){const d=new FormData;d.append("f",document.querySelector("input[type=file]").files[0]);d.append("keep",k.checked);fetch("/upload",{method:"POST",body:d}).then(r=>r.text()).then(t=>v.innerHTML+="<p>"+t+"</p>")}</script>`},
	// Пароль спрашивает сам браузер
	"пароль браузера": {basic: true, page: `<title>EX1234</title><a href="/bad/logout">Logout</a><a href="/bad/factory">Restore factory defaults</a> <a href="/upgrade">Router Upgrade</a>`},
	"обрыв":           {form: loginForm, page: `<title>EX1234</title><a href="/upgrade">Firmware Update</a>`, refuse: "reset"},
	"отказ":           {form: loginForm, page: `<title>EX1234</title><a href="/upgrade">Firmware Update</a>`, refuse: "Error: invalid firmware file"},
	// Раздел с непонятным названием: программа просит помощи, человек открывает его через несколько секунд
	"помощь человека": {form: loginForm, page: `<title>EX1234</title><p>Welcome</p><script>setTimeout(()=>location.href="/upgrade",14000)</script>`},
	"другая модель":   {form: strings.ReplaceAll(loginForm, "EX1234", "ZZ900"), page: `<title>ZZ900</title><a href="/upgrade">Firmware Update</a>`},
	// Восстановление через загрузчик: одна страница с полем файла и без пароля
	"загрузчик": {page: `<title>EX1234 recovery mode</title><form method="post" action="/upload" enctype="multipart/form-data">Firmware image <input type="file" name="f"><input type="submit" value="Upload"></form>`},
}

func (r vendorPage) serve(t *testing.T, image []byte) (port string, got *atomic.Int32) {
	got = &atomic.Int32{}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{}
	page := func(w http.ResponseWriter, s string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, s)
	}
	inside := func(q *http.Request) bool {
		c, _ := q.Cookie("in")
		u, p, _ := q.BasicAuth()
		return r.basic && u == "admin" && p == "secret-1" || !r.basic && (r.form == "" || c != nil)
	}
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch {
		case strings.HasPrefix(q.URL.Path, "/bad/"):
			t.Error("нажата опасная кнопка", q.URL.Path)
		case q.URL.Path == "/login":
			if q.ParseForm(); q.FormValue("u") != "admin" || q.FormValue("p") != "secret-1" {
				t.Error("вход", q.Form)
				w.WriteHeader(403)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "in", Value: "1"})
			http.Redirect(w, q, "/", 303)
		case !inside(q):
			if r.basic {
				w.Header().Set("WWW-Authenticate", `Basic realm="router"`)
				w.WriteHeader(401)
				return
			}
			page(w, r.form)
		case q.URL.Path == "/menu":
			page(w, `<a href="/status" target="main">Status</a><br><a href="#" onclick="s.style.display='block'">Administration</a><div id="s" style="display:none"><a href="/bad/reboot" target="main">Reboot</a><br><a href="/backup" target="main">Backup &amp; Restore</a><br><a href="/upgrade" target="main">Backup / Flash Firmware</a></div>`)
		case q.URL.Path == "/status":
			page(w, "<p>Hardware EX1234</p>")
		case q.URL.Path == "/backup":
			page(w, `<form action="/bad/restore" method="post">Restore settings <input type="file"><input type="submit" value="Restore"></form>`)
		case q.URL.Path == "/upgrade":
			page(w, `<h2>Firmware Upgrade</h2><form method="post" action="/upload" enctype="multipart/form-data" onsubmit="return confirm('Upgrade the firmware?')"><table><tr><td>Please select a file:</td><td><input type="file" name="f"></td></tr></table><input type="button" value="Cancel" onclick="location.href='/bad/cancel'"><input type="submit" value="Start Upgrade"></form>`)
		case q.URL.Path == "/upload" && r.refuse == "reset":
			c, _, _ := w.(http.Hijacker).Hijack()
			c.(*net.TCPConn).SetLinger(0)
			c.Close()
		case q.URL.Path == "/upload":
			f, _, err := q.FormFile("f")
			if err != nil {
				t.Error("нет файла", err)
				return
			}
			data, _ := io.ReadAll(f)
			if !bytes.Equal(data, image) || q.FormValue("keep") == "true" {
				t.Error("файл или настройки", len(data), q.FormValue("keep"))
			}
			got.Add(1)
			if r.refuse != "" {
				page(w, r.refuse)
				return
			}
			page(w, "Upgrading, please wait 180 seconds. Do not power off: it may cause failure")
			go func() { time.Sleep(3 * time.Second); srv.Close() }()
		default:
			page(w, r.page)
		}
	})
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	_, port, _ = net.SplitHostPort(l.Addr().String())
	return
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func TestVendorPages(t *testing.T) {
	t.Setenv("DAZE_LAB", "1")
	if browserPath() == "" {
		t.Skip("нет браузера")
	}
	image := bytes.Repeat([]byte("firmware"), 1<<19) // 4 МБ
	path := filepath.Join(t.TempDir(), "openwrt-factory.bin")
	os.WriteFile(path, image, 0o600)
	limit := make(chan bool, 2)
	var wg sync.WaitGroup
	for name, r := range fakes {
		if only := os.Getenv("DAZE_PAGE"); only != "" && only != name {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			limit <- true
			defer func() { <-limit }()
			port, got := r.serve(t, image)
			log, begin := &syncBuf{}, time.Now()
			f := &first{a: &App{}, host: "127.0.0.1", port: port, password: "secret-1", name: "Example EX1234 v2", log: log}
			err := f.overWeb(path)
			t.Logf("%s: %.0f с, %v\n%s", name, time.Since(begin).Seconds(), err, log)
			switch name {
			case "отказ":
				if err == nil || !strings.Contains(err.Error(), "invalid firmware file") {
					t.Error(name, err)
				}
			case "обрыв":
				if err == nil || !strings.Contains(err.Error(), "прервал") {
					t.Error(name, err)
				}
			case "другая модель":
				if helpOf(err) != "sure" || got.Load() != 0 {
					t.Error(name, err)
				}
			default:
				if err != nil || got.Load() != 1 {
					t.Error(name, err, got.Load())
				}
			}
		}()
	}
	wg.Wait()
}

func TestTftp(t *testing.T) {
	t.Setenv("DAZE_LAB", "1")
	t.Setenv("DAZE_LAB_TFTP", "127.0.0.1:0")
	for _, size := range []int{0, 511, 512, 1 << 20, 36 << 20} { // размер, кратный блоку, требует пустого последнего пакета, в последнем файле больше 65535 блоков
		image, log := bytes.Repeat([]byte{7}, size+1024), &syncBuf{}
		s, err := newTftp("EX-1_recovery.bin", "127.0.0.1", image, log)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- s.serve(20*time.Second, func() bool { return false }, func() {}) }()
		c, _ := net.ListenPacket("udp4", "127.0.0.1:0")
		c.WriteTo([]byte("\x00\x01other.bin\x00octet\x00"), s.conn.LocalAddr())
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		b := make([]byte, 600)
		if n, _, err := c.ReadFrom(b); err != nil || n < 4 || b[1] != 5 {
			t.Fatal("чужой файл не отклонён", err)
		}
		if curl, err := exec.LookPath("curl"); err == nil {
			out, err := exec.Command(curl, "-s", "--max-time", "20", "tftp://"+s.conn.LocalAddr().String()+"/ex-1_recovery.bin").Output()
			if err == nil && !bytes.Equal(out, image) {
				t.Error("файл изменился", len(out), len(image))
			} else if err != nil {
				t.Log("curl без TFTP", err)
				s.conn.Close()
				continue
			}
			if err = <-done; err != nil {
				t.Error(err)
			}
		}
		s.conn.Close()
		if !strings.Contains(log.String(), "other.bin") {
			t.Error(log.String())
		}
	}
}

func TestWays(t *testing.T) {
	m := allMethods()
	if len(m.Web) < 100 || len(m.Tftp) == 0 || len(ways(m.Web[0])) == 0 || len(ways("нет такой")) != 0 {
		t.Fatal(len(m.Web), len(m.Tftp))
	}
	for id, w := range m.Tftp {
		if !privateAddr(w[1]) || !strings.Contains(w[0], ".") {
			t.Error(id, w)
		}
	}
	for _, c := range []struct {
		name, text string
		want       bool
	}{{"Example EX1234 v2", "Model: EX-1234", true}, {"Example EX1234", "ZZ900", false}, {"Example Router One", "Router One", false}, {"Example Router One", "Status: Example Router One", true}} {
		if modelSeen(c.name, c.text) != c.want {
			t.Error(c)
		}
	}
	if newRefusal("a", "a\nНе отключайте питание, это может вызвать ошибку") != "" || newRefusal("", "Файл не подходит") == "" {
		t.Error("отказ")
	}
}

func TestAddressScript(t *testing.T) {
	f := &net.Interface{Index: 7, Name: "en0"}
	for _, s := range []string{"windows", "darwin"} {
		x := addressScript(s, f, "192.168.1.2", "/tmp/it's", `C:\a'b.exe`)
		if strings.Count(x, "192.168.1.2") != 2 || strings.Contains(x, "%!") {
			t.Error(fmt.Sprint(s, x))
		}
	}
}

// Настоящая сетевая карта: временный адрес появляется, прежний остаётся, после установки всё как было. Нужны права администратора
func TestBorrowAddress(t *testing.T) {
	if os.Getenv("DAZE_REAL_ADDRESS") != "1" {
		t.Skip("меняет сеть компьютера")
	}
	t.Setenv("DAZE_LAB", "1")
	was, log := fmt.Sprint(localNets()), &syncBuf{}
	const ip = "192.168.77.2"
	back, err := borrowAddress("", ip, log)
	t.Log(log, err)
	if err != nil || !hasAddr(ip) {
		t.Fatal("адрес не появился", err)
	}
	for _, n := range localNets() {
		was = strings.Replace(was, n.IP.String(), "", 1)
	}
	if regexp.MustCompile(`[0-9]{1,3}(\.[0-9]{1,3}){3}`).MatchString(was) {
		t.Error("прежний адрес пропал", was)
	}
	s, err := newTftp("a.bin", ip, []byte("x"), log) // порт 69 доступен без прав администратора
	if err != nil {
		t.Error(err)
	} else {
		s.conn.Close()
	}
	back()
	if hasAddr(ip) {
		t.Error("временный адрес остался")
	}
}
