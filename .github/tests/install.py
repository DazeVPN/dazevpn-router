"""Полная установка на настоящей Windows и macOS: программа ставит VPN на виртуальный роутер с официальной OpenWrt

Роутер – QEMU, сервер VPN – Xray на этой же машине с одноразовыми ключами. Серверы DazeVPN не участвуют
"""
import hashlib, http.server, io, json, os, platform, re, shutil, subprocess, sys, tempfile, threading, time, urllib.request, uuid, zipfile, zlib
from pathlib import Path

from playwright.sync_api import sync_playwright

program = Path(sys.argv[1]).resolve()
tmp, failed, started = Path(tempfile.mkdtemp()), [], time.time()
OPENWRT = "https://downloads.openwrt.org/releases/25.12.7/targets/x86/64/openwrt-25.12.7-x86-64-generic-squashfs-combined.img.gz"
XRAY = "https://github.com/XTLS/Xray-core/releases/download/v26.12.22/Xray-%s.zip"
SUMS = {OPENWRT: "3507d285d44b0f48edcedfad97f6c8d967f59be848abf23821b7898b86ba6039",
        XRAY % "macos-64": "feb840618e02b5df981a920f19b00222c5ff939dfde8e56ac2f7b2cf5a91e6da",
        XRAY % "macos-arm64-v8a": "c3557df4142391c5d10e9f05ef35bd7ed5ea0bb6e6d847eeb03ec350db2f130d",
        XRAY % "windows-64": "911102b2e68f91e38c44a54081657c25c586a1f4119a809b68e24c2e382a369d",
        XRAY % "linux-64": "70d9c5eaee8950b117c1a00ee118ae1e65d3bfd4217c7447a4b37b0cb9d7d34e"}


def ok(name, value, note=""):
    print(f"{time.time() - started:4.0f} с  " + ("да " if value else "НЕТ"), name, "" if value else note, flush=True)
    value or failed.append(name)


def get(url):
    data = urllib.request.urlopen(url, timeout=120).read()
    assert hashlib.sha256(data).hexdigest() == SUMS[url], "контрольная сумма: " + url
    return data


def ssh(cmd, timeout=40):
    try:
        return subprocess.run(["ssh", "-p", "2222", "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=" + str(tmp / "known"),
                               "-o", "LogLevel=ERROR", "-o", "ConnectTimeout=8", "-o", "BatchMode=yes", "root@127.0.0.1", cmd],
                              capture_output=True, text=True, encoding="utf-8", timeout=timeout, stdin=subprocess.DEVNULL).stdout.strip()
    except subprocess.TimeoutExpired:
        return ""


def wait(cmd, value, seconds):
    end = time.time() + seconds
    while time.time() < end:
        if ssh(cmd) == value:
            return True
        time.sleep(3)
    return False


# Сервер VPN
system = {"Darwin": "macos-arm64-v8a" if platform.machine() == "arm64" else "macos-64", "Windows": "windows-64", "Linux": "linux-64"}[platform.system()]
zipfile.ZipFile(io.BytesIO(get(XRAY % system))).extractall(tmp)
xray = tmp / ("xray.exe" if os.name == "nt" else "xray")
xray.chmod(0o755)
private, public = [l.split(": ", 1)[1] for l in subprocess.run([xray, "x25519"], capture_output=True, text=True).stdout.splitlines()[:2]]
user, access = str(uuid.uuid4()), tmp / "access.log"
(tmp / "server.json").write_text(json.dumps({"log": {"loglevel": "warning", "access": str(access)}, "inbounds": [{
    "listen": "127.0.0.1", "port": 18604, "protocol": "vless", "settings": {"clients": [{"id": user}], "decryption": "none"},
    "streamSettings": {"network": "tcp", "security": "reality", "realitySettings": {
        "dest": "www.microsoft.com:443", "serverNames": ["www.microsoft.com"], "privateKey": private, "shortIds": ["a1b2c3d4"]}}}],
    "outbounds": [{"protocol": "freedom"}]}))
answer = (Path(__file__).parent / "router.json").read_text(encoding="utf-8").replace('"USER"', f'"{user}"').replace('"PUBLIC"', f'"{public}"').encode()


class Link(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = b"1" if self.path.endswith("/state") else answer
        self.send_response(200); self.send_header("Content-Length", str(len(body))); self.end_headers(); self.wfile.write(body)

    def log_message(self, *a): pass


links = http.server.ThreadingHTTPServer(("127.0.0.1", 18681), Link)
threading.Thread(target=links.serve_forever, daemon=True).start()

# Роутер: первая сетевая карта – домашняя сеть, вторая – интернет, как в настоящем
# После архива в файле идёт подпись OpenWrt, поэтому не gzip, а zlib. Второй раздел увеличиваем до 500 МБ:
# OpenWrt займёт его при первом запуске
disk = bytearray(zlib.decompressobj(31).decompress(get(OPENWRT)))
start = int.from_bytes(disk[470:474], "little")
disk[474:478] = (500 * 2048).to_bytes(4, "little")
with open(tmp / "router.img", "wb") as f:
    f.write(disk); f.truncate((start + 500 * 2048) * 512)
qemu = shutil.which("qemu-system-x86_64") or r"C:\Program Files\qemu\qemu-system-x86_64.exe"
running = [subprocess.Popen([xray, "run", "-c", tmp / "server.json"], stdout=subprocess.DEVNULL),
           subprocess.Popen([qemu, "-M", "q35", "-m", "512", "-smp", "2", "-display", "none", "-serial", f"file:{tmp / 'router.log'}",
                             "-drive", f"file={tmp / 'router.img'},format=raw,if=virtio",
                             "-nic", "user,model=virtio-net-pci,net=192.168.1.0/24,dhcpstart=192.168.1.100,hostfwd=tcp:127.0.0.1:2222-192.168.1.1:22",
                             "-nic", "user,model=virtio-net-pci"])]
FOREIGN = "wget -4 -q -T 15 -O /dev/null http://www.gstatic.com/generate_204 && echo ok"
STATE = "md5sum /etc/config/network /etc/config/firewall /etc/config/dhcp /etc/config/wireless 2>/dev/null; crontab -l 2>/dev/null; ls /etc/init.d; apk list -I 2>/dev/null | sort"


def through_vpn():
    """Ответил ли сайт и прошёл ли запрос через сервер VPN. Порт 80 – только наш запрос: сам Xray проверяет сервер по 443"""
    count = lambda: len(re.findall(r"accepted \S+:80\b", access.read_text(errors="replace"))) if access.exists() else 0
    before = count()
    answered = ssh(FOREIGN) == "ok"
    time.sleep(1)
    return answered, count() > before


try:
    print(platform.platform(), platform.machine())
    ok("роутер с OpenWrt загрузился", wait("ubus call system board | jsonfilter -e '@.release.version'", "25.12.7", 300))
    ok("интернет на роутере есть", wait(FOREIGN, "ok", 120))
    print("место и память:", ssh("df -h /overlay | tail -1; grep overlay /proc/mounts; free -m | sed -n 2p").replace("\n", " | "))
    before = ssh(STATE)
    app = subprocess.Popen([*sys.argv[2:], program], stdout=subprocess.PIPE, text=True, encoding="utf-8", env={**os.environ, "DAZE_LAB": "1", "DAZE_LAB_PORT": "2222"})
    running.append(app)
    app.stdout.readline()
    url = re.search(r"http://\S+", app.stdout.readline())[0]
    with sync_playwright() as p:
        page = p.chromium.launch(channel="chrome").new_page(viewport={"width": 900, "height": 1200}, bypass_csp=True)
        page.on("dialog", lambda d: d.accept())
        page.goto(url)

        def press(selector, limit=120):
            """Нажать кнопку и дождаться ответа программы"""
            page.evaluate("document.querySelector('#result').textContent = ''")   # ответ на прошлую кнопку
            page.click(selector)
            page.wait_for_function("document.querySelector('#result').textContent && document.querySelector('#result').textContent !== 'Выполняется'", timeout=limit * 1000)
            return page.inner_text("#result"), page.inner_text("#log")

        page.check("#ready")
        page.wait_for_function("!document.querySelector('#check').disabled && !/^Выполняется/.test(document.querySelector('#found').textContent)", timeout=60000)
        page.fill("#host", "127.0.0.1")
        page.click("#check")
        page.wait_for_function("/OpenWrt 25/.test(document.querySelector('#found').textContent)", timeout=60000)
        ok("программа определила OpenWrt", "25.12.7" in page.inner_text("#found"), page.inner_text("#found"))
        page.fill("#link", "http://10.0.2.2:18681/t")
        said, _ = press("[data-act=install]")
        ok("без согласия ничего не ставит", "согласие" in said, said)
        page.check("#agree-vpn")
        ssh("dd if=/dev/zero of=/overlay/fill bs=1M count=$(($(df -k /overlay | awk 'NR>1{print $(NF-2)}') / 1024 - 70))", 120)
        said, log = press("[data-act=install]")
        ok("на роутер без места ничего не ставит", "нужно 120" in log and "Ничего не изменено" in log and ssh(STATE) == before, said + log)
        ssh("rm /overlay/fill; sync")
        said, log = press("[data-act=install]", 900)
        print(log)
        ok("VPN установлен", said == "Готово", said)
        if said == "Готово":
            answered, used = through_vpn()
            ok("сайты открываются", answered); ok("трафик идёт через VPN", used)
            said, log = press("[data-name=status]")
            ok("состояние", "VPN: включён" in log and "через VPN: есть" in log, log)
            press("[data-name=off]"); answered, used = through_vpn()
            ok("после выключения работает обычный интернет", answered and not used, f"сайт ответил: {answered}, через VPN: {used}")
            said, _ = press("[data-name=on]"); answered, used = through_vpn()
            ok("VPN снова включается", said == "Готово" and answered and used, said)
            said, _ = press("[data-name=remove]", 240)
            after = ssh(STATE)
            ok("удаление возвращает роутер в прежнее состояние", said == "Готово" and after == before,
               said + "\n" + "\n".join(sorted(set(after.splitlines()) ^ set(before.splitlines())))[:1500])
            answered, used = through_vpn()
            ok("после удаления работает обычный интернет", answered and not used, f"сайт ответил: {answered}, через VPN: {used}")
finally:
    for r in running:
        r.kill()
if failed and (tmp / "router.log").exists():
    print((tmp / "router.log").read_text(encoding="utf-8", errors="replace")[-2500:])
sys.exit(bool(failed))
