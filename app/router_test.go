package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// fakeRouter отвечает на команды по подстроке и записывает всё, что его попросили сделать
func fakeRouter(t *testing.T, answers map[string]string, codes map[string]uint32) (string, *[]string) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	cfg := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		if string(p) != "secret" {
			return nil, fmt.Errorf("no")
		}
		return nil, nil
	}}
	cfg.AddHostKey(signer)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var seen []string
	go func() {
		for {
			raw, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := ssh.NewServerConn(raw, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					ch, rs, _ := nc.Accept()
					for r := range rs {
						if r.Type != "exec" {
							r.Reply(false, nil)
							continue
						}
						cmd := string(r.Payload[4:])
						r.Reply(true, nil)
						if strings.Contains(cmd, "cat >") {
							io.Copy(io.Discard, ch)
						}
						seen = append(seen, cmd)
						var code uint32
						for k, v := range answers {
							if strings.Contains(cmd, k) {
								io.WriteString(ch, v+"\n")
							}
						}
						for k, v := range codes {
							if strings.Contains(cmd, k) {
								code = v
							}
						}
						ch.SendRequest("exit-status", false, ssh.Marshal(struct{ C uint32 }{code}))
						ch.Close()
						break
					}
				}
			}()
		}
	}()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	t.Setenv("DAZE_LAB", "1")
	t.Setenv("DAZE_LAB_PORT", port)
	return port, &seen
}

func TestFirmwareIsWrittenOnlyWhenEverythingMatches(t *testing.T) {
	image := []byte("firmware")
	sum := sumOf(image)
	good := map[string]string{"DISTRIB_RELEASE": "25.12.7", "DISTRIB_TARGET": "a/b", "board_name": board, "/proc/mounts": "yes", "sha256sum": sum + "  x"}
	for name, c := range map[string]struct {
		key, value string
		codes      map[string]uint32
		file       []byte
		offline    bool // файл загружен заранее, сайт OpenWrt недоступен
		spoiled    bool // загруженный заранее файл повреждён
		ok         bool
	}{
		"всё совпало":             {ok: true},
		"без интернета":           {offline: true, ok: true},
		"без интернета, чужая":    {offline: true, key: "board_name", value: "acme,x1-v3"},
		"без интернета, испорчен": {offline: true, spoiled: true},
		"другая ревизия":          {key: "board_name", value: "acme,x1-v3"},
		"плата не названа":        {key: "board_name", value: ""},
		"не OpenWrt":              {key: "DISTRIB_RELEASE", value: ""},
		"уже постоянная":          {key: "/proc/mounts", value: ""},
		"файл повреждён":          {key: "sha256sum", value: strings.Repeat("0", 64) + "  x"},
		"файл на сайте подменён":  {file: []byte("tampered")},
		"OpenWrt не принимает":    {codes: map[string]uint32{"sysupgrade -T": 1}},
	} {
		t.Run(name, func(t *testing.T) {
			file, dir := image, t.TempDir()
			if c.file != nil {
				file = c.file
			}
			fakeOpenWrt(t, file, sum)
			if c.offline {
				if err := fetchImage("acme_x1-v2", "a/b", "factory", t.TempDir(), dir, io.Discard); err != nil {
					t.Fatal(err)
				}
				owBase = "http://127.0.0.1:1"
			}
			if c.spoiled {
				os.WriteFile(filepath.Join(dir, "permanent.bin"), []byte("x"), 0o600)
			}
			a := map[string]string{}
			for k, v := range good {
				a[k] = v
			}
			if c.key != "" {
				a[c.key] = c.value
			}
			_, seen := fakeRouter(t, a, c.codes)
			r, err := dial("127.0.0.1", "secret")
			if err != nil {
				t.Fatal(err)
			}
			err = r.writeFirmware("", "", dir, io.Discard)
			wrote := strings.Contains(strings.Join(*seen, "\n"), "sysupgrade -n")
			if wrote != c.ok || (err == nil) != c.ok {
				t.Fatalf("wrote=%v err=%v", wrote, err)
			}
		})
	}
}

// Модель выбрал человек: пишем только на ту же платформу и только если OpenWrt сама узнала модель внутри файла
func TestModelChosenByHand(t *testing.T) {
	image := []byte("firmware")
	for name, c := range map[string]struct {
		id, target, said string
		codes            map[string]uint32
		ok               bool
	}{
		"подходит":             {id: "acme_x1-v2", target: "a/b", ok: true},
		"другая платформа":     {id: "acme_x1-v2", target: "a/c"},
		"нет в списке":         {id: "acme_x9", target: "a/b"},
		"OpenWrt отклонила":    {id: "acme_x1-v2", target: "a/b", codes: map[string]uint32{"sysupgrade -T": 1}},
		"в файле нет сведений": {id: "acme_x1-v2", target: "a/b", said: "Image metadata not present"},
	} {
		fakeOpenWrt(t, image, sumOf(image))
		a := map[string]string{"DISTRIB_RELEASE": "25.12.7", "DISTRIB_TARGET": "a/b", "board_name": "acme,unknown", "/proc/mounts": "yes", "sha256sum": sumOf(image) + "  x", "sysupgrade -T": c.said}
		_, seen := fakeRouter(t, a, c.codes)
		r, err := dial("127.0.0.1", "secret")
		if err != nil {
			t.Fatal(err)
		}
		err = r.writeFirmware(c.id, c.target, t.TempDir(), io.Discard)
		if wrote := strings.Contains(strings.Join(*seen, "\n"), "sysupgrade -n"); wrote != c.ok || (err == nil) != c.ok || !c.ok && helpOf(err) != "model" {
			t.Fatal(name, wrote, err)
		}
		// Без выбора человека незнакомая плата не угадывается, а предлагается ручной подбор
		if err = r.writeFirmware("", "", t.TempDir(), io.Discard); helpOf(err) != "model" {
			t.Fatal(name, err)
		}
	}
}

func TestPasswordNeverLeavesHomeNetwork(t *testing.T) {
	for _, h := range []string{"8.8.8.8", "example.com", "127.0.0.1", "", "192.168.1.1; reboot"} {
		if privateAddr(h) {
			t.Fatal(h)
		}
	}
	if !privateAddr("192.168.31.1") {
		t.Fatal("home address refused")
	}
	fakeRouter(t, nil, nil)
	if _, err := dial("127.0.0.1", "wrong"); err != errPassword {
		t.Fatal(err)
	}
}

func TestOnlyOurLinksAndConsent(t *testing.T) {
	for _, l := range []string{"https://evil.example/api/happ/router/abcdefgh", "http://sub.dazevpn.com/api/happ/router/abcdefgh",
		"https://sub.dazevpn.com/api/happ/router/abcdefgh;reboot", "https://sub.dazevpn.com/api/happ/sub/abcdefgh"} {
		if goodLink(l) {
			t.Fatal(l)
		}
	}
	if !goodLink("https://sub.dazevpn.com/api/happ/router/rt-0123456789abcdef0123456789abcdef-0123") {
		t.Fatal("our link refused")
	}
	a := &App{}
	for _, act := range []string{"install", "firmware-write", "upgrade"} {
		if _, err := a.handle(act, Request{}); err == nil || a.busy {
			t.Fatal(act, "started without consent")
		}
	}
}

// Роутер во время загрузки принимает соединение и молчит: программа должна отступить и попробовать снова
func TestSilentRouterDoesNotHang(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	done := make(chan error, 1)
	go func() {
		_, err := connect(l.Addr().String(), &ssh.ClientConfig{Timeout: 200 * time.Millisecond, HostKeyCallback: ssh.InsecureIgnoreHostKey()})
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("молчащий роутер принят за рабочий")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("программа зависла")
	}
}
