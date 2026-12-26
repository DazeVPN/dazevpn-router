package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// manualErr: автоматически продолжить нельзя, но можно вручную. Окно открывает подбор прошивки, а не останавливается
type manualErr string

func (e manualErr) Error() string { return string(e) }

func helpOf(err error) string {
	var m manualErr
	if err == error(sureErr) {
		return "sure"
	}
	if errors.As(err, &m) {
		return "model"
	}
	return ""
}

var retryPause = 2 * time.Second // меняется в тестах

// download пробует основной и запасной официальный адрес, затем повторяет: разовый сбой связи не должен останавливать установку
func download(url string, max int64) (data []byte, err error) {
	list := []string{url}
	if rest, ok := strings.CutPrefix(url, "https://downloads.openwrt.org/"); ok {
		list = append(list, "https://downloads.cdn.openwrt.org/"+rest)
	}
	for try := 0; try < 3; try++ {
		if try > 0 {
			time.Sleep(retryPause)
		}
		for _, u := range list {
			if data, err = downloadOnce(u, max); err == nil || helpOf(err) != "" {
				return data, err
			}
		}
	}
	return nil, err
}

func downloadOnce(url string, max int64) ([]byte, error) {
	res, err := (&http.Client{Timeout: 5 * time.Minute}).Get(url)
	if err != nil {
		return nil, errors.New("Не удалось скачать файл. Проверьте подключение к интернету")
	}
	defer res.Body.Close()
	if res.StatusCode == 404 {
		return nil, manualErr("Файл для этого роутера не найден на сайте OpenWrt. Подберите прошивку вручную")
	}
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("Сайт %s вернул ошибку %d", res.Request.URL.Host, res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil || int64(len(data)) > max {
		return nil, errors.New("Файл загружен не полностью")
	}
	return data, nil
}

// saveFile сохраняет в первую доступную папку: «Загрузки» бывают закрыты для записи
func saveFile(name string, data []byte, dirs ...string) (string, error) {
	for _, d := range dirs {
		p := filepath.Join(d, name)
		if d != "" && os.WriteFile(p, data, 0o644) == nil {
			return p, nil
		}
	}
	return "", errors.New("Не удалось сохранить файл на компьютер. Освободите место на диске и повторите")
}

func checked(url, sum string) ([]byte, error) {
	data, err := download(url, 64<<20)
	if err != nil {
		return nil, err
	}
	if s := sha256.Sum256(data); hex.EncodeToString(s[:]) != sum {
		return nil, errors.New("Контрольная сумма файла с openwrt.org не совпадает. Запись отменена")
	}
	return data, nil
}
