package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

// Вымышленный список: ревизии одной модели, похожие номера, модель с названием-скоростью
func fakeList() []overviewItem {
	t := func(id, vendor, model, variant string) overviewItem {
		return overviewItem{ID: id, Target: "x/y", Titles: []Title{{Vendor: vendor, Model: model, Variant: variant}}}
	}
	return []overviewItem{t("ex1234-v1", "Example", "EX-1234", "v1"), t("ex1234-v2", "Example", "EX-1234", "v2"), t("ex1234a", "Example", "EX1234A", ""),
		t("other", "Other", "QQ7700", ""), t("ax3000", "Example", "AX3000", ""), t("e5", "Example", "E5", ""), t("pro", "Example", "EX-1234 Pro", ""), t("word", "Example", "Home", "")}
}

func names(list []Device) string {
	out := []string{}
	for _, d := range list {
		out = append(out, d.ID)
	}
	return strings.Join(out, " ")
}

func TestMatch(t *testing.T) {
	for text, want := range map[string]string{
		"<title>EX1234</title>":                      "ex1234-v1 ex1234-v2",
		"Example ex-1234, hardware v2":               "ex1234-v1 ex1234-v2",
		`Basic realm="EX-1234 V2.0"`:                 "ex1234-v2",
		"EX1234A":                                    "ex1234a",
		"Example EX-1234 Pro":                        "pro",
		"Другая марка AX3000":                        "",
		"Example AX3000":                             "ax3000",
		"e5 #e5e5e5 home":                            "",
		"Example Home":                               "",
		"<title>Router</title> jquery-3.6.0 ex12345": "",
	} {
		if got := names(match(fakeList(), text)); got != want {
			t.Errorf("%q: %q вместо %q", text, got, want)
		}
	}
}

func TestDescribe(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "<root><device><manufacturer>Example</manufacturer><modelName>EX-1234</modelName><modelNumber>v2</modelNumber><serialNumber>QQ7700</serialNumber></device></root>")
	}))
	defer s.Close()
	if got := names(match(fakeList(), describe(readURL(s.URL)))); got != "ex1234-v2" {
		t.Error(got)
	}
}

// Модель читается с открытой страницы, а если её там нет – после входа и в разделах роутера
func TestIdentify(t *testing.T) {
	t.Setenv("DAZE_LAB", "1")
	if browserPath() == "" {
		t.Skip("нет браузера")
	}
	limit := make(chan bool, 3)
	var wg sync.WaitGroup
	hidden := strings.ReplaceAll(loginForm, "Example EX1234", "Router")
	for name, c := range map[string]struct {
		page     vendorPage
		password string
		want     string
	}{
		"до входа":         {vendorPage{form: loginForm}, "", "ex1234-v1 ex1234-v2"},
		"после входа":      {vendorPage{form: hidden, page: "<title>Example EX1234 v2</title>"}, "secret-1", "ex1234-v2"},
		"в разделе":        {vendorPage{form: hidden, page: `<title>Router</title><a href="/bad/reboot">Reboot</a> <a href="/status">System</a>`}, "secret-1", "ex1234-v1 ex1234-v2"},
		"пароль браузера":  {vendorPage{basic: true, page: "<title>EX1234 v2</title>"}, "secret-1", "ex1234-v2"},
		"нигде":            {vendorPage{form: hidden, page: "<title>Router</title>"}, "secret-1", ""},
		"пароль не введён": {vendorPage{form: hidden}, "", ""},
	} {
		if only := os.Getenv("DAZE_PAGE"); only != "" && only != name {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			limit <- true
			defer func() { <-limit }()
			port, _ := c.page.serve(t, nil)
			f := &first{a: &App{}, host: "127.0.0.1", port: port, password: c.password}
			if got := names(f.identifyIn(fakeList(), false)); got != c.want {
				t.Errorf("%s: %q вместо %q", name, got, c.want)
			}
		}()
	}
	wg.Wait()
}

// Каждая модель настоящего списка узнаётся по собственному названию: DAZE_OVERVIEW=1
func TestMatchAll(t *testing.T) {
	if os.Getenv("DAZE_OVERVIEW") == "" {
		t.Skip()
	}
	_, list, err := overview()
	if err != nil {
		t.Fatal(err)
	}
	lost, one, many := []string{}, 0, 0
	for _, p := range list {
		x := p.Titles[0]
		got := match(list, "<title>"+x.Vendor+" "+x.Model+x.Title+"</title> version "+x.Variant)
		if !strings.Contains(" "+names(got)+" ", " "+p.ID+" ") {
			b, _ := json.Marshal(x)
			lost = append(lost, string(b)+" -> "+names(got))
		} else if len(got) == 1 {
			one++
		} else {
			many++
		}
	}
	t.Logf("одна %d, несколько %d, не узнано %d\n%s", one, many, len(lost), strings.Join(lost[:min(len(lost), 25)], "\n"))
}
