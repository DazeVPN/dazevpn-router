package main

import (
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

type localNet struct {
	IP   net.IP
	Real bool // есть аппаратный адрес: не VPN и не туннель
}

func localNets() []localNet {
	out := []localNet{}
	faces, _ := net.Interfaces()
	for _, f := range faces {
		if f.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, _ := f.Addrs()
		for _, x := range addrs {
			if n, ok := x.(*net.IPNet); ok && n.IP.To4() != nil {
				out = append(out, localNet{n.IP, len(f.HardwareAddr) > 0 && f.Flags&net.FlagPointToPoint == 0})
			}
		}
	}
	return out
}

// routes – таблица Windows. Строки одинаковы на любом языке: сеть, маска, шлюз, свой адрес, метрика
func routes() string {
	if runtime.GOOS == "darwin" {
		out, _ := exec.Command("netstat", "-rn", "-f", "inet").Output()
		return macRoutes(string(out), ifaceIP)
	}
	if runtime.GOOS != "windows" {
		return ""
	}
	out, _ := exec.Command("route", "print", "-4", "0.0.0.0").Output()
	return string(out)
}

// routerHosts отбирает адреса роутера: сначала настоящий шлюз, затем первый адрес домашней сети.
// Адреса VPN и самого компьютера пропускаются
func routerHosts(table string, nets []localNet) []string {
	seen, list, isReal := map[string]bool{}, []string{}, map[string]bool{}
	for _, n := range nets {
		seen[n.IP.String()], isReal[n.IP.String()] = true, n.Real
	}
	add := func(s string) {
		if !seen[s] && privateAddr(s) {
			seen[s] = true
			list = append(list, s)
		}
	}
	for _, line := range strings.Split(table, "\n") {
		f := strings.Fields(line)
		if len(f) >= 5 && f[0] == "0.0.0.0" && f[1] == "0.0.0.0" && isReal[f[3]] {
			add(f[2])
		}
	}
	for _, n := range nets {
		if ip := n.IP.To4(); n.Real && ip != nil && ip.IsPrivate() {
			add(fmt.Sprintf("%d.%d.%d.1", ip[0], ip[1], ip[2]))
		}
	}
	return list
}

// findRouters оставляет адреса, которые отвечают как роутер
func findRouters() []string {
	list := routerHosts(routes(), localNets())
	alive := make([]bool, len(list))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i, host := range list {
		for _, port := range []string{"22", "80", "443"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if c, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), 1500*time.Millisecond); err == nil {
					c.Close()
					mu.Lock()
					alive[i] = true
					mu.Unlock()
				}
			}()
		}
	}
	wg.Wait()
	out := []string{}
	for i, host := range list {
		if alive[i] {
			out = append(out, host)
		}
	}
	return out
}

// cleanHost понимает адрес, скопированный из браузера: http://192.168.0.1/index.html
func cleanHost(s string) string {
	s = strings.TrimSpace(s)
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

var brands = []struct {
	name string
	re   *regexp.Regexp
}{
	{"GL.iNet", regexp.MustCompile(`(?i)gl[-.]?inet`)},
	{"OpenWrt", regexp.MustCompile(`(?i)openwrt|cgi-bin/luci/?["' ]`)},
	{"Keenetic", regexp.MustCompile(`(?i)keenetic|netcraze`)},
	{"MikroTik", regexp.MustCompile(`(?i)mikrotik|routeros`)},
	{"ASUS", regexp.MustCompile(`(?i)asuswrt|asusrouter|Main_Login\.asp`)},
	{"Xiaomi", regexp.MustCompile(`(?i)miwifi|xiaoqiang`)},
	{"TP-Link", regexp.MustCompile(`(?i)tp-?link`)},
	{"Mercusys", regexp.MustCompile(`(?i)mercusys|mwlogin`)},
	{"Huawei", regexp.MustCompile(`(?i)huawei`)},
	{"ZTE", regexp.MustCompile(`\bZTE\b|ZXHN`)},
	{"D-Link", regexp.MustCompile(`(?i)d-link`)},
	{"Tenda", regexp.MustCompile(`(?i)tenda`)},
	{"Netis", regexp.MustCompile(`(?i)\bnetis\b`)},
}

func brandOf(text string) string {
	for _, b := range brands {
		if b.re.MatchString(text) {
			return b.name
		}
	}
	return ""
}

// webBrand читает страницу входа роутера без пароля. Марка – только подсказка, решений о прошивке по ней нет
func webBrand(host string) (brand string, answered bool) {
	if !privateAddr(host) {
		return
	}
	c := &http.Client{Timeout: 4 * time.Second,
		Transport: &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 4 || r.URL.Hostname() != host {
				return http.ErrUseLastResponse
			}
			return nil
		}}
	port := ""
	if p := os.Getenv("DAZE_LAB_WEB"); p != "" && os.Getenv("DAZE_LAB") == "1" {
		port = ":" + p
	}
	for _, scheme := range []string{"http", "https"} {
		res, err := c.Get(scheme + "://" + host + port + "/")
		if err != nil {
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<18))
		res.Body.Close()
		answered = true
		if brand = brandOf(fmt.Sprint(res.Header) + res.Request.URL.String() + " " + string(body)); brand != "" {
			return
		}
	}
	return
}

// Check – что ответил роутер. Kind: openwrt, password (нужен пароль), stock (другая прошивка), unknown
type Check struct {
	Kind   string `json:"kind"`
	Brand  string `json:"brand"`
	Latest string `json:"latest"`
	Router *Info  `json:"router"`
}

func checkRouter(host, password string) (Check, error) {
	if !privateAddr(host) {
		return Check{}, errors.New("Укажите адрес роутера в локальной сети. Адрес указан на наклейке роутера")
	}
	brand, web := webBrand(host)
	r, err := dial(host, password)
	if err != nil {
		closed := !errors.Is(err, errPassword)
		switch {
		case brand == "OpenWrt" && closed:
			return Check{}, errors.New("Доступ по SSH отключён. Включите его в веб-интерфейсе OpenWrt: System, Administration, SSH Access")
		case brand != "" && brand != "OpenWrt":
			return Check{Kind: "stock", Brand: brand}, nil
		case closed && web:
			return Check{Kind: "stock"}, nil
		case closed:
			return Check{}, err
		case password != "":
			return Check{}, err
		case brand == "OpenWrt":
			return Check{Kind: "password", Brand: brand}, nil
		}
		return Check{Kind: "unknown"}, nil
	}
	defer r.Close()
	i := r.info()
	if i.OpenWrt == "" {
		if brand == "OpenWrt" {
			brand = ""
		}
		return Check{Kind: "stock", Brand: brand}, nil
	}
	c := Check{Kind: "openwrt", Router: &i}
	if v, err := stable(); err == nil && !i.Temporary && newer(i.OpenWrt, v) {
		c.Latest = v
	}
	return c, nil
}
