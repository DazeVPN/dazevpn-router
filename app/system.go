package main

import (
	"net"
	"os/exec"
	"runtime"
	"strings"
)

// openPath открывает страницу или файл обычной программой системы
func openPath(path string) {
	switch runtime.GOOS {
	case "windows":
		exec.Command("rundll32", "url.dll,FileProtocolHandler", path).Start()
	case "darwin":
		exec.Command("open", path).Start()
	}
}

// showFile показывает скачанный файл в папке
func showFile(path string) {
	switch runtime.GOOS {
	case "windows":
		exec.Command("explorer", "/select,", path).Start()
	case "darwin":
		exec.Command("open", "-R", path).Start()
	}
}

// macRoutes приводит таблицу macOS (default, шлюз, флаги, сетевая карта) к виду таблицы Windows
func macRoutes(table string, own func(iface string) string) string {
	out := ""
	for _, line := range strings.Split(table, "\n") {
		f := strings.Fields(line)
		if len(f) >= 4 && f[0] == "default" && net.ParseIP(f[1]).To4() != nil {
			if ip := own(f[3]); ip != "" {
				out += "0.0.0.0 0.0.0.0 " + f[1] + " " + ip + " 0\n"
			}
		}
	}
	return out
}

func ifaceIP(name string) string {
	f, err := net.InterfaceByName(name)
	if err != nil {
		return ""
	}
	addrs, _ := f.Addrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
			return n.IP.String()
		}
	}
	return ""
}
