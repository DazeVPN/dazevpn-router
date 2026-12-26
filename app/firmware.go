package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

func download(url string, max int64) ([]byte, error) {
	res, err := (&http.Client{Timeout: 10 * time.Minute}).Get(url)
	if err != nil {
		return nil, errors.New("Не удалось скачать файл. Проверьте подключение к интернету")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("Сайт %s вернул ошибку %d", res.Request.URL.Host, res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil || int64(len(data)) > max {
		return nil, errors.New("Файл загружен не полностью")
	}
	return data, nil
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
