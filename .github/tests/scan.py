"""Проверка собранных программ антивирусами перед выпуском. Угроза или сбой проверки останавливают выпуск

scan.py clamav|defender ПАПКА ОТВЕТ.json – проверка, scan.py report ПАПКА ПАПКА_ОТВЕТОВ ССЫЛКА – заключение для страницы выпуска
"""
import glob, hashlib, json, os, re, subprocess, sys, tempfile, zipfile
from datetime import datetime, timezone
from pathlib import Path

# Безвредный образец EICAR: если антивирус его не находит, проверка не работает. Строка собрана из частей
EICAR = "X5O!P%@AP[4\\PZX54(P^)7CC)7}$" + "EICAR-STANDARD-ANTIVIRUS-TEST-FILE" + "!$H+H*"


def run(*cmd):
    r = subprocess.run([str(c) for c in cmd], capture_output=True, text=True, encoding="utf-8", errors="replace")
    print("$", *cmd, "\n", r.stdout, r.stderr, flush=True)
    return r


def clamav(target):
    r = run("clamscan", "--infected", "--recursive", target)
    if r.returncode not in (0, 1):
        sys.exit("ClamAV завершился с ошибкой")
    return r.returncode == 0


def defender_path():
    found = sorted(glob.glob(r"C:\ProgramData\Microsoft\Windows Defender\Platform\*\MpCmdRun.exe"))
    return found[-1] if found else r"C:\Program Files\Windows Defender\MpCmdRun.exe"


def defender(target):
    r = run(defender_path(), "-Scan", "-ScanType", "3", "-File", Path(target).resolve(), "-DisableRemediation")
    if r.returncode == 0 and "found no threats" in r.stdout:
        return True
    if r.returncode == 2 and re.search(r"found \d+ threats|Threat", r.stdout):
        return False
    sys.exit("Microsoft Defender завершился с ошибкой")


def version(kind):
    if kind == "clamav":
        return "ClamAV", run("clamscan", "--version").stdout.strip().removeprefix("ClamAV ")
    run(defender_path(), "-SignatureUpdate")
    out = run("powershell", "-NoProfile", "-Command", "$s=Get-MpComputerStatus; $s.AMProductVersion+' '+$s.AntivirusSignatureVersion").stdout.split()
    return "Microsoft Defender", f"{out[0]}, базы {out[1]}" if len(out) == 2 else "версия не определена"


def check(kind, folder, out):
    scan = {"clamav": clamav, "defender": defender}[kind]
    name, ver = version(kind)
    with tempfile.TemporaryDirectory() as d:
        sample = Path(d) / "sample.zip"
        with zipfile.ZipFile(sample, "w") as z:
            z.writestr("eicar.com", EICAR)
        if scan(sample):
            sys.exit("Антивирус не распознал проверочный образец")
    result = {f.name: {"sha256": hashlib.sha256(f.read_bytes()).hexdigest(), "clean": scan(f)} for f in sorted(Path(folder).iterdir())}
    Path(out).write_text(json.dumps({"name": name, "version": ver, "time": datetime.now(timezone.utc).strftime("%d.%m.%Y %H:%M UTC"), "files": result}, ensure_ascii=False))
    bad = [n for n, r in result.items() if not r["clean"]]
    bad and sys.exit("Обнаружена угроза: " + ", ".join(bad))


def report(folder, scans, link):
    scans = [json.loads(p.read_text()) for p in sorted(Path(scans).glob("*.json"))]
    if len(scans) != 2:
        sys.exit("Нет ответа одного из антивирусов")
    print("**Проверка на вирусы**\n\n| Файл |", " | ".join(s["name"] for s in scans), "|\n|---|" + "---|" * len(scans))
    files = {f.name: hashlib.sha256(f.read_bytes()).hexdigest() for f in sorted(Path(folder).iterdir())}
    for name, sha in files.items():
        if any(s["files"][name] != {"sha256": sha, "clean": True} for s in scans):
            sys.exit("Проверен другой файл: " + name)
        print(f"| `{name}` |", " | ".join("Угроз не обнаружено" for _ in scans), "|")
    print()
    for s in scans:
        print(f"- {s['name']} {s['version']}, проверка {s['time']}")
    print(f"\nФайлы проверены на серверах GitHub сразу после сборки, [полный журнал проверки]({link}). Подтвердить результат можно на [VirusTotal](https://www.virustotal.com/gui/home/upload): загрузите скачанный файл")
    print("\n**SHA-256**\n\n```\n" + "\n".join(f"{sha}  {name}" for name, sha in files.items()) + "\n```")


if __name__ == "__main__":
    report(*sys.argv[2:]) if sys.argv[1] == "report" else check(*sys.argv[1:])
