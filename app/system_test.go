package main

import (
	"net"
	"os"
	"strings"
	"testing"
)

func TestMacRoutes(t *testing.T) {
	table := "Routing tables\n\nInternet:\nDestination        Gateway            Flags               Netif Expire\n" +
		"default            link#22            UCSg                utun4\ndefault            10.8.0.1           UGScg               utun5\n" +
		"default            192.168.8.254      UGScIg                en0\n127                127.0.0.1          UCS                   lo0\n"
	own := map[string]string{"utun5": "10.8.0.2", "en0": "192.168.8.108"}
	nets := []localNet{{net.ParseIP("10.8.0.2"), false}, {net.ParseIP("192.168.8.108"), true}}
	got := strings.Join(routerHosts(macRoutes(table, func(n string) string { return own[n] }), nets), " ")
	if got != "192.168.8.254 192.168.8.1" {
		t.Fatal(got)
	}
}

// На настоящем компьютере: DAZE_GATEWAY – адрес роутера, который показывает сама система
func TestRealGateway(t *testing.T) {
	want := os.Getenv("DAZE_GATEWAY")
	if want == "" {
		t.Skip("только на компьютере с известным роутером")
	}
	if got := routerHosts(routes(), localNets()); len(got) == 0 || got[0] != want {
		t.Fatal(got, want)
	}
}
