#!/usr/bin/env python3
"""Память роутеров для программы: из таблицы OpenWrt в app/assets/memory.json, {модель: [RAM, Flash]} в МБ

Запуск: memory.py toh.json (файл https://openwrt.org/toh.json). Сайт открывается не всегда, поэтому таблица лежит в программе.
Flash 0 – большой накопитель (eMMC, карта). Если ревизии одной модели различаются, берём меньшую память
"""
import json
import re
import sys
from pathlib import Path

OUT = Path(__file__).resolve().parents[1] / "app/assets/memory.json"
IMAGE = re.compile(r"(.+?)-(?:squashfs|initramfs|ext4|ubifs|jffs2|factory|sysupgrade|preloader|bl31|kernel|uImage|sdcard|recovery)")
LINKS = [f"firmwareopenwrt{x}url" for x in ("install", "upgrade", "snapshotinstall", "snapshotupgrade")]


def flash(sizes):
    """["16", "microSD"] – 16 МБ и разъём для карты: система живёт в 16 МБ"""
    sizes = [s for s in sizes or [] if s and s != "-"]
    numbers = [int(m[0]) for s in sizes if (m := re.match(r"\d+", s))]
    if any("eMMC" in s for s in sizes) or sizes and not numbers:
        return 0
    return max(numbers, default=None)


def table(data):
    found = {}
    for entry in data["entries"]:
        e = dict(zip(data["columns"], entry))
        ram, disk = re.match(r"\d+", str(e.get("rammb"))), flash(e.get("flashmb"))
        ram = int(ram[0]) if ram else 4096 if str(e.get("rammb")).startswith("more than") else None
        for link in sum((e.get(c) or [] for c in LINKS), []):
            name = link.rsplit("/", 1)[-1].split(f"{e['target']}-{e['subtarget']}-", 1)
            if len(name) == 2 and (m := IMAGE.match(name[1])):
                found.setdefault(m[1], set()).add((ram, disk))
    out = {}
    for name, rows in found.items():
        if all(None not in r for r in rows):
            out[name] = [min(r for r, _ in rows), min((d for _, d in rows), key=lambda d: d or 10 ** 6)]
    return dict(sorted(out.items()))


if __name__ == "__main__":
    result = table(json.loads(Path(sys.argv[1]).read_text()))
    assert len(result) > 1500, len(result)
    OUT.write_text(json.dumps(result, separators=(",", ":")) + "\n")
    print(len(result), "моделей")
