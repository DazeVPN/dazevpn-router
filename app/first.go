package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// Первая установка OpenWrt поверх заводской прошивки. Способ для каждой модели взят из данных OpenWrt (methods.py),
// в программе нет ни одной модели и ни одного производителя

type methods struct {
	Web  []string             `json:"web"`
	SSH  []string             `json:"ssh"`
	Tftp map[string][2]string `json:"tftp"` // имя файла, которое запрашивает роутер, и адрес компьютера
}

func allMethods() (m methods) {
	if data, err := assets.ReadFile("assets/methods.json"); err == nil {
		json.Unmarshal(data, &m)
	}
	if w := os.Getenv("DAZE_LAB_WAY"); w != "" && os.Getenv("DAZE_LAB") == "1" { // модели виртуального роутера в списке нет
		id := os.Getenv("DAZE_LAB_ID")
		m.Web, m.Tftp = []string{id}, nil
		if w == "tftp" {
			m.Web, m.Tftp = nil, map[string][2]string{id: {"EX-1_recovery.bin", "192.168.1.2"}}
		}
	}
	return
}

// ways – автоматические способы для модели в порядке попыток. Пусто – только вручную
func ways(id string) []string {
	m, out := allMethods(), []string{}
	for _, x := range m.SSH {
		if x == id {
			out = append(out, "ssh")
		}
	}
	for _, x := range m.Web {
		if x == id {
			out = append(out, "web")
		}
	}
	if m.Tftp[id][0] != "" {
		out = append(out, "tftp")
	}
	return out
}

// firstImage – файл первой установки: factory, у части моделей он называется trx
func firstImage(id, target string) (p owProfile, im owImage, base string, err error) {
	if p, im, base, err = chosen(id, target, "factory"); err != nil {
		if x, e := pick(p, "trx"); e == nil {
			return p, x, base, nil
		}
	}
	return
}

var sureErr = manualErr("Роутер не сообщил название модели. Ничего не изменено. Сверьте модель и ревизию и подтвердите установку")

type first struct {
	a                        *App
	host, password, user, id string
	target, name, way        string
	sure                     bool
	log                      io.Writer
	stock                    Stock  // что умеет заводская прошивка, см. stock.go
	port                     string // порт веб-интерфейса, только для виртуального роутера
}

func (f *first) stopped() bool {
	f.a.mu.Lock()
	defer f.a.mu.Unlock()
	return f.a.stop
}

// writing: с этого момента остановка недоступна, роутер записывает прошивку
func (f *first) writing() {
	f.a.mu.Lock()
	f.a.writing = true
	f.a.mu.Unlock()
}

var errStopped = errors.New("Установка остановлена. На роутере ничего не изменено")

func (f *first) run() error {
	if os.Getenv("DAZE_LAB") == "1" {
		f.port = os.Getenv("DAZE_LAB_WEB")
	}
	if x := fits(f.id); x.State == "no" {
		return errors.New(x.Why)
	}
	able := false
	for _, w := range ways(f.id) {
		able = able || w == f.way
	}
	if !able && f.way != "ssh" { // официальную OpenWrt любой модели можно установить заново, проверка в overSSH
		return manualErr("Для этой модели автоматическая установка недоступна. Скачайте файл и выполните порядок, указанный на странице модели")
	}
	if f.way == "ssh" {
		return f.overSSH(able)
	}
	p, im, base, err := firstImage(f.id, f.target)
	if err != nil {
		return err
	}
	fmt.Fprintln(f.log, "Загрузка OpenWrt с openwrt.org")
	image, err := checked(base+im.Name, im.Sha256)
	if err != nil {
		return err
	}
	if keepPermanent(p, base, f.a.dir) != nil {
		fmt.Fprintln(f.log, "Файл постоянной прошивки будет загружен позже")
	}
	path, err := saveFile(im.Name, image, downloads(), f.a.dir, os.TempDir())
	if err != nil {
		return err
	}
	fmt.Fprintln(f.log, "Файл проверен и сохранён:", path)
	if f.way == "tftp" {
		return f.overNetwork(image)
	}
	return f.overWeb(path)
}

// overSSH: заводская система сделана на основе OpenWrt и сама умеет проверить и записать официальную прошивку
func (f *first) overSSH(listed bool) error {
	r, err := dial(f.host, f.password)
	if err != nil {
		if errors.Is(err, errPassword) {
			return err
		}
		return manualErr("Доступ по SSH отключён. Ничего не изменено. Включите SSH в настройках роутера или загрузите файл в разделе обновления прошивки")
	}
	defer r.Close()
	i := r.info()
	if !listed && i.OpenWrt == "" {
		return manualErr("Для этой модели автоматическая установка недоступна. Ничего не изменено. Выполните порядок, указанный на странице модели")
	}
	p, im, base, err := chosen(f.id, f.target, "sysupgrade")
	if err != nil {
		return err
	}
	match := false
	for _, b := range p.SupportedDevices {
		match = match || b == i.Board
	}
	if !match {
		return manualErr("Роутер сообщил другую модель: " + i.Board + ". Ничего не изменено. Проверьте модель и ревизию")
	}
	fmt.Fprintln(f.log, "Загрузка OpenWrt с openwrt.org")
	image, err := checked(base+im.Name, im.Sha256)
	if err != nil {
		return err
	}
	if err = r.checkImage(image, im.Sha256, false, f.log); err != nil {
		return err
	}
	if f.stopped() {
		return errStopped
	}
	f.writing()
	fmt.Fprintln(f.log, "Запись прошивки, около 3 минут. Не отключайте питание роутера")
	r.run("sysupgrade -n /tmp/daze-firmware.bin", nil, f.log, time.Minute)
	return nil
}

type scanned struct {
	URL, Host, Title, Text string
	Passwords, Files       int
	Score                  int
	Ready                  bool
	Items                  []struct {
		Text  string
		Score int
	}
}

// ownPage: пароль вводится только на странице самого роутера, даже если она открыта по имени, а не по адресу
func (f *first) ownPage(host string) bool {
	if host == f.host {
		return true
	}
	ips, err := net.LookupHost(host)
	if err != nil {
		return false
	}
	for _, ip := range ips {
		if ip == f.host {
			return true
		}
	}
	return false
}

var plain = regexp.MustCompile(`[^a-z0-9а-яё]+`)

// modelSeen: на страницах роутера встретился номер выбранной модели. Ревизию страницы обычно не показывают
func modelSeen(name, text string) bool {
	text = plain.ReplaceAllString(strings.ToLower(text), "")
	numbers, words := 0, true
	for _, w := range strings.Fields(strings.ToLower(name)) {
		w = plain.ReplaceAllString(w, "")
		words = words && strings.Contains(text, w)
		if len(w) < 3 || !strings.ContainsAny(w, "0123456789") || regexp.MustCompile(`^(v|rev|ver)[0-9.]+$`).MatchString(w) {
			continue
		}
		numbers++
		if !strings.Contains(text, w) {
			return false
		}
	}
	return numbers > 0 || words && len(name) > 5 // в названии нет номера: должны встретиться все слова
}

// start открывает роутер. Часть роутеров спрашивает пароль средствами браузера, а не своей страницей
func (f *first) start(b *Browser) error {
	u := url.URL{Scheme: "http", Host: f.host, Path: "/"}
	if f.port != "" {
		u.Host += ":" + f.port
	}
	c := &http.Client{Timeout: 6 * time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if res, err := c.Get(u.String()); err == nil {
		res.Body.Close()
		if res.StatusCode == 401 && res.Header.Get("WWW-Authenticate") != "" && f.password != "" {
			if strings.HasPrefix(strings.ToLower(res.Header.Get("WWW-Authenticate")), "basic") {
				b.signIn(u.String(), f.login(), f.password)
			} else {
				u.User = url.UserPassword(f.login(), f.password)
			}
		}
	}
	return b.open(u.String())
}

// enter заполняет страницу входа
func (f *first) enter(b *Browser) {
	if b.do("focus", "user") == "ok" {
		b.typeText(f.login())
	}
	if b.do("focus", "password") == "ok" {
		b.typeText(f.password)
		if b.do("enter", nil) != "ok" {
			b.pressEnter()
		}
	}
	time.Sleep(3 * time.Second)
}

func (f *first) login() string {
	if f.user != "" {
		return f.user
	}
	return "admin"
}

// answers: роутер ещё на связи. После начала записи он перезагружается и замолкает
func (f *first) answers() bool {
	ports := []string{"80", "443"}
	if f.port != "" {
		ports = []string{f.port}
	}
	for _, p := range ports {
		c := &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		scheme := map[bool]string{true: "https", false: "http"}[p == "443"]
		if res, err := c.Get(scheme + "://" + net.JoinHostPort(f.host, p) + "/"); err == nil {
			res.Body.Close()
			return true
		} else if strings.Contains(err.Error(), "certificate") {
			return true
		}
	}
	return false
}

const byHand = "Программа не нашла раздел обновления прошивки. В открытом окне войдите в настройки роутера и откройте этот раздел. Когда появится поле выбора файла, программа продолжит сама"

// overWeb проходит веб-интерфейс роутера так, как это сделал бы человек: вход, раздел обновления, выбор файла, подтверждение.
// Где не справилась, просит открыть нужный раздел в том же окне и продолжает с этого места
func (f *first) overWeb(path string) error {
	b, err := openBrowser()
	if err != nil {
		return manualErr(err.Error() + ". Ничего не изменено. Скачанный файл загрузите в веб-интерфейсе роутера вручную")
	}
	defer b.Close()
	b.auto(true)
	if err = f.start(b); err != nil {
		return manualErr("Веб-интерфейс роутера не открывается. Ничего не изменено. Проверьте адрес и подключение к роутеру")
	}
	fmt.Fprintln(f.log, "Открыт веб-интерфейс роутера")
	if err = f.findUpload(b); err != nil {
		return err
	}
	fmt.Fprintln(f.log, "Найден раздел обновления прошивки")
	var file string
	if err = b.page("file", nil, &file); err != nil || file == "" {
		return manualErr("Поле выбора файла исчезло. Ничего не изменено. Повторите установку")
	}
	before := scanned{}
	b.page("scan", nil, &before)
	b.do("remember", nil)
	b.auto(true)
	if err = b.call("DOM.setFileInputFiles", map[string]any{"files": []string{path}, "objectId": file}, b.session, nil); err != nil {
		return manualErr("Не удалось выбрать файл на странице роутера. Ничего не изменено. Загрузите скачанный файл вручную")
	}
	fmt.Fprintln(f.log, "Выбран файл прошивки")
	time.Sleep(1500 * time.Millisecond)
	return f.upload(b, before)
}

func (f *first) findUpload(b *Browser) error {
	clicked, all, model := map[string]int{}, "", f.sure
	logins, idle, hand, last := 0, 0, false, ""
	for end := time.Now().Add(15 * time.Minute); time.Now().Before(end); time.Sleep(900 * time.Millisecond) {
		if f.stopped() {
			return errStopped
		}
		var s scanned
		if err := b.page("scan", nil, &s); err != nil {
			if errors.Is(err, errBrowser) {
				return manualErr("Окно управления роутером закрыто. Ничего не изменено. Повторите установку или загрузите скачанный файл вручную")
			}
			continue // страница ещё загружается
		}
		if !s.Ready {
			if idle++; idle < 12 {
				continue
			}
		}
		all += "\n" + s.Title + "\n" + s.Text
		if len(all) > 1<<21 {
			all = all[len(all)-1<<20:]
		}
		// Поле есть, но по надписям неясно, для чего оно: принимаем, если к нему привёл раздел прошивки или сам человек
		if s.Files > 0 && s.Passwords == 0 && f.ownPage(s.Host) && (s.Score > 1 || hand || last != "") {
			if model = model || modelSeen(f.name, all); !model {
				return sureErr
			}
			return nil
		}
		if hand {
			continue
		}
		if s.Passwords > 0 {
			if s.Passwords == 1 && logins < 2 && f.password != "" && f.ownPage(s.Host) {
				logins++
				f.enter(b)
				continue
			}
			hand = true
			fmt.Fprintln(f.log, "Автоматический вход не выполнен. Войдите в настройки роутера в открытом окне и откройте раздел обновления прошивки, программа продолжит сама")
		} else {
			best := -1
			for i, x := range s.Items {
				if clicked[x.Text] == 0 && (best < 0 || x.Score > s.Items[best].Score) {
					best = i
				}
			}
			if best >= 0 && len(clicked) < 40 && f.ownPage(s.Host) {
				idle = 0
				x := s.Items[best]
				clicked[x.Text]++
				if b.do("click", best) == "ok" {
					fmt.Fprintln(f.log, "Раздел:", x.Text)
					if last = ""; x.Score > 1 {
						last = x.Text
					}
				}
				continue
			}
			if idle++; idle < 6 {
				continue
			}
			hand = true
			fmt.Fprintln(f.log, byHand)
		}
		b.auto(false)
	}
	return manualErr("Раздел обновления прошивки не найден. Ничего не изменено. Загрузите скачанный файл в веб-интерфейсе роутера вручную")
}

var (
	refusal = regexp.MustCompile(`(?i)invalid|incorrect|wrong|corrupt|not support|unsupport|illegal|mismatch|does not|fail|error|неверн|некорректн|ошибк|не поддерж|не подход|повреж|не удалось|не соответств|错误|失败`)
	warning = regexp.MustCompile(`(?i)do not|don.t|may |might |can cause|please wait|не отключ|не выключ|может|подожд|дождит`)
)

// newRefusal – сообщение об отказе, которого не было до отправки файла. Предупреждения «не отключайте питание» отказом не считаются
func newRefusal(before, now string) string {
	old := map[string]bool{}
	for _, l := range strings.Split(before, "\n") {
		old[strings.TrimSpace(l)] = true
	}
	for _, l := range strings.Split(now, "\n") {
		if l = strings.TrimSpace(l); l != "" && !old[l] && len(l) < 400 && refusal.MatchString(l) && !warning.MatchString(l) {
			return l
		}
	}
	return ""
}

func (f *first) upload(b *Browser, before scanned) error {
	sent, silent, refused, since := false, 0, "", time.Now()
	broken, told, agreed := 0, false, 0 // страница может смениться, поэтому счёт подтверждений ведём здесь
	for start := time.Now(); time.Since(start) < 10*time.Minute; time.Sleep(time.Second) {
		if !sent {
			if t := b.do("send", nil); t != "" {
				fmt.Fprintln(f.log, "Нажата кнопка:", t)
				fmt.Fprintln(f.log, "Передача прошивки. Не отключайте питание роутера")
				sent = true
				f.writing()
				continue
			}
			if t := b.do("confirm", nil); t != "" { // страница сама начала проверку файла и спрашивает подтверждение
				sent = true
				f.writing()
				fmt.Fprintln(f.log, "Подтверждено:", t)
				continue
			}
			if f.stopped() {
				return errStopped
			}
			if time.Since(start) > 15*time.Second && !told {
				told = true
				b.auto(false)
				fmt.Fprintln(f.log, "Файл выбран. Нажмите в открытом окне кнопку обновления прошивки")
			}
		} else if agreed < 4 {
			if t := b.do("confirm", nil); t != "" {
				agreed++
				fmt.Fprintln(f.log, "Подтверждено:", t)
			}
		}
		if f.answers() {
			silent = 0
		} else if silent++; silent >= 3 {
			f.writing()
			fmt.Fprintln(f.log, "Роутер перезагружается. Запись занимает до 5 минут, не отключайте питание")
			return nil
		}
		var s scanned
		if b.page("scan", nil, &s) == nil && silent == 0 {
			if broken++; !strings.HasPrefix(s.URL, "chrome-error:") {
				broken = 0
			} else if broken > 15 {
				return manualErr("Роутер прервал передачу файла. Подождите 5 минут, не отключая питание. Если открывается прежний веб-интерфейс, прошивка не записана: повторите установку или загрузите скачанный файл вручную")
			}
			now := newRefusal(before.Text, s.Text+"\n"+strings.Join(b.asked(), "\n"))
			if now == "" || now != refused {
				refused, since = now, time.Now()
			} else if time.Since(since) > 20*time.Second {
				return manualErr("Заводская прошивка не приняла файл: «" + now + "». Если на роутере мигают индикаторы, подождите 5 минут, не отключая питание. Проверьте модель и ревизию, порядок установки приведён на странице модели")
			}
		}
	}
	return manualErr("Роутер не начал перезагрузку. Не отключайте питание ещё 5 минут, затем нажмите «Ожидать подключения». Если открывается прежний веб-интерфейс, прошивка не записана")
}
