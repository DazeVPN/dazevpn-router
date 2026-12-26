package main

import (
	"net"
	"strings"
	"testing"
)

func TestRouterHosts(t *testing.T) {
	nets := []localNet{{net.ParseIP("172.19.0.1"), false}, {net.ParseIP("192.168.8.108"), true}, {net.ParseIP("172.28.64.1"), true}}
	table := "Активные маршруты:\r\n" +
		"          0.0.0.0          0.0.0.0       172.19.0.2       172.19.0.1      5\r\n" +
		"          0.0.0.0          0.0.0.0    192.168.8.254    192.168.8.108     35\r\n"
	for want, tab := range map[string]string{"192.168.8.254 192.168.8.1": table, "192.168.8.1": ""} {
		if got := strings.Join(routerHosts(tab, nets), " "); got != want {
			t.Fatal(got)
		}
	}
}

func TestCleanHost(t *testing.T) {
	for in, want := range map[string]string{" 192.168.0.1 ": "192.168.0.1", "http://10.0.0.1/index.html": "10.0.0.1", "https://192.168.8.1:8443/": "192.168.8.1", "": ""} {
		if got := cleanHost(in); got != want {
			t.Fatal(in, got)
		}
	}
}

func TestBrand(t *testing.T) {
	for in, want := range map[string]string{
		`<meta http-equiv="refresh" content="0; URL=cgi-bin/luci/" />`: "OpenWrt",
		`<title>GL.iNet Admin Panel</title> openwrt`:                   "GL.iNet",
		`map[Www-Authenticate:[Basic realm="Keenetic Giga"]]`:          "Keenetic",
		`<title>RouterOS router configuration page</title>`:            "MikroTik",
		`top.location.href='/Main_Login.asp'`:                          "ASUS",
		`<title>Router</title>`:                                        "",
	} {
		if got := brandOf(in); got != want {
			t.Fatal(in, got)
		}
	}
}
