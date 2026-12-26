package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Любой роутер из официального списка OpenWrt. Модели, файлы и контрольные суммы берём только оттуда,
// своих сборок и своих списков нет. Меняется в тестах
var owBase = "https://downloads.openwrt.org"

func init() {
	if s := os.Getenv("DAZE_LAB_SITE"); os.Getenv("DAZE_LAB") == "1" && s != "" {
		owBase = s // виртуальный роутер, см. .github/tests/flash.py
	}
}

var (
	versionRe = regexp.MustCompile(`^[0-9]{2}\.[0-9]{2}\.[0-9]{1,2}$`)
	targetRe  = regexp.MustCompile(`^[a-z0-9_]+/[a-z0-9_]+$`)
	idRe      = regexp.MustCompile(`^[A-Za-z0-9_.,+-]+$`)
	fileRe    = regexp.MustCompile(`^openwrt-[A-Za-z0-9_.,+-]+$`)
)

type Title struct{ Vendor, Model, Variant, Title string }

func (t Title) String() string {
	if t.Title != "" {
		return t.Title
	}
	return strings.Join(strings.Fields(t.Vendor+" "+t.Model+" "+t.Variant), " ")
}

type Device struct {
	ID     string `json:"id"`
	Target string `json:"target"`
	Name   string `json:"name"`
}

type owImage struct{ Name, Sha256, Type string }
type owProfile struct {
	Images           []owImage
	SupportedDevices []string `json:"supported_devices"`
	Titles           []Title
}

func fetchJSON(u string, v any) error {
	data, err := download(u, 32<<20)
	if err != nil {
		return err
	}
	if json.Unmarshal(data, v) != nil {
		return errors.New("Некорректный ответ сайта OpenWrt. Повторите попытку позже")
	}
	return nil
}

func stable() (string, error) {
	var v struct {
		Stable string `json:"stable_version"`
	}
	if err := fetchJSON(owBase+"/.versions.json", &v); err != nil {
		return "", err
	}
	if !versionRe.MatchString(v.Stable) {
		return "", errors.New("Не удалось определить версию OpenWrt")
	}
	return v.Stable, nil
}

// words: дефисы, скобки и регистр в названии модели не важны
func words(s string) []string {
	return strings.Fields(strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || r == '(' || r == ')' || r == '/' {
			return -1
		}
		return r
	}, strings.ToLower(s)))
}

type overviewItem struct {
	ID, Target string
	Titles     []Title
}

// overview – все модели текущей версии OpenWrt
func overview() (string, []overviewItem, error) {
	ver, err := stable()
	if err != nil {
		return "", nil, err
	}
	var v struct{ Profiles []overviewItem }
	if err = fetchJSON(owBase+"/releases/"+ver+"/.overview.json", &v); err != nil {
		return "", nil, err
	}
	list := []overviewItem{}
	for _, p := range v.Profiles {
		if !strings.HasSuffix(p.ID, "-ubootmod") { // нужен другой загрузчик: с заводской прошивки этот файл ставить нельзя
			list = append(list, p)
		}
	}
	return ver, list, nil
}

// search ищет модель в списке OpenWrt: должны совпасть все слова запроса
func search(q string) (string, []Device, error) {
	want := words(q)
	if len(strings.Join(want, "")) < 3 {
		return "", nil, errors.New("Введите название модели")
	}
	ver, list, err := overview()
	if err != nil {
		return "", nil, err
	}
	found := []Device{}
	for _, p := range list {
		for _, t := range p.Titles {
			have, ok := strings.Join(words(t.String()), " "), true
			for _, w := range want {
				ok = ok && strings.Contains(have, w)
			}
			if ok {
				found = append(found, Device{p.ID, p.Target, t.String()})
				break
			}
		}
	}
	if len(found) > 40 {
		return "", nil, errors.New("Найдено слишком много моделей. Уточните название")
	}
	return ver, found, nil
}

func targetURL(ver, target string) string {
	return owBase + "/releases/" + ver + "/targets/" + target + "/"
}

func profiles(ver, target string) (map[string]owProfile, error) {
	if !versionRe.MatchString(ver) || !targetRe.MatchString(target) {
		return nil, errors.New("Неизвестная платформа роутера")
	}
	var v struct{ Profiles map[string]owProfile }
	return v.Profiles, fetchJSON(targetURL(ver, target)+"profiles.json", &v)
}

// pick выбирает единственный файл нужного вида. Несколько похожих – разные способы установки, угадывать нельзя
func pick(p owProfile, kind string) (owImage, error) {
	var hit []owImage
	for _, i := range p.Images {
		if i.Type == kind && fileRe.MatchString(i.Name) && len(i.Sha256) == 64 {
			hit = append(hit, i)
		}
	}
	if len(hit) != 1 {
		return owImage{}, errors.New("no single image")
	}
	return hit[0], nil
}

// allFiles – официальный выбор прошивок OpenWrt: все файлы модели с пояснениями
func allFiles(ver string, d Device) string {
	return "https://firmware-selector.openwrt.org/?" + url.Values{"version": {ver}, "target": {d.Target}, "id": {d.ID}}.Encode()
}

// devicePage – поиск модели в вики OpenWrt, тот же адрес даёт официальный выбор прошивок
func devicePage(d Device) string {
	return "https://openwrt.org/start?do=search&id=toh&q=" + url.QueryEscape(d.Name+" @toh")
}

func downloads() string {
	if home, err := os.UserHomeDir(); err == nil {
		if d := filepath.Join(home, "Downloads"); isDir(d) {
			return d
		}
	}
	return os.TempDir()
}

func isDir(p string) bool { s, err := os.Stat(p); return err == nil && s.IsDir() }

// chosen – файл модели, которую человек выбрал сам
func chosen(id, target, kind string) (p owProfile, im owImage, base string, err error) {
	if !idRe.MatchString(id) {
		return p, im, "", manualErr("Неизвестная модель. Выберите модель из списка")
	}
	ver, err := stable()
	if err != nil {
		return
	}
	list, err := profiles(ver, target)
	if err != nil {
		return
	}
	p, ok := list[id]
	if !ok {
		return p, im, "", manualErr("Модель отсутствует в списке устройств OpenWrt. Уточните название")
	}
	if im, err = pick(p, kind); err != nil {
		err = manualErr("Для этой модели не определён единый файл. Выберите файл по ссылке «Все файлы», порядок установки приведён по ссылке «Страница модели»")
	}
	return p, im, targetURL(ver, target), err
}

// fetchImage скачивает файл, который человек загружает сам через страницу роутера: factory – поверх заводской прошивки,
// sysupgrade – поверх уже запущенной OpenWrt
func fetchImage(id, target, kind, dir, cache string, log io.Writer) error {
	if kind != "sysupgrade" {
		kind = "factory"
	}
	f := fits(id)
	if f.State == "no" {
		return errors.New(f.Why + ". Используйте заводскую прошивку, если она поддерживает WireGuard или AmneziaWG")
	}
	fmt.Fprintln(log, f.Why)
	p, im, base, err := chosen(id, target, kind)
	if err != nil {
		return err
	}
	fmt.Fprintln(log, "Загрузка OpenWrt с openwrt.org")
	data, err := checked(base+im.Name, im.Sha256)
	if err != nil {
		return err
	}
	if kind == "factory" && keepPermanent(p, base, cache) != nil {
		fmt.Fprintln(log, "Файл постоянной прошивки будет загружен позже") // не помеха: на следующем шаге есть повторная загрузка
	}
	path, err := saveFile(im.Name, data, dir, cache, os.TempDir())
	if err != nil {
		return err
	}
	fmt.Fprintln(log, "Файл проверен и сохранён:", path)
	fmt.Fprintln(log, "На роутере ничего не изменено")
	showFile(path)
	return nil
}

func number(ver string) (n int) {
	for _, s := range strings.SplitN(ver, ".", 3) {
		x, _ := strconv.Atoi(s)
		n = n*1000 + x
	}
	return
}

// newer: стоит ли предлагать обновление. Со старых веток настройки переносить нельзя
func newer(have, latest string) bool {
	return versionRe.MatchString(have) && versionRe.MatchString(latest) && number(have) < number(latest)
}

// forBoard ищет файл постоянной прошивки по точному имени платы, которое сообщает сама OpenWrt. Подходит для любой модели
func forBoard(list map[string]owProfile, board string) (im owImage, err error) {
	count := 0
	for _, p := range list {
		for _, b := range p.SupportedDevices {
			if b == board {
				if x, err := pick(p, "sysupgrade"); err == nil {
					im = x
				}
				count++
				break
			}
		}
	}
	if count != 1 || im.Name == "" {
		return owImage{}, manualErr("Не удалось автоматически подобрать прошивку для платы " + board + ". Ничего не изменено. Найдите модель вручную")
	}
	return im, nil
}

// saved – файл постоянной прошивки, загруженный заранее: при временной системе интернета может не быть
type saved struct {
	Boards []string
	Image  owImage
}

// keepPermanent загружает постоянную прошивку вместе с файлом первой установки
func keepPermanent(p owProfile, base, dir string) error {
	im, err := pick(p, "sysupgrade")
	if err != nil || len(p.SupportedDevices) == 0 {
		return nil // у модели один файл на оба случая
	}
	data, err := checked(base+im.Name, im.Sha256)
	if err != nil {
		return err
	}
	note, _ := json.Marshal(saved{p.SupportedDevices, im})
	if os.WriteFile(filepath.Join(dir, "permanent.bin"), data, 0o600) != nil || os.WriteFile(filepath.Join(dir, "permanent.json"), note, 0o600) != nil {
		return errors.New("Не удалось сохранить файл")
	}
	return nil
}

// permanent берёт загруженный заранее файл, если он для этой платы и не повреждён, иначе загружает его с openwrt.org
func permanent(i Info, dir string, log io.Writer) (owImage, []byte, error) {
	var s saved
	note, _ := os.ReadFile(filepath.Join(dir, "permanent.json"))
	json.Unmarshal(note, &s)
	for _, b := range s.Boards {
		if b == i.Board {
			data, _ := os.ReadFile(filepath.Join(dir, "permanent.bin"))
			if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) == s.Image.Sha256 {
				return s.Image, data, nil
			}
		}
	}
	ver, err := stable()
	if err != nil {
		return owImage{}, nil, err
	}
	list, err := profiles(ver, i.Target)
	if err != nil {
		return owImage{}, nil, err
	}
	im, err := forBoard(list, i.Board)
	if err != nil {
		return owImage{}, nil, err
	}
	fmt.Fprintln(log, "Загрузка OpenWrt", ver, "для", i.Model)
	data, err := checked(targetURL(ver, i.Target)+im.Name, im.Sha256)
	return im, data, err
}

// upgrade обновляет уже стоящую OpenWrt с сохранением настроек. До первой записи – только проверки
func (r *Router) upgrade(dir string, log io.Writer) error {
	i := r.info()
	if i.OpenWrt == "" || i.Board == "" {
		return manualErr("На роутере установлена неофициальная сборка OpenWrt. Ничего не изменено. Подберите официальную прошивку вручную")
	}
	if i.Temporary {
		return errors.New("Запущена временная система OpenWrt. Ничего не изменено")
	}
	ver, err := stable()
	if err != nil {
		return err
	}
	if !newer(i.OpenWrt, ver) {
		return errors.New("Установлена актуальная версия. Ничего не изменено")
	}
	if number(i.OpenWrt) < number("23.05.0") {
		return manualErr("Версия " + i.OpenWrt + " не поддерживает обновление с сохранением настроек. Ничего не изменено. Найдите модель и нажмите «Установить заново», настройки роутера не сохранятся")
	}
	list, err := profiles(ver, i.Target)
	if err != nil {
		return err
	}
	im, err := forBoard(list, i.Board)
	if err != nil {
		return err
	}
	fmt.Fprintln(log, "Загрузка OpenWrt", ver, "для", i.Model)
	image, err := checked(targetURL(ver, i.Target)+im.Name, im.Sha256)
	if err != nil {
		return err
	}
	var backup bytes.Buffer
	if code, err := r.run("sysupgrade -b - 2>/dev/null", nil, &backup, time.Minute); err != nil || code != 0 || !bytes.HasPrefix(backup.Bytes(), []byte{0x1f, 0x8b}) {
		return errors.New("Не удалось сохранить копию настроек. Ничего не изменено")
	}
	path := filepath.Join(dir, "router-backup-"+time.Now().Format("20060102-150405")+".tar.gz")
	if err = os.WriteFile(path, backup.Bytes(), 0o600); err != nil {
		return errors.New("Не удалось сохранить копию настроек на компьютер. Ничего не изменено")
	}
	fmt.Fprintln(log, "Копия настроек сохранена на компьютере:", path)
	if err = r.checkImage(image, im.Sha256, false, log); err != nil {
		return err
	}
	if i.Installed {
		// Программы VPN обновление сотрёт, а их настройки перенесёт. Без программ роутер остался бы без интернета
		fmt.Fprintln(log, "Удаление DazeVPN. После обновления требуется повторная установка")
		if err = r.command("remove", log); err != nil {
			r.text("rm -f /tmp/daze-firmware.bin")
			return errors.New("Не удалось удалить DazeVPN, обновление отменено. Прошивка не изменена")
		}
	}
	fmt.Fprintln(log, "Запись прошивки, около 3 минут. Не отключайте питание роутера")
	r.run("sysupgrade /tmp/daze-firmware.bin", nil, log, time.Minute) // связь обрывается сама, это норма
	return nil
}
