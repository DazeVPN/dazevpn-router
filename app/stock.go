package main

import (
	"encoding/json"
	"strconv"
	"strings"
)

// Протоколы VPN в заводской прошивке: сведения производителей из каталога, собирает catalog.py.
// Строка: производитель, модель, ревизия, протоколы (w – WireGuard, g – AmneziaWG, v – VLESS), название
var stockRows = func() (rows [][5]string) {
	if data, err := assets.ReadFile("assets/stock.json"); err == nil {
		json.Unmarshal(data, &rows)
	}
	return
}()

// Stock – что умеет заводская прошивка. Models – подходящие модели, Protocols – их протоколы.
// Exact – ответ одинаков для всех найденных ревизий, иначе ревизию сверяет владелец роутера
type Stock struct {
	Models    []string `json:"models"`
	Protocols []string `json:"protocols"`
	Exact     bool     `json:"exact"`
}

func stockOf(rows [][5]string, text string) Stock {
	list := make([]overviewItem, len(rows))
	for i, r := range rows {
		list[i] = overviewItem{ID: strconv.Itoa(i), Titles: []Title{{Vendor: r[0], Model: r[1], Variant: r[2]}}}
	}
	out, first := Stock{Models: []string{}, Protocols: []string{}, Exact: true}, ""
	hits, seen, any := match(list, text), map[string]bool{}, false
	for i, d := range hits {
		n, _ := strconv.Atoi(d.ID)
		r := rows[n]
		if i == 0 {
			first = r[3]
		}
		out.Exact = out.Exact && r[3] == first
		any = any || r[3] != ""
	}
	for _, d := range hits {
		n, _ := strconv.Atoi(d.ID)
		if r := rows[n]; (r[3] != "" || !any) && !seen[r[4]] {
			seen[r[4]] = true
			out.Models = append(out.Models, r[4])
			for _, p := range []struct{ key, name string }{{"w", "WireGuard"}, {"g", "AmneziaWG"}, {"v", "VLESS"}} {
				if strings.Contains(r[3], p.key) && !strings.Contains(strings.Join(out.Protocols, " "), p.name) {
					out.Protocols = append(out.Protocols, p.name)
				}
			}
		}
	}
	return out
}

// look сверяет сведения роутера сразу с двумя списками: OpenWrt и заводских прошивок
func (f *first) look(list []overviewItem, text string) []Device {
	f.stock = stockOf(stockRows, text)
	return match(list, text)
}
