package main

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// Модель заводского роутера: что он сам сообщает в сети и на своих страницах, сверяется со всем списком OpenWrt.
// Своих списков и правил для отдельных моделей нет

// grams – слова текста и склейки соседних слов: «EX-1234 v2» и «EX1234» дают одинаковый номер модели.
// Сравниваются целые слова, поэтому EX1234 не совпадёт с EX1234A
func grams(text string) map[string]bool {
	list := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	out := map[string]bool{}
	for i := range list {
		s := ""
		for j := i; j < len(list) && j < i+5; j++ {
			s += list[j]
			out[s] = true
		}
	}
	return out
}

func squash(s string) string { return plain.ReplaceAllString(strings.ToLower(s), "") }

// speed: «AX3000» – класс скорости, его пишут на роутерах разных марок
var speed = regexp.MustCompile(`^(n|ac|ax|be|wifi)[0-9]+$`)

func match(list []overviewItem, text string) []Device {
	have := grams(text)
	type hit struct {
		Device
		key     string
		variant bool
	}
	hits := []hit{}
	for _, p := range list {
		for _, t := range p.Titles {
			short := func(s string) string { s, _, _ = strings.Cut(s, " ("); return squash(s) } // в скобках – пояснения
			vendor, model := squash(t.Vendor), short(t.Model)
			if t.Title != "" { // название целиком, марка отдельно не указана
				vendor, model = "", short(t.Title)
			}
			if model == "" || !have[model] || !strings.ContainsAny(model, "0123456789") && len(model) < 8 {
				continue
			}
			clear := len(model) > 5 && strings.IndexFunc(model, unicode.IsLetter) >= 0 && strings.ContainsAny(model, "0123456789") && !speed.MatchString(model)
			if !clear && (vendor == "" || !have[vendor]) {
				continue
			}
			v := squash(t.Variant)
			hits = append(hits, hit{Device{p.ID, p.Target, t.String()}, model, v != "" && (have[model+v] || have[model+strings.TrimPrefix(v, "v")])})
			break
		}
	}
	out := []Device{}
	for _, h := range hits {
		keep := true
		for _, o := range hits {
			// Более точное название важнее короткого, названная роутером ревизия важнее остальных
			keep = keep && !(len(o.key) > len(h.key) && strings.Contains(o.key, h.key)) && !(o.key == h.key && o.variant && !h.variant)
		}
		if keep {
			out = append(out, h.Device)
		}
	}
	if len(out) > 12 {
		return nil // такой текст ничего не определяет
	}
	return out
}

// upnp спрашивает описание роутера по стандартному протоколу домашней сети. Пароль не нужен
func upnp(host string) string {
	c, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return ""
	}
	defer c.Close()
	ask := "M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 1\r\nST: %s\r\n\r\n"
	for _, to := range []string{"239.255.255.250", host} { // второй вопрос адресован самому роутеру: через VPN общий мог уйти мимо
		for _, st := range []string{"upnp:rootdevice", "urn:schemas-upnp-org:device:InternetGatewayDevice:1"} {
			c.WriteTo([]byte(fmt.Sprintf(ask, st)), &net.UDPAddr{IP: net.ParseIP(to), Port: 1900})
		}
	}
	c.SetReadDeadline(time.Now().Add(2500 * time.Millisecond))
	buf, seen, text := make([]byte, 4096), map[string]bool{}, ""
	for len(seen) < 6 {
		n, from, err := c.ReadFrom(buf)
		if err != nil {
			break
		}
		if ip, _, _ := net.SplitHostPort(from.String()); ip != host {
			continue
		}
		for _, l := range strings.Split(string(buf[:n]), "\n") {
			k, v, _ := strings.Cut(l, ":")
			u, err := url.Parse(strings.TrimSpace(v))
			if !strings.EqualFold(k, "location") || err != nil || u.Hostname() != host || seen[u.String()] {
				continue
			}
			seen[u.String()] = true
			text += describe(readURL(u.String()))
		}
	}
	return text
}

var tag = regexp.MustCompile(`(?is)<(manufacturer|friendlyName|modelName|modelNumber|modelDescription)>([^<]{1,200})<`)

func describe(xml string) (out string) {
	for _, m := range tag.FindAllStringSubmatch(xml, -1) {
		out += m[2] + "\n"
	}
	return
}

// readURL читает страницу вместе с заголовками: модель бывает и в вопросе о пароле
func readURL(u string) string {
	c := &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 4 || r.URL.Hostname() != via[0].URL.Hostname() {
				return http.ErrUseLastResponse
			}
			return nil
		}}
	res, err := c.Get(u)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<18))
	return res.Header.Get("WWW-Authenticate") + "\n" + res.Header.Get("Server") + "\n" + string(body)
}

// identify – модели, которые подходят под сведения роутера. Несколько – ревизии, роутер их обычно не называет
func (f *first) identify(quick bool) (string, []Device, error) {
	if !privateAddr(f.host) {
		return "", nil, errHost
	}
	ver, list, err := overview()
	found := f.identifyIn(list, quick)
	if err != nil && len(f.stock.Models) > 0 {
		err = nil // список OpenWrt недоступен, но возможности заводской прошивки уже известны
	}
	return ver, found, err
}

// identifyIn: quick – только то, что роутер сообщает без пароля, без открытия браузера
func (f *first) identifyIn(list []overviewItem, quick bool) []Device {
	address := "http://" + f.host
	if f.port != "" {
		address += ":" + f.port
	}
	text := upnp(f.host) + "\n" + readURL(address+"/")
	found := f.look(list, text)
	if len(found) > 0 || len(f.stock.Models) > 0 || quick {
		return found
	}
	b, err := launch(true)
	if err != nil {
		return nil // без браузера остаётся ввод модели
	}
	defer b.Close()
	if f.start(b) != nil {
		return nil
	}
	clicked, tried := map[string]bool{}, false
	for end, quiet := time.Now().Add(50*time.Second), 0; time.Now().Before(end) && quiet < 5; time.Sleep(900 * time.Millisecond) {
		var s scanned
		if b.page("scan", nil, &s) != nil || !s.Ready {
			continue
		}
		if found := f.look(list, text+"\n"+s.Title+"\n"+s.Text); len(found) > 0 || len(f.stock.Models) > 0 {
			return found
		}
		if s.Passwords > 0 {
			if s.Passwords > 1 || tried || f.password == "" || !f.ownPage(s.Host) {
				quiet++
				continue
			}
			tried = true
			f.enter(b)
			continue
		}
		quiet++
		for i, x := range s.Items { // модель часто написана только в разделе обновления или системы
			if !clicked[x.Text] && len(clicked) < 12 && f.ownPage(s.Host) {
				clicked[x.Text], quiet = true, 0
				b.do("click", i)
				break
			}
		}
	}
	return nil
}
