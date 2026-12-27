"""Запуск собранной программы на настоящей Windows и macOS: окно, поиск роутера, инструкция"""
import os, platform, re, subprocess, sys, zipfile
from pathlib import Path

from playwright.sync_api import sync_playwright

folder = Path(sys.argv[1]).resolve()
NAME = sys.argv[2] if len(sys.argv) > 2 else "DazeVPN-Router"
failed = []


def ok(name, value, note=""):
    print("да " if value else "НЕТ", name, note, flush=True)
    value or failed.append(name)


mac = sys.platform == "darwin"
if mac:
    # Штатная распаковка macOS, как двойным нажатием
    subprocess.run(["ditto", "-x", "-k", folder / (NAME + "-Mac.zip"), folder], check=True)
    program = folder / NAME
    ok("файл можно запускать", os.access(program, os.X_OK))
    kinds = subprocess.run(["lipo", "-archs", program], capture_output=True, text=True).stdout.split()
    ok("в файле есть версии для Intel и Apple M", set(kinds) == {"x86_64", "arm64"}, str(kinds))
    signed = subprocess.run(["codesign", "-dv", program], capture_output=True, text=True).stderr
    print("подпись:", signed.strip().replace("\n", " | "))
else:
    program = folder / (NAME + ".exe")
print(platform.platform(), platform.machine())
app = subprocess.Popen([program], stdout=subprocess.PIPE, text=True, encoding="utf-8")
try:
    app.stdout.readline()
    url = re.search(r"http://\S+", app.stdout.readline())[0]
    ok("программа запустилась", True)
    with sync_playwright() as p:
        page = p.chromium.launch(channel="chrome").new_page(viewport={"width": 900, "height": 1000}, bypass_csp=True)
        errors = []
        page.on("pageerror", lambda e: errors.append(str(e)))
        page.goto(url)
        ok("окно открывается", page.locator("#s-before").is_visible())
        ok("название программы", page.inner_text("h1") == ("Установка OpenWrt" if NAME == "DazeVPN-OpenWrt" else "Установка на роутер"))
        page.click("#manual")
        page.wait_for_function("document.querySelector('#manual-path').textContent")
        saved = page.inner_text("#manual-path")
        ok("инструкция сохраняется в «Загрузки»", saved.startswith("Сохранено") and "Downloads" in saved, saved)
        page.check("#ready")
        page.wait_for_function("!document.querySelector('#check').disabled && !/^Выполняется/.test(document.querySelector('#found').textContent)", timeout=60000)
        found = page.inner_text("#found")
        # У проверочной машины вместо роутера шлюз без страницы: программа должна честно сказать, что роутера нет
        ok("поиск завершается понятным ответом", found.startswith(("Роутер не обнаружен", "Обнаружен")), found)
        # Ни одна ошибка не должна оставлять человека без следующего шага
        free = "[...document.querySelectorAll('button')].filter(b => b.offsetParent).every(b => !b.disabled)"
        ways = lambda: page.locator("#s-help").is_visible() and page.locator("#help-manual").is_visible() and page.evaluate(free)
        page.fill("#host", "192.168.254.254"); page.click("#check")
        page.wait_for_function("document.querySelector('#found').className === 'bad'", timeout=60000)
        ok("роутер не отвечает: есть следующий шаг", ways() and page.locator("#help-retry").is_visible(), page.inner_text("#found"))
        page.click("#help-model")
        ok("ручной подбор прошивки открывается", page.locator("#s-any").is_visible() and page.locator("#any-keep").is_visible())
        page.fill("#query", "нет такой модели 000"); page.click("#search")
        page.wait_for_function("/не найдена/.test(document.querySelector('#devices').textContent)", timeout=60000)
        ok("модель не найдена: есть ссылки и другой способ", page.locator("#s-any a[href*='firmware-selector']").is_visible() and page.evaluate(free))
        ok("программа продолжает работать", app.poll() is None)
        app.kill(); app.wait()
        page.click("#help-find")
        page.wait_for_function("/не отвечает/.test(document.querySelector('#found').textContent)", timeout=60000)
        ok("программа закрыта: окно подсказывает, что делать", ways(), page.inner_text("#found"))
        ok("ошибок на странице нет", not errors, str(errors))
finally:
    app.kill()
sys.exit(bool(failed))
