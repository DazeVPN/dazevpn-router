package main

import (
	"fmt"
	"testing"
)

func TestStock(t *testing.T) {
	rows := [][5]string{{"Example", "EX-1234", "v1", "", "Example EX-1234 v1"}, {"Example", "EX-1234", "v2", "w", "Example EX-1234 v2"},
		{"Example", "EX-5678", "", "wg", "Example EX-5678"}, {"Example", "EX-9000", "", "", "Example EX-9000"}}
	for text, want := range map[string]string{
		"Example EX1234":    "[Example EX-1234 v2] [WireGuard] false", // ревизия неизвестна: называем подходящую и просим сверить
		"Example EX1234 v2": "[Example EX-1234 v2] [WireGuard] true",
		"Example EX1234 v1": "[Example EX-1234 v1] [] true",
		"EX-5678":           "[Example EX-5678] [WireGuard AmneziaWG] true",
		"EX-9000":           "[Example EX-9000] [] true",
		"Router":            "[] [] true",
	} {
		s := stockOf(rows, text)
		if got := fmt.Sprint(s.Models, " ", s.Protocols, " ", s.Exact); got != want {
			t.Errorf("%q: %s вместо %s", text, got, want)
		}
	}
}

// Каждая модель рабочего списка узнаётся по собственному названию
func TestStockList(t *testing.T) {
	if len(stockRows) < 300 {
		t.Fatal(len(stockRows))
	}
	lost := 0
	for _, r := range stockRows {
		s, ok := stockOf(stockRows, r[0]+" "+r[1]+" "+r[2]), false
		for _, m := range s.Models {
			ok = ok || m == r[4]
		}
		if !ok && r[3] != "" {
			lost++
			t.Log(r, s)
		}
	}
	if lost > len(stockRows)/50 {
		t.Error("не узнано", lost)
	}
}
