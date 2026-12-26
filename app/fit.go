package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Хватит ли роутеру памяти для DazeVPN, узнаём до смены прошивки: на самом роутере это проверяется
// уже после неё, когда вернуться сложно. Таблица собрана из списка OpenWrt, см. memory.py
const needRAM, needFlash = 256, 64 // МБ. Из 64 МБ флеш-памяти программам остаётся около 40, меньше не хватит

type Fit struct {
	State string `json:"fit"` // yes, no, unknown
	Why   string `json:"why"`
}

func fits(id string) Fit {
	table := map[string][2]int{}
	if data, err := assets.ReadFile("assets/memory.json"); err == nil {
		json.Unmarshal(data, &table)
	}
	// Сборка с другим загрузчиком – тот же роутер
	m, known := table[id]
	if !known {
		m, known = table[strings.TrimSuffix(id, "-ubootmod")]
	}
	switch ram, flash := m[0], m[1]; {
	case !known:
		return Fit{"unknown", fmt.Sprintf("Объём памяти не определён. Требования: RAM от %d МБ, Flash от %d МБ", needRAM, needFlash)}
	case ram < needRAM:
		return Fit{"no", fmt.Sprintf("Не поддерживается: оперативная память %d МБ, требуется %d МБ", ram, needRAM)}
	case flash > 0 && flash < needFlash:
		return Fit{"no", fmt.Sprintf("Не поддерживается: встроенная память %d МБ, требуется %d МБ", flash, needFlash)}
	}
	return Fit{"yes", "Объём памяти соответствует требованиям"}
}

// flash = "1" только в сборке для проверки на своём роутере. Людям запись прошивки, обновление OpenWrt
// и настройку Wi-Fi не даём, пока они не проверены на живом роутере
var flash = ""

var errUntested = errors.New("Операция выполняется вручную по инструкции")

var untested = map[string]bool{"firmware-write": true, "upgrade": true, "setup": true}
