#!/bin/sh
# Сборка программы для Windows: build.sh ПАПКА_GO ФАЙЛ.exe [flash]
# flash – только для проверки на своём роутере: разрешает менять прошивку, людям такую сборку не отдавать
set -eu
cd "$(dirname "$0")"
[ ! -f ../guide.py ] || python3 ../guide.py check   # в открытом коде инструкция уже готова
R=..; [ ! -d ../router ] || R=../router   # в открытом репозитории скрипты лежат в router/
cp $R/daze-router.sh $R/daze-router-check.sh assets/
GOTOOLCHAIN=local GOFLAGS=-p=1 CGO_ENABLED=0 GOOS="${GOOS:-windows}" GOARCH="${GOARCH:-amd64}" "$1/bin/go" build -trimpath -buildvcs=false -ldflags "-s -w -buildid= -X main.flash=${3:+1}" -o "$2" .
if command -v sha256sum >/dev/null; then sha256sum "$2"; else shasum -a 256 "$2"; fi
