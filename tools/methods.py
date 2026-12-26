#!/usr/bin/env python3
"""Способ первой установки OpenWrt для каждой модели: из таблицы OpenWrt и описаний поддержки моделей
в app/assets/methods.json. Своих списков моделей нет, спорные случаи не включаются – для них остаётся ручной порядок

Запуск: methods.py КАТАЛОГ (toh.json с openwrt.org, commits.json и profiles.json туда загружаются сами, нужен gh)
  web   файл загружается на странице обновления прошивки роутера
  ssh   заводская система сделана на основе OpenWrt и записывает официальный файл sysupgrade сама
  tftp  роутер с нажатой кнопкой Reset сам забирает файл с компьютера: [имя файла, адрес компьютера]
"""
import json
import re
import subprocess
import sys
import urllib.request
from collections import defaultdict
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

import memory

OUT = Path(__file__).resolve().parents[1] / "app/assets/methods.json"
SITE = "https://downloads.openwrt.org"
HASH = re.compile(r"(?:h=|id=|commit/)([0-9a-f]{12,40})")
FIRST = ("factory", "trx")  # виды файлов, которые принимает заводская прошивка
WEB = r"(?:web[ -]?(?:ui|interface|gui|page|admin|based)|webui|webgui|\bgui\b|(?:upgrade|update) page|browser|(?:oem|stock|vendor|original|factory) (?:web|firmware upgrade|firmware update|gui|ui))"
# «Загрузите factory через веб-интерфейс» в пределах одного шага, в любом порядке слов
STEP = re.compile(rf"(?:factory|\.trx|\.chk)[^\n]{{0,160}}{WEB}|{WEB}[^\n]{{0,160}}(?:factory|\.trx|\.chk)", re.I)
# Веб-страница появляется только после вскрытия корпуса, подмены загрузчика или команд – это не автоматический способ
HARD = re.compile(r"serial|uart|\bmtd\b|ubiformat|\bssh\b|telnet|u-?boot (?:web|http)|breed|exploit", re.I)
RENAME = re.compile(r"rename\s+[\"'`]?([\w.-]*factory[\w.-]*)[\"'`]?\s+to\s+[\"'`]?([\w.-]+\.(?:bin|img))", re.I)
BUTTON = re.compile(r"(?:press|hold|push)[^.]{0,80}(?:reset|button)|(?:reset|button)[^.]{0,80}(?:press|hold|push)", re.I)
PC = re.compile(r"static ip\s+(192\.168\.\d+\.\d+)", re.I)


def load(path, make):
    if not path.exists():
        path.write_text(json.dumps(make()))
    return json.loads(path.read_text())


def get(url):
    with urllib.request.urlopen(url, timeout=60) as r:
        return json.load(r)


def commits(shas):
    out, shas = {}, sorted(shas)
    for i in range(0, len(shas), 100):
        part = shas[i:i + 100]
        body = " ".join(f'c{j}:object(expression:"{s}"){{...on Commit{{message}}}}' for j, s in enumerate(part))
        r = subprocess.run(["gh", "api", "graphql", "-f", 'query={repository(owner:"openwrt",name:"openwrt"){' + body + "}}"], capture_output=True, text=True)
        data = json.loads(r.stdout)["data"]["repository"]
        out.update({s: data[f"c{j}"]["message"] for j, s in enumerate(part) if data.get(f"c{j}")})
    return out


def all_profiles():
    version = get(f"{SITE}/.versions.json")["stable_version"]
    targets = sorted({p["target"] for p in get(f"{SITE}/releases/{version}/.overview.json")["profiles"]})
    with ThreadPoolExecutor(8) as pool:
        found = pool.map(lambda t: get(f"{SITE}/releases/{version}/targets/{t}/profiles.json")["profiles"], targets)
    return {k: v for part in found for k, v in part.items()}


def single(profile):
    """Файл первой установки должен быть один: несколько похожих – разные способы"""
    for kind in FIRST:
        names = [x["name"] for x in profile["images"] if x["type"] == kind]
        if names:
            return names[0] if len(names) == 1 and not names[0].endswith(".ubi") else None
    return None


def tftp(name, text):
    """Имя, которое запрашивает загрузчик, должно относиться именно к этой модели"""
    flat = re.sub(r"\s*\n\s*", " ", text)
    if not BUTTON.search(flat) or not re.search("tftp", flat, re.I):
        return None
    own = [new for old, new in RENAME.findall(flat) if name in old]
    pc = set(PC.findall(flat))
    return [own[0], pc.pop()] if len(set(own)) == 1 and len(pc) == 1 else None


def table(toh, texts, profiles):
    ways, notes = defaultdict(set), defaultdict(set)
    for entry in toh["entries"]:
        e = dict(zip(toh["columns"], entry))
        sha = HASH.search(e["supportedsincecommit"] or "")
        for link in sum((e.get(c) or [] for c in memory.LINKS), []):
            part = link.rsplit("/", 1)[-1].split(f"{e['target']}-{e['subtarget']}-", 1)
            if len(part) == 2 and (m := memory.IMAGE.match(part[1])):
                ways[m[1]].update(e["installationmethods"] or [])
                notes[m[1]].add(texts.get(sha[1], "") if sha else "")
    web, ssh, net = [], [], {}
    for name, profile in sorted(profiles.items()):
        if name.endswith("-ubootmod"):
            continue
        if ways[name] & {"GL.Inet installation", "Sysupgrade"} and sum(x["type"] == "sysupgrade" for x in profile["images"]) == 1:
            ssh.append(name)
        if not single(profile):
            continue
        for text in sorted(notes[name]):
            if (way := tftp(name, text)):
                net[name] = way
        steps = [m[0] for text in notes[name] for m in STEP.finditer(text)]
        if "GUI OEM" in ways[name] or any(not HARD.search(s) for s in steps) and not any("serial" in w.lower() for w in ways[name]):
            web.append(name)
    return {"web": web, "ssh": ssh, "tftp": net}


if __name__ == "__main__":
    work = Path(sys.argv[1])
    toh = json.loads((work / "toh.json").read_text())
    column = toh["columns"].index("supportedsincecommit")
    texts = load(work / "commits.json", lambda: commits({m[1] for e in toh["entries"] if (m := HASH.search(e[column] or ""))}))
    result = table(toh, texts, load(work / "profiles.json", all_profiles))
    assert len(result["web"]) > 100, len(result["web"])
    OUT.write_text(json.dumps(result, separators=(",", ":")) + "\n")
    fit = {k for k, (ram, disk) in json.loads(memory.OUT.read_text()).items() if ram >= 256 and (not disk or disk >= 64)}
    print("страница роутера:", len(result["web"]), "из них хватает памяти:", len(fit & set(result["web"])))
    print("SSH:", len(result["ssh"]), "из них хватает памяти:", len(fit & set(result["ssh"])))
    print("по сети:", len(result["tftp"]), "из них хватает памяти:", len(fit & set(result["tftp"])))
