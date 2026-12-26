package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Router – подключение к роутеру по SSH внутри домашней сети
type Router struct {
	c    *ssh.Client
	Addr string
}

var errPassword = errors.New("Неверный пароль")

// Программа ходит только в домашнюю сеть: пароль роутера не должен уйти наружу
func privateAddr(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && ip.To4() != nil && (ip.IsPrivate() || ip.IsLoopback() && os.Getenv("DAZE_LAB") == "1")
}

func dial(host, password string) (*Router, error) {
	if !privateAddr(host) {
		return nil, errors.New("Укажите адрес роутера в локальной сети. Адрес указан на наклейке роутера")
	}
	port := "22"
	if p := os.Getenv("DAZE_LAB_PORT"); p != "" {
		port = p
	}
	// Ключ роутера меняется с каждой прошивкой, сравнивать его не с чем. Поэтому только прямой провод или Wi-Fi дома
	cfg := &ssh.ClientConfig{User: "root", HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 8 * time.Second,
		Auth: []ssh.AuthMethod{ssh.Password(password), ssh.KeyboardInteractive(func(_, _ string, q []string, _ []bool) ([]string, error) {
			a := make([]string, len(q))
			for i := range a {
				a[i] = password
			}
			return a, nil
		})}}
	c, err := connect(net.JoinHostPort(host, port), cfg)
	if err != nil {
		if strings.Contains(err.Error(), "unable to authenticate") {
			return nil, errPassword
		}
		return nil, errors.New("Роутер не отвечает. Проверьте адрес и подключение компьютера к роутеру")
	}
	return &Router{c, host}, nil
}

// connect ограничивает и приветствие SSH: роутер во время загрузки принимает соединение и молчит, ssh.Dial ждал бы бесконечно
func connect(addr string, cfg *ssh.ClientConfig) (*ssh.Client, error) {
	c, err := net.DialTimeout("tcp", addr, cfg.Timeout)
	if err != nil {
		return nil, err
	}
	c.SetDeadline(time.Now().Add(2 * cfg.Timeout))
	conn, chans, reqs, err := ssh.NewClientConn(c, addr, cfg)
	if err != nil {
		c.Close()
		return nil, err
	}
	c.SetDeadline(time.Time{})
	return ssh.NewClient(conn, chans, reqs), nil
}

func (r *Router) Close() { r.c.Close() }

// oneWriter: вывод и ошибки приходят одновременно, писать их вместе можно только по очереди
type oneWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (o *oneWriter) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.w.Write(p)
}

// run выполняет команду. Ввод идёт через stdin, поэтому пароли и ссылки не попадают в список процессов
func (r *Router) run(cmd string, in io.Reader, out io.Writer, limit time.Duration) (int, error) {
	s, err := r.c.NewSession()
	if err != nil {
		return -1, errors.New("Связь с роутером оборвалась")
	}
	defer s.Close()
	w := &oneWriter{w: out}
	s.Stdin, s.Stdout, s.Stderr = in, w, w
	done := make(chan error, 1)
	go func() { done <- s.Run(cmd) }()
	select {
	case err = <-done:
	case <-time.After(limit):
		return -1, errors.New("Превышено время ожидания ответа роутера")
	}
	var ee *ssh.ExitError
	if errors.As(err, &ee) {
		return ee.ExitStatus(), nil
	}
	if err != nil {
		return -1, errors.New("Связь с роутером оборвалась")
	}
	return 0, nil
}

func (r *Router) text(cmd string) string {
	var b bytes.Buffer
	r.run(cmd, nil, &b, 20*time.Second)
	return strings.TrimSpace(b.String())
}

func (r *Router) put(path string, data io.Reader, mode string) error {
	var b bytes.Buffer
	code, err := r.run(fmt.Sprintf("umask 077; cat > %s && chmod %s %s", path, mode, path), data, &b, 5*time.Minute)
	if err == nil && code != 0 {
		err = errors.New("Не удалось передать файл на роутер")
	}
	return err
}

type Info struct {
	OpenWrt   string `json:"openwrt"`
	Board     string `json:"board"`
	Target    string `json:"target"`
	Model     string `json:"model"`
	Temporary bool   `json:"temporary"` // initramfs: после перезагрузки всё пропадёт
	Installed bool   `json:"installed"`
}

func (r *Router) info() Info {
	return Info{
		OpenWrt:   r.text(`. /etc/openwrt_release 2>/dev/null && [ "$DISTRIB_ID" = OpenWrt ] && [ ! -e /etc/glversion ] && echo "$DISTRIB_RELEASE"`),
		Board:     r.text("cat /tmp/sysinfo/board_name 2>/dev/null"),
		Target:    r.text(`. /etc/openwrt_release 2>/dev/null && echo "$DISTRIB_TARGET"`),
		Model:     r.text("cat /tmp/sysinfo/model 2>/dev/null"),
		Temporary: r.text(`grep -qE '^[^ ]+ / (tmpfs|ramfs) ' /proc/mounts && echo yes`) == "yes",
		Installed: r.text("[ -x /usr/bin/daze-router ] && echo yes") == "yes",
	}
}

var linkRe = regexp.MustCompile(`^https://sub\.dazevpn\.com/api/happ/router/[A-Za-z0-9_-]{8,256}$`)

var errLink = errors.New("Некорректная ссылка. Чтобы получить ссылку для роутера, нажмите в карточке профиля «В чат», затем в сообщении бота – «Автоустановка»")

func goodLink(s string) bool {
	return linkRe.MatchString(s) || os.Getenv("DAZE_LAB") == "1" && regexp.MustCompile(`^http://[0-9.:]+/[a-z]+$`).MatchString(s)
}

// installVPN передаёт установщик и запускает его. Согласие человек дал в окне программы
func (r *Router) installVPN(link string, log io.Writer) error {
	if link = strings.TrimSpace(link); !goodLink(link) {
		return errLink
	}
	r.text("mkdir -p /tmp/daze-setup")
	for _, f := range []string{"daze-router.sh", "daze-router-check.sh"} {
		data, err := assets.ReadFile("assets/" + f)
		if err != nil {
			return err
		}
		if err = r.put("/tmp/daze-setup/"+f, bytes.NewReader(data), "700"); err != nil {
			return err
		}
	}
	env := "DAZE_YES=1"
	if os.Getenv("DAZE_LAB") == "1" {
		env += " DAZE_LAB=1"
	}
	code, err := r.run(`read -r L; `+env+` sh /tmp/daze-setup/daze-router.sh install "$L"`, strings.NewReader(link+"\n"), log, 10*time.Minute)
	if err == nil && code != 0 {
		err = errors.New("Установка не завершена, причина указана в журнале")
	}
	return err
}

var commands = map[string]string{"status": "status", "on": "on", "off": "off", "update": "update", "remove": "uninstall"}

func (r *Router) command(name string, log io.Writer) error {
	arg, ok := commands[name]
	if !ok {
		return errors.New("Неизвестная команда")
	}
	code, err := r.run("DAZE_YES=1 daze-router "+arg, nil, log, 3*time.Minute)
	if err == nil && code != 0 && name != "status" {
		err = errors.New("Команда не выполнена, причина указана в журнале")
	}
	return err
}

// writeFirmware ставит постоянную OpenWrt поверх временной на любой модели. Проверок три: плата, сумма файла, проверка самой
// OpenWrt. Если плата не нашлась в списке, человек выбирает модель сам (id), и решает проверка OpenWrt
func (r *Router) writeFirmware(id, target, dir string, log io.Writer) error {
	i := r.info()
	if i.OpenWrt == "" {
		return manualErr("Официальная OpenWrt на роутере не обнаружена. Ничего не записано. Подберите прошивку вручную")
	}
	if !i.Temporary {
		return errors.New("На роутере уже установлена постоянная прошивка OpenWrt. Ничего не записано")
	}
	var im owImage
	var image []byte
	var err error
	if id == "" {
		im, image, err = permanent(i, dir, log)
	} else {
		if target != i.Target {
			return manualErr("Выбранная модель построена на другой платформе. Ничего не записано. Проверьте модель и ревизию на наклейке")
		}
		var base string
		if _, im, base, err = chosen(id, target, "sysupgrade"); err == nil {
			fmt.Fprintln(log, "Загрузка OpenWrt с openwrt.org")
			image, err = checked(base+im.Name, im.Sha256)
		}
	}
	if err != nil {
		return err
	}
	if err := r.checkImage(image, im.Sha256, id != "", log); err != nil {
		return err
	}
	fmt.Fprintln(log, "Запись прошивки, около 3 минут. Не отключайте питание роутера")
	r.run("sysupgrade -n /tmp/daze-firmware.bin", nil, log, time.Minute) // связь обрывается сама, это норма
	return nil
}

// checkImage кладёт файл в память роутера и просит саму OpenWrt его проверить. Постоянная память не меняется
func (r *Router) checkImage(image []byte, sum string, byHand bool, log io.Writer) error {
	fmt.Fprintln(log, "Передача прошивки на роутер")
	if err := r.put("/tmp/daze-firmware.bin", bytes.NewReader(image), "600"); err != nil {
		return err
	}
	if got := strings.Fields(r.text("sha256sum /tmp/daze-firmware.bin")); len(got) == 0 || got[0] != sum {
		return errors.New("Ошибка передачи прошивки. Ничего не записано")
	}
	var b bytes.Buffer
	if code, err := r.run("sysupgrade -T /tmp/daze-firmware.bin", nil, &b, time.Minute); err != nil || code != 0 {
		fmt.Fprintln(log, strings.TrimSpace(b.String()))
		return manualErr("OpenWrt отклонила файл прошивки. Ничего не записано. Проверьте модель и ревизию на наклейке и подберите прошивку вручную")
	}
	// Модель выбрал человек: без сведений о модели внутри файла OpenWrt не заметила бы ошибку
	if byHand && strings.Contains(b.String(), "metadata not") {
		return manualErr("Файл не содержит сведений о модели, проверить его автоматически нельзя. Ничего не записано. Скачайте файл и установите его в веб-интерфейсе роутера")
	}
	return nil
}

type Home struct{ Password, WifiName, WifiPassword, PppoeUser, PppoePassword string }

func (h Home) valid() error {
	if len(h.Password) < 8 || len(h.WifiPassword) < 8 || h.WifiName == "" || len(h.WifiPassword) > 63 || len(h.WifiName) > 32 {
		return errors.New("Требования: пароль роутера и пароль Wi-Fi – не менее 8 символов, имя Wi-Fi – не более 32")
	}
	if strings.ContainsAny(h.Password+h.WifiName+h.WifiPassword+h.PppoeUser+h.PppoePassword, "\r\n\x00") {
		return errors.New("Поле содержит недопустимый перенос строки")
	}
	return nil
}

// setup – пароль, Wi-Fi и интернет новой OpenWrt. Значения идут через stdin построчно
func (r *Router) setup(h Home, log io.Writer) error {
	if err := h.valid(); err != nil {
		return err
	}
	all := []string{h.Password, h.WifiName, h.WifiPassword, h.PppoeUser, h.PppoePassword}
	code, err := r.run(setupScript, strings.NewReader(strings.Join(all, "\n")+"\n"), log, 2*time.Minute)
	if err == nil && code != 0 {
		err = errors.New("Не удалось сохранить настройки")
	}
	return err
}

const setupScript = `IFS= read -r P; IFS= read -r N; IFS= read -r W; IFS= read -r U; IFS= read -r S
printf '%s\n%s\n' "$P" "$P" | passwd root >/dev/null 2>&1 || exit 1
for d in $(uci show wireless 2>/dev/null | sed -n 's/^wireless\.\([^.=]*\)=wifi-device$/\1/p'); do
  uci set "wireless.$d.disabled=0"; uci set "wireless.$d.country=RU"
done
for i in $(uci show wireless 2>/dev/null | sed -n 's/^wireless\.\([^.=]*\)=wifi-iface$/\1/p'); do
  uci set "wireless.$i.ssid=$N"; uci set "wireless.$i.encryption=psk2"; uci set "wireless.$i.key=$W"; uci set "wireless.$i.disabled=0"
done
if [ -n "$U" ]; then
  uci set network.wan.proto=pppoe; uci set "network.wan.username=$U"; uci set "network.wan.password=$S"
fi
uci commit || exit 1
echo "Пароль, Wi-Fi и интернет настроены"
wifi reload >/dev/null 2>&1
[ -z "$U" ] || ifup wan >/dev/null 2>&1
n=0; while [ $n -lt 45 ] && ! ifstatus wan 2>/dev/null | grep -q '"up": true'; do sleep 1; n=$((n + 1)); done
[ $n -lt 45 ] || echo "Подключение к интернету не установлено. Проверьте кабель и данные провайдера"
exit 0`
