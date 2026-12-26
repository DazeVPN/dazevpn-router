"""Запись OpenWrt на виртуальный роутер без настоящего устройства. Каждый прогон заканчивается установкой VPN

temporary  временная система → постоянная
upgrade    обновление старой версии с сохранением настроек
vendor     заводская прошивка со своим веб-интерфейсом: программа сама входит, находит раздел обновления и загружает файл
ssh        установка заново по SSH без сохранения настроек
luci       то же на чужом настоящем веб-интерфейсе, с которым программу не согласовывали
tftp       режим восстановления: настоящий загрузчик U-Boot забирает файл у программы по сети

Роутер – QEMU с официальными образами OpenWrt. Прошивку пишет сама программа через своё окно, сборка flash. Файлы отдаёт
локальная копия сайта OpenWrt: в официальном списке у виртуальной машины нет имени платы
"""
import gzip, hashlib, http.server, io, json, os, re, shutil, subprocess, sys, tarfile, tempfile, threading, time, urllib.request, zipfile, zlib, uuid
from pathlib import Path

from playwright.sync_api import sync_playwright

program, part = Path(sys.argv[1]).resolve(), sys.argv[2]   # part: см. выше
tmp, failed, started = Path(tempfile.mkdtemp()), [], time.time()
SITE, NEW, OLD = "https://downloads.openwrt.org/releases/%s/targets/x86/64/", "25.12.7", "24.10.4"
FIRST = ("vendor", "luci", "ssh", "tftp")
ADDR, PORT = ("192.168.1.1", "22") if part == "tftp" else ("127.0.0.1", "2222")
XRAY = "https://github.com/XTLS/Xray-core/releases/download/v26.12.22/Xray-linux-64.zip"
XRAY_SUM = "70d9c5eaee8950b117c1a00ee118ae1e65d3bfd4217c7447a4b37b0cb9d7d34e"


def ok(name, value, note=""):
    print(f"{time.time() - started:4.0f} с  " + ("да " if value else "НЕТ"), name, "" if value else note, flush=True)
    value or failed.append(name)


def openwrt(ver, name):
    base = SITE % ver
    sums = urllib.request.urlopen(base + "sha256sums", timeout=60).read().decode()
    data = urllib.request.urlopen(base + name, timeout=120).read()
    assert hashlib.sha256(data).hexdigest() == re.search(r"^(\w{64}) \*" + re.escape(name) + "$", sums, re.M)[1], name
    return data


def ssh(cmd, timeout=40):
    try:
        auth = ["sshpass", "-p", password] if password else []
        return subprocess.run([*auth, "ssh", "-p", PORT, "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null",
                               "-o", "LogLevel=ERROR", "-o", "ConnectTimeout=8", "root@" + ADDR, cmd],
                              capture_output=True, text=True, timeout=timeout, stdin=subprocess.DEVNULL).stdout.strip()
    except subprocess.TimeoutExpired:
        return ""


def wait(cmd, value, seconds):
    end = time.time() + seconds
    while time.time() < end:
        if ssh(cmd) == value:
            return True
        time.sleep(2)
    return False


def disk_image(ver):
    """Официальный образ, второй раздел увеличен до 500 МБ, чтобы программам VPN хватило места"""
    raw = bytearray(zlib.decompressobj(31).decompress(openwrt(ver, f"openwrt-{ver}-x86-64-generic-squashfs-combined.img.gz")))
    raw[474:478] = (500 * 2048).to_bytes(4, "little")
    return bytes(raw)


def cpio(tar):
    """Официальная корневая система в виде временной: OpenWrt работает из памяти, как после загрузки initramfs"""
    init = b"""#!/bin/sh
export INITRAMFS=1
DIRS=$(echo *)
mkdir -p /new_root
mount -t tmpfs tmpfs /new_root
cp -pr $DIRS /new_root
exec switch_root /new_root /sbin/init
"""
    out, n = io.BytesIO(), 0

    def add(name, mode, body=b"", rdev=(0, 0)):
        nonlocal n
        n += 1
        name = name.encode() + b"\0"
        out.write(b"070701" + b"".join(b"%08X" % v for v in (n, mode, 0, 0, 1, 0, len(body), 0, 0, *rdev, len(name), 0)) + name)
        out.write(b"\0" * (-out.tell() % 4) + body)
        out.write(b"\0" * (-out.tell() % 4))
    add("dev", 0o40755); add("dev/console", 0o20600, rdev=(5, 1)); add("dev/null", 0o20666, rdev=(1, 3)); add("init", 0o100755, init)
    for m in tar:
        name = m.name.removeprefix("./").strip("/")
        if not name or name in ("dev", ".") or name.startswith("dev/"):
            continue
        if m.isdir(): add(name, 0o40000 | m.mode)
        elif m.issym(): add(name, 0o120777, m.linkname.encode())
        elif m.isfile() or m.islnk(): add(name, 0o100000 | m.mode, tar.extractfile(m).read())
    add("TRAILER!!!", 0)
    return gzip.compress(out.getvalue(), 1)


running, password, BOARD = [], "", "example-router-one"
new = disk_image(NEW)
image = gzip.compress(new, 6)
name = f"openwrt-{NEW}-example_router-one-squashfs-sysupgrade.bin"
profile = {"profiles": {"example_router-one": {"supported_devices": [BOARD], "titles": [{"title": "Example Router One"}],
                                               "images": [{"type": "sysupgrade", "name": name, "sha256": hashlib.sha256(image).hexdigest()}]}}}
other = json.loads(json.dumps(profile).replace(BOARD, "example-router-two"))
if part in FIRST:   # файл первой установки, как у моделей с заводской прошивкой
    first = f"openwrt-{NEW}-example_router-one-squashfs-factory.bin"
    body = image
    profile["profiles"]["example_router-one"]["images"].append({"type": "factory", "name": first, "sha256": hashlib.sha256(body).hexdigest()})
site = {"/.versions.json": json.dumps({"stable_version": NEW}).encode(), f"/releases/{NEW}/targets/x86/64/{name}": image}
site[f"/releases/{NEW}/.overview.json"] = json.dumps({"profiles": [{"id": "example_router-one", "target": "x86/64", "titles": [{"title": "Example ZX900" if part == "luci" else "Example Router One"}]}]}).encode()
if part in FIRST:
    site[f"/releases/{NEW}/targets/x86/64/{first}"] = body
LIST = f"/releases/{NEW}/targets/x86/64/profiles.json"

# Сервер VPN и ссылка подписки с одноразовыми ключами
data = urllib.request.urlopen(XRAY, timeout=120).read()
assert hashlib.sha256(data).hexdigest() == XRAY_SUM
zipfile.ZipFile(io.BytesIO(data)).extractall(tmp)
xray = tmp / "xray"; xray.chmod(0o755)
private, public = [l.split(": ", 1)[1] for l in subprocess.run([xray, "x25519"], capture_output=True, text=True).stdout.splitlines()[:2]]
user, access = str(uuid.uuid4()), tmp / "access.log"
(tmp / "server.json").write_text(json.dumps({"log": {"loglevel": "warning", "access": str(access)}, "inbounds": [{
    "listen": "127.0.0.1", "port": 18604, "protocol": "vless", "settings": {"clients": [{"id": user}], "decryption": "none"},
    "streamSettings": {"network": "tcp", "security": "reality", "realitySettings": {
        "dest": "www.microsoft.com:443", "serverNames": ["www.microsoft.com"], "privateKey": private, "shortIds": ["a1b2c3d4"]}}}],
    "outbounds": [{"protocol": "freedom"}]}))
site["/t/config"] = (Path(__file__).parent / "router.json").read_text(encoding="utf-8").replace('"USER"', f'"{user}"').replace('"PUBLIC"', f'"{public}"').encode()
site["/t/state"] = b"1"


class Local(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = site.get(self.path.split("?")[0])
        self.send_response(200 if body else 404); self.send_header("Content-Length", str(len(body or b""))); self.end_headers(); self.wfile.write(body or b"")

    def log_message(self, *a): pass


threading.Thread(target=http.server.ThreadingHTTPServer(("127.0.0.1", 18681), Local).serve_forever, daemon=True).start()


LAN = "tap,ifname=daze0,script=no,downscript=no,model=virtio-net-pci" if part == "tftp" else \
    "user,model=virtio-net-pci,net=192.168.1.0/24,dhcpstart=192.168.1.100,hostfwd=tcp:127.0.0.1:2222-192.168.1.1:22,hostfwd=tcp:127.0.0.1:2280-192.168.1.1:80"


class Bootloader:
    """Выключенный роутер, который включили с нажатой кнопкой Reset: U-Boot запрашивает файл по TFTP и пишет его на диск"""
    def __init__(self):
        self.q = subprocess.Popen(["qemu-system-aarch64", "-M", "virt", "-cpu", "cortex-a57", "-m", "1024", "-display", "none", "-bios", "/usr/lib/u-boot/qemu_arm64/u-boot.bin",
                                   "-drive", f"file={tmp / 'router.img'},format=raw,if=virtio", "-nic", LAN, "-serial", "stdio", "-monitor", "none"],
                                  stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        running.append(self.q); self.out = b""
        threading.Thread(target=self.read, daemon=True).start()

    def read(self):
        while c := self.q.stdout.read1(4096):
            self.out += c

    def say(self, cmd, want=b"=> ", limit=60):
        at = len(self.out); self.q.stdin.write(cmd.encode()); self.q.stdin.flush()
        end = time.time() + limit
        while want not in self.out[at:]:
            if time.time() > end or self.q.poll() is not None:
                print(self.out[-1500:].decode(errors="replace")); raise SystemExit("загрузчик не ответил на " + cmd.strip())
            time.sleep(.1)
        return self.out[at:].decode(errors="replace")

    def start(self):
        end = time.time() + 60
        while b"Hit any key" not in self.out and b"=> " not in self.out and time.time() < end:
            time.sleep(.05)
        self.say("\n"); self.say("setenv ipaddr 192.168.1.1; setenv serverip 192.168.1.2; setenv netretry no; virtio scan\n")


def router(*boot):
    """Первая сетевая карта – домашняя сеть, вторая – интернет. На команде перезагрузки машина останавливается"""
    kvm = ["-enable-kvm", "-cpu", "host"] if os.access("/dev/kvm", os.W_OK) else []
    q = subprocess.Popen(["qemu-system-x86_64", *kvm, "-M", "q35", "-m", "1024", "-smp", "2", "-display", "none", "-no-reboot", "-serial", f"file:{tmp / 'router.log'}",
                          "-smbios", "type=1,manufacturer=Example,product=Router One",
                          "-drive", f"file={tmp / 'router.img'},format=raw,if=virtio", *boot,
                          "-nic", LAN,
                          "-nic", "user,model=virtio-net-pci"])
    running.append(q)
    return q


def disk(raw):
    with open(tmp / "router.img", "wb") as f:
        f.write(raw); f.truncate(700 << 20)


VERSION, ROOT = ". /etc/openwrt_release; echo $DISTRIB_RELEASE", "awk '$2==\"/\"{t=$3} END{print t}' /proc/mounts"
FOREIGN = "wget -4 -q -T 15 -O /dev/null http://www.gstatic.com/generate_204 && echo ok"
try:
    old = disk_image(OLD)
    disk(old)
    if part == "tftp":
        os.system("sudo ip tuntap add dev daze0 mode tap user $(id -un) && sudo ip addr add 192.168.1.50/24 dev daze0 && sudo ip link set daze0 up && sudo sysctl -qw net.ipv4.ip_unprivileged_port_start=69")
    elif part == "temporary":
        # На диске прежняя прошивка, роутер загружен во временную OpenWrt: так выглядит любая модель после первого файла
        (tmp / "kernel").write_bytes(openwrt(NEW, f"openwrt-{NEW}-x86-64-generic-kernel.bin"))
        (tmp / "initrd").write_bytes(cpio(tarfile.open(fileobj=io.BytesIO(openwrt(NEW, f"openwrt-{NEW}-x86-64-generic-targz-rootfs.tar.gz")))))
        sign = old[440:444][::-1].hex()
        machine = router("-kernel", tmp / "kernel", "-initrd", tmp / "initrd", "-append", f"console=ttyS0,115200n8 root=PARTUUID={sign}-02")
        ok("временная OpenWrt загрузилась", wait(VERSION, NEW, 180)); ok("она работает из памяти", ssh(ROOT) == "tmpfs", ssh("cat /proc/mounts"))
    else:
        machine = router()
        ok(f"роутер с OpenWrt {OLD} загрузился", wait(VERSION, OLD, 180))
        ssh("uci set system.@system[0].hostname=moy-router; uci commit; sync")
    if part in ("vendor", "luci"):
        ssh("printf 'stock-password-1\\nstock-password-1\\n' | passwd root; sync")
        if part == "vendor":
            subprocess.run(["sshpass", "-p", "stock-password-1", "ssh", "-p", PORT, "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR", "root@" + ADDR,
                            "cat > /www/cgi-bin/x; chmod 755 /www/cgi-bin/x; echo '<meta http-equiv=refresh content=\"0;url=/cgi-bin/x\">' > /www/index.html; rm -rf /www/cgi-bin/luci /www/luci-static; sync; "
                            "(sleep 1; /etc/init.d/dropbear stop) >/dev/null 2>&1 &"], input=(Path(__file__).parent / "vendor.sh").read_bytes(), timeout=60)
            time.sleep(3)
    board = part in FIRST and BOARD or ssh("cat /tmp/sysinfo/board_name"); ok("имя платы", board == BOARD, board)
    part in ("temporary", "upgrade") and ok("интернет на роутере есть", wait(FOREIGN, "ok", 90))
    running.append(subprocess.Popen([xray, "run", "-c", tmp / "server.json"], stdout=subprocess.DEVNULL))
    app = subprocess.Popen([program], stdout=subprocess.PIPE, text=True, env={**os.environ, "DAZE_LAB": "1", "DAZE_LAB_PORT": PORT, "DAZE_LAB_SITE": "http://127.0.0.1:18681", "HOME": str(tmp),
        **({"DAZE_LAB_WAY": part, "DAZE_LAB_ID": "example_router-one"} if part in FIRST else {}), **({"DAZE_LAB_WEB": "2280"} if part in ("vendor", "luci") else {})})
    running.append(app); app.stdout.readline()
    url = re.search(r"http://\S+", app.stdout.readline())[0]
    with sync_playwright() as p:
        page = p.chromium.launch(channel="chrome").new_page(viewport={"width": 900, "height": 1200}, bypass_csp=True)
        page.on("dialog", lambda d: d.accept())
        wait_for = page.wait_for_function

        def patient(*args, **kw):
            try: return wait_for(*args, **kw)
            except Exception:
                print("окно программы:", page.inner_text("#result"), "\n" + page.inner_text("#log"), flush=True); raise
        page.wait_for_function = patient
        page.route("**/api/find", lambda r: r.fulfill(json={"ok": True, "data": {"hosts": [ADDR]}}))   # адрес виртуального роутера
        page.goto(url); page.check("#ready")
        found = lambda text, limit=60: page.wait_for_function("t => document.querySelector('#found').textContent.includes(t)", arg=text, timeout=limit * 1000)

        def press(selector, limit=120):
            page.evaluate("document.querySelector('#result').textContent = ''"); page.click(selector)
            page.wait_for_function("document.querySelector('#result').textContent && document.querySelector('#result').textContent !== 'Выполняется'", timeout=limit * 1000)
            return page.inner_text("#result"), page.inner_text("#log")

        site[LIST] = json.dumps(profile).encode()
        TITLE = "Example ZX900" if part == "luci" else "Example Router One"
        if part in FIRST:
            if part == "vendor":
                page.wait_for_function("!document.querySelector('#s-ways').hidden", timeout=60000); ok("программа видит заводскую прошивку", True); page.click("#way-openwrt")
            elif part == "luci":   # своя OpenWrt узнаётся по странице: для проверки чужого интерфейса говорим программе, что прошивка заводская
                page.route("**/api/check", lambda r: r.fulfill(json={"ok": True, "data": {"kind": "stock"}})); page.click("#check")
                page.wait_for_function("!document.querySelector('#s-ways').hidden", timeout=60000); page.click("#way-openwrt")
            elif part == "ssh":
                found(OLD); page.evaluate("openAny()")
            else:
                page.wait_for_function("!document.querySelector('#s-help').hidden", timeout=60000); page.click("#help-model")
            page.fill("#query", TITLE); page.click("#search"); page.click("#devices button.main")
            said, _ = press("#auto-start"); ok("без согласия не пишет", "согласие" in said, said)
            page.check("#agree-auto"); clean = hashlib.sha256((tmp / "router.img").read_bytes()).hexdigest() if part == "tftp" else ""
            if part == "vendor":   # неверный пароль: программа просит войти в её окне, остановка возвращает управление
                page.fill("#auto-password", "wrong-password"); page.click("#auto-start")
                page.wait_for_function("/Автоматический вход не выполнен|не нашла раздел/.test(document.querySelector('#log').textContent)", timeout=90000); page.click("#stop")
                page.wait_for_function("/остановлена/.test(document.querySelector('#result').textContent)", timeout=30000)
                ok("неверный пароль: есть следующий шаг", page.locator("#s-help").is_visible() and page.is_enabled("#auto-start"))
            if part in ("vendor", "luci"):
                page.fill("#auto-password", "stock-password-1")
            page.evaluate("document.querySelector('#result').textContent = ''"); page.click("#auto-start")
            if part == "luci":   # страница не называет выбранную модель: программа переспрашивает до загрузки файла
                page.wait_for_function("document.querySelector('#help-retry').textContent.startsWith('Модель проверена')", timeout=120000)
                ok("модель не названа роутером – программа переспросила", "Ничего не изменено" in page.inner_text("#result"), page.inner_text("#result"))
                page.unroute("**/api/check"); page.click("#help-retry")
            if part == "tftp":
                page.wait_for_function("/удерживайте кнопку Reset/.test(document.querySelector('#log').textContent)", timeout=90000)
                ok("компьютер получил временный адрес", "192.168.1.2/" in subprocess.run(["ip", "-4", "addr"], capture_output=True, text=True).stdout)
                boot = Bootloader(); boot.start()
                said = boot.say("tftpboot 0x48000000 other.bin\n"); ok("чужой файл не передан", "not found" in said, said[-300:])
                ok("диск роутера не изменился", hashlib.sha256((tmp / "router.img").read_bytes()).hexdigest() == clean)
                said = boot.say("tftpboot 0x48000000 EX-1_recovery.bin\n", limit=300); ok("загрузчик получил прошивку", f"= {len(body)} (" in said, said[-300:])
                boot.say(f"unzip 0x48000000 0x50000000 0x{len(new):x}\n", limit=60)
                said = boot.say(f"virtio write 0x50000000 0 0x{len(new) // 512:x}\n", limit=120); ok("загрузчик записал прошивку", "OK" in said, said[-500:])
                boot.q.terminate(); boot.q.wait()
                page.wait_for_function("/Ожидание подключения/.test(document.querySelector('#result').textContent)", timeout=60000)
                ok("временный адрес удалён", "192.168.1.2/" not in subprocess.run(["ip", "-4", "addr"], capture_output=True, text=True).stdout)
            else:
                try: machine.wait(300)
                except subprocess.TimeoutExpired: ok("роутер перезагрузился после записи", False, page.inner_text("#result"))
                else: ok("роутер перезагрузился после записи", True)
                page.wait_for_function("/Ожидание подключения/.test(document.querySelector('#result').textContent)", timeout=60000)
            password = ""
        else:
            act, agree, before = ("firmware-write", "#agree-write", NEW) if part == "temporary" else ("upgrade", "#agree-upgrade", OLD)
            button = f"[data-act={act}]"
            found(before)
            digest = lambda: hashlib.sha256((tmp / "router.img").read_bytes()).hexdigest()
            said, _ = press(button); ok("без согласия не пишет", "согласие" in said, said)
            page.check(agree)
            clean = digest()
            site[LIST] = json.dumps(other).encode()
            said, _ = press(button); ok("нет точного совпадения платы – запись не начата", "Не удалось автоматически подобрать" in said, said)
            ok("открыт ручной подбор прошивки", page.locator("#s-any").is_visible() and page.locator("#help-model").is_visible() and page.input_value("#query") != "", page.input_value("#query"))
            page.fill("#query", "router one"); page.click("#search"); page.wait_for_selector("#devices button")
            said, log = press("#devices button:text('Скачать файл')"); ok("файл, выбранный вручную, скачан", said == "Готово" and "проверен и сохранён" in log, said + log)
            if part == "temporary":
                # В образе виртуальной машины нет сведений о модели: выбранный вручную файл без них программа не пишет
                said, log = press("#devices button:text('Записать на роутер')"); ok("выбранный вручную файл без сведений о модели не записан", "не содержит сведений" in said, said + log)
                ok("после отказа есть следующий шаг", page.locator("#s-help").is_visible() and page.is_enabled("#help-retry"))
            site[LIST] = json.dumps(profile).encode(); page.is_checked(agree) or page.check(agree); good = site[f"/releases/{NEW}/targets/x86/64/{name}"]
            site[f"/releases/{NEW}/targets/x86/64/{name}"] = good[:-1] + b"x"
            said, _ = press(button); ok("подменённый файл – отказ", "Контрольная сумма" in said, said)
            site[f"/releases/{NEW}/targets/x86/64/{name}"] = good
            if part == "temporary":
                ok("после отказов диск роутера не изменился", digest() == clean)
            page.evaluate("document.querySelector('#result').textContent = ''"); page.click(button)
            try: machine.wait(240)
            except subprocess.TimeoutExpired: ok("роутер перезагрузился после записи", False, page.inner_text("#log"))
            else: ok("роутер перезагрузился после записи", True)
            print(page.inner_text("#log"))
            with open(tmp / "router.img", "rb") as f:
                ok("на диске новое ядро", f.read(20 << 20)[1 << 20:] == new[1 << 20:20 << 20] if part == "temporary" else True)
        machine = router()
        # Новая OpenWrt начинает без пароля
        page.wait_for_function("v => document.querySelector('#found').textContent.includes('OpenWrt ' + v) && !document.querySelector('#s-vpn').hidden", arg=NEW, timeout=400000)
        ok("программа сама дождалась роутера и продолжила", True)
        ok("постоянная OpenWrt " + NEW, ssh(VERSION) == NEW and ssh(ROOT) == "overlay", ssh(VERSION) + " " + ssh(ROOT))
        if part == "upgrade":
            ok("настройки сохранились", ssh("uci get system.@system[0].hostname") == "moy-router", ssh("uci get system.@system[0].hostname"))
        else:
            page.fill("#h-pass", "lab-password-1"); page.fill("#h-wifi", "Дом"); page.fill("#h-wpass", "wifi-password-1")
            said, log = press("#setup"); ok("пароль роутера задан", said == "Готово", said + log)
            password = "lab-password-1"; page.fill("#password", password) if page.is_visible("#password") else page.evaluate("p => document.querySelector('#password').value = p", password)
        ok("интернет на роутере есть", wait(FOREIGN, "ok", 120))
        page.fill("#link", "http://10.0.2.2:18681/t"); page.check("#agree-vpn")
        said, log = press("[data-act=install]", 600); ok("VPN установлен", said == "Готово", said + log)
        count = lambda: len(re.findall(r"accepted \S+:80\b", access.read_text(errors="replace"))) if access.exists() else 0
        n = count(); answered = ssh(FOREIGN) == "ok"; time.sleep(1)
        ok("сайты открываются через VPN", answered and count() > n, f"сайт: {answered}")
finally:
    for r in running:
        r.kill()
if failed and (tmp / "router.log").exists():
    print((tmp / "router.log").read_text(errors="replace")[-3000:])
sys.exit(bool(failed))
