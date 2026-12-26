package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"encoding/base64"
)

// Восстановление по сети: загрузчик роутера с нажатой кнопкой Reset сам запрашивает файл у компьютера с заданным адресом.
// Имя файла у каждой модели своё, поэтому чужой роутер эту прошивку не получит

type tftpServer struct {
	conn  net.PacketConn
	name  string
	image []byte
	own   net.IP // отвечать только с адреса, к которому обратился роутер: у компьютера их два
	log   io.Writer
}

func newTftp(name, own string, image []byte, log io.Writer) (*tftpServer, error) {
	addr := "0.0.0.0:69"
	if p := os.Getenv("DAZE_LAB_TFTP"); p != "" && os.Getenv("DAZE_LAB") == "1" {
		addr = p
	}
	c, err := net.ListenPacket("udp4", addr)
	if err != nil {
		return nil, manualErr("Порт TFTP занят другой программой. На роутере ничего не изменено. Закройте другие программы TFTP и повторите")
	}
	return &tftpServer{c, name, image, net.ParseIP(own), log}, nil
}

// serve ждёт запрос роутера и передаёт файл целиком. Возвращается после подтверждения последнего блока
func (t *tftpServer) serve(limit time.Duration, stopped func() bool, started func()) error {
	buf, strange := make([]byte, 1024), map[string]bool{}
	for end := time.Now().Add(limit); time.Now().Before(end); {
		if stopped() {
			return errStopped
		}
		t.conn.SetReadDeadline(time.Now().Add(time.Second))
		n, from, err := t.conn.ReadFrom(buf)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && !ne.Timeout() {
				time.Sleep(200 * time.Millisecond) // Windows сообщает так о прошлой неудачной отправке
			}
			continue
		}
		f := strings.Split(string(buf[:n]), "\x00")
		if n < 4 || buf[0] != 0 || buf[1] != 1 || len(f) < 3 {
			continue
		}
		// Код операции 0,1: первый кусок пуст, второй начинается с байта 1
		name := strings.TrimPrefix(f[1], "\x01")
		if host, _, _ := net.SplitHostPort(from.String()); !privateAddr(host) {
			continue
		}
		if base := name[strings.LastIndexAny(name, `/\`)+1:]; !strings.EqualFold(base, t.name) {
			if c, err := t.reply(from); err == nil {
				c.Write([]byte("\x00\x05\x00\x01not found\x00"))
				c.Close()
			}
			if !strange[base] {
				strange[base] = true
				fmt.Fprintf(t.log, "Устройство запросило другой файл: %q. Файл не передан, проверьте выбранную модель\n", base)
			}
			continue
		}
		started()
		fmt.Fprintln(t.log, "Роутер запросил прошивку, выполняется передача")
		if err = t.sendFile(from, f[3:]); err == nil {
			return nil
		}
		fmt.Fprintln(t.log, "Передача прервана, ожидается повторный запрос роутера")
		end = time.Now().Add(limit)
	}
	return manualErr("Роутер не запросил прошивку. На роутере ничего не изменено. Проверьте, что кабель подключён к порту LAN, и повторите включение с нажатой кнопкой Reset")
}

func (t *tftpServer) reply(to net.Addr) (*net.UDPConn, error) {
	return net.DialUDP("udp4", &net.UDPAddr{IP: t.own}, to.(*net.UDPAddr))
}

func (t *tftpServer) sendFile(to net.Addr, options []string) error {
	c, err := t.reply(to)
	if err != nil {
		return err
	}
	defer c.Close()
	size, reply := 512, []byte{0, 6}
	for i := 0; i+1 < len(options); i += 2 {
		switch k := strings.ToLower(options[i]); k {
		case "blksize":
			if v, err := strconv.Atoi(options[i+1]); err == nil && v >= 8 {
				size = min(v, 1468)
				reply = append(reply, fmt.Sprintf("blksize\x00%d\x00", size)...)
			}
		case "tsize":
			reply = append(reply, fmt.Sprintf("tsize\x00%d\x00", len(t.image))...)
		case "timeout":
			reply = append(reply, "timeout\x00"+options[i+1]+"\x00"...)
		}
	}
	if len(reply) > 2 {
		if err = exchange(c, reply, 0); err != nil {
			return err
		}
	}
	for at, block, part := 0, uint16(1), 0; ; block++ {
		data := t.image[at:min(at+size, len(t.image))]
		if err = exchange(c, append([]byte{0, 3, byte(block >> 8), byte(block)}, data...), block); err != nil {
			return err
		}
		if at += len(data); at*4/len(t.image) > part {
			part = at * 4 / len(t.image)
			fmt.Fprintf(t.log, "Передано %d%%\n", part*25)
		}
		if len(data) < size {
			return nil
		}
	}
}

func exchange(c *net.UDPConn, packet []byte, block uint16) error {
	buf := make([]byte, 600)
	for try := 0; try < 8; try++ {
		if _, err := c.Write(packet); err != nil {
			time.Sleep(300 * time.Millisecond)
			continue
		}
		c.SetReadDeadline(time.Now().Add(time.Second))
		for {
			n, err := c.Read(buf)
			if err != nil {
				break
			}
			if n >= 4 && buf[1] == 5 {
				return errors.New("refused")
			}
			if n >= 4 && buf[1] == 4 && binary.BigEndian.Uint16(buf[2:]) == block {
				return nil
			}
		}
	}
	return errors.New("timeout")
}

// ifaceFor – сетевая карта, через которую компьютер подключён к роутеру
func ifaceFor(host string) *net.Interface {
	if host == "" { // роутер в списке не найден или выключен: берём карту домашней сети
		if list := routerHosts(routes(), localNets()); len(list) > 0 {
			host = list[0]
		}
	}
	faces, _ := net.Interfaces()
	for i, f := range faces {
		addrs, _ := f.Addrs()
		for _, x := range addrs {
			if n, ok := x.(*net.IPNet); ok && n.IP.To4() != nil && n.Contains(net.ParseIP(host)) && len(f.HardwareAddr) > 0 && f.Flags&net.FlagUp != 0 {
				return &faces[i]
			}
		}
	}
	return nil
}

func hasAddr(ip string) bool {
	for _, n := range localNets() {
		if n.IP.String() == ip {
			return true
		}
	}
	return false
}

// addressScript добавляет компьютеру второй адрес и убирает его, когда исчезнет файл flag или через 20 минут.
// Прежний адрес и автоматическое получение настроек остаются
func addressScript(system string, f *net.Interface, ip, flag, program string) string {
	if system == "windows" {
		q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
		return fmt.Sprintf(`$ProgressPreference='SilentlyContinue'
netsh interface ipv4 set interface %[1]d dhcpstaticipcoexistence=enabled
netsh interface ipv4 add address %[1]d %[2]s 255.255.255.0 store=active
netsh advfirewall firewall add rule name="DazeVPN Router TFTP" dir=in action=allow protocol=UDP localport=69 program=%[4]s
for($i=0;($i -lt 1200) -and (Test-Path -LiteralPath %[3]s);$i++){Start-Sleep 1}
netsh advfirewall firewall delete rule name="DazeVPN Router TFTP"
netsh interface ipv4 delete address %[1]d %[2]s
netsh interface ipv4 set interface %[1]d dhcpstaticipcoexistence=disabled`, f.Index, ip, q(flag), q(program))
	}
	q := "'" + strings.ReplaceAll(flag, "'", `'\''`) + "'"
	add, del := fmt.Sprintf("/sbin/ifconfig %s alias %s 255.255.255.0", f.Name, ip), fmt.Sprintf("/sbin/ifconfig %s -alias %s", f.Name, ip)
	if system == "linux" {
		add, del = fmt.Sprintf("ip addr add %s/24 dev %s", ip, f.Name), fmt.Sprintf("ip addr del %s/24 dev %s", ip, f.Name)
	}
	return fmt.Sprintf("%s; n=0; while [ -e %s ] && [ $n -lt 1200 ]; do sleep 1; n=$((n+1)); done; %s", add, q, del)
}

// elevated запускает скрипт с правами администратора: система сама спрашивает разрешение
func elevated(system, script string) *exec.Cmd {
	lab := os.Getenv("DAZE_LAB") == "1"
	switch {
	case system == "windows":
		u := utf16.Encode([]rune(script))
		raw := make([]byte, 0, len(u)*2)
		for _, x := range u {
			raw = binary.LittleEndian.AppendUint16(raw, x)
		}
		return exec.Command("powershell", "-NoProfile", "-WindowStyle", "Hidden", "-Command",
			"Start-Process powershell -Verb RunAs -WindowStyle Hidden -ErrorAction Stop -ArgumentList '-NoProfile','-EncodedCommand','"+base64.StdEncoding.EncodeToString(raw)+"'")
	case system == "darwin" && !lab:
		return exec.Command("osascript", "-e", `do shell script "`+strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(script)+`" with prompt "DazeVPN: временный сетевой адрес для записи прошивки роутера" with administrator privileges`)
	}
	return exec.Command("sudo", "-n", "sh", "-c", script)
}

// borrowAddress даёт компьютеру адрес, по которому роутер ищет файл. Не вышло – человек может задать его сам
func borrowAddress(host, ip string, log io.Writer) (giveBack func(), err error) {
	if hasAddr(ip) {
		return func() {}, nil
	}
	f := ifaceFor(host)
	if f == nil {
		return func() {}, errors.New("Не определена сетевая карта, через которую подключён роутер")
	}
	flag := filepath.Join(os.TempDir(), fmt.Sprintf("daze-address-%d", time.Now().UnixNano()))
	if err = os.WriteFile(flag, nil, 0o600); err != nil {
		return func() {}, err
	}
	giveBack = func() {
		os.Remove(flag)
		for i := 0; i < 20 && hasAddr(ip); i++ {
			time.Sleep(500 * time.Millisecond)
		}
	}
	program, _ := os.Executable()
	fmt.Fprintln(log, "Требуется разрешение администратора: компьютеру временно добавляется адрес", ip)
	cmd := elevated(runtime.GOOS, addressScript(runtime.GOOS, f, ip, flag, program))
	if err = cmd.Start(); err != nil {
		return giveBack, err
	}
	over := make(chan error, 1)
	go func() { over <- cmd.Wait() }()
	for i := 0; i < 180; i++ {
		if hasAddr(ip) {
			fmt.Fprintln(log, "Временный адрес добавлен. После установки он удаляется автоматически")
			return giveBack, nil
		}
		select {
		case err = <-over:
			if err != nil || runtime.GOOS != "windows" {
				return giveBack, errors.New("Разрешение не получено")
			}
			over = nil // в Windows скрипт работает отдельно
		case <-time.After(time.Second):
		}
	}
	return giveBack, errors.New("Адрес не добавлен")
}

func (f *first) overNetwork(image []byte) error {
	way := allMethods().Tftp[f.id]
	giveBack, err := borrowAddress(f.host, way[1], f.log)
	defer giveBack()
	if err != nil {
		fmt.Fprintf(f.log, "%v. Задайте адрес вручную в параметрах сетевого адаптера: IP %s, маска 255.255.255.0. Программа продолжит работу автоматически\n", err, way[1])
		for i := 0; !hasAddr(way[1]); i++ {
			if f.stopped() {
				return errStopped
			}
			if i > 900 {
				return manualErr("Адрес компьютера не изменён. На роутере ничего не изменено. Повторите установку или выполните порядок, указанный на странице модели")
			}
			time.Sleep(time.Second)
		}
	}
	t, err := newTftp(way[0], way[1], image, f.log)
	if err != nil {
		return err
	}
	defer t.conn.Close()
	fmt.Fprintln(f.log, "\n1. Подключите компьютер кабелем к порту LAN и отключите питание роутера")
	fmt.Fprintln(f.log, "2. Нажмите и удерживайте кнопку Reset, включите питание")
	fmt.Fprintln(f.log, "3. Удерживайте кнопку, пока здесь не появится сообщение о передаче прошивки, обычно 10–20 секунд")
	if err = t.serve(10*time.Minute, f.stopped, f.writing); err != nil {
		return err
	}
	fmt.Fprintln(f.log, "Прошивка передана. Отпустите кнопку Reset. Запись занимает до 5 минут, не отключайте питание")
	return nil
}
