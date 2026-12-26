#!/bin/sh
# AmneziaWG для роутеров из официального кода Amnezia: закреплённая версия и одна наша правка
# (настройка из файла). Запуск: build.sh ПАПКА_GO ПАПКА_САЙТА ФАЙЛ_СПИСКА
set -eu
TAG=v3.1.20261221
COMMIT=1015ffbe5c7c17b1911521bdd9c8f63b8bfc5c11
HERE=$(cd "$(dirname "$0")" && pwd)
GO=$1/bin/go; WEB=$2; MANIFEST=$3
W=$(mktemp -d); trap 'chmod -R u+w "$W"; rm -rf "$W"' EXIT
git -c advice.detachedHead=false clone -q --depth 1 -b $TAG https://github.com/amnezia-vpn/amneziawg-go "$W/src"
[ "$(git -C "$W/src" rev-parse HEAD)" = $COMMIT ] || { echo "Код версии $TAG изменился, сборка остановлена"; exit 1; }
git -C "$W/src" apply "$HERE/config-file.patch"
export GOPATH="$W/gopath" GOCACHE="$W/cache" GOFLAGS=-p=1 GOTOOLCHAIN=local CGO_ENABLED=0 GOOS=linux
mkdir -p "$WEB"; list=""
for a in x86_64:amd64: aarch64:arm64: armv7l:arm:5 mipsel:mipsle: ; do
  name=${a%%:*}; rest=${a#*:}
  (cd "$W/src" && GOARCH=${rest%%:*} GOARM=${rest#*:} GOMIPS=softfloat "$GO" build -trimpath -buildvcs=false -ldflags "-s -w -buildid=" -o "$W/$name" .)
  sum=$(sha256sum "$W/$name" | cut -d' ' -f1); file=awg-$name-$(echo "$sum" | cut -c1-16)
  install -m644 "$W/$name" "$WEB/$file"
  list="$list${list:+,}\"$name\":{\"url\":\"https://dazevpn.com/router/bin/$file\",\"sha256\":\"$sum\"}"
done
printf '{"awg":{%s},"source":"amnezia-vpn/amneziawg-go %s %s"}\n' "$list" $TAG $COMMIT > "$MANIFEST.tmp"
chmod 644 "$MANIFEST.tmp"; mv "$MANIFEST.tmp" "$MANIFEST"
cat "$MANIFEST"
