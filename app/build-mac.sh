#!/bin/sh
# Сборка для Mac: build-mac.sh ПАПКА_GO ФАЙЛ.zip. Один файл для Intel и Apple M, без подписи Apple
set -eu
cd "$(dirname "$0")"
D=$(mktemp -d)
GOOS=darwin GOARCH=amd64 sh build.sh "$1" "$D/amd64"
GOOS=darwin GOARCH=arm64 sh build.sh "$1" "$D/arm64"
python3 - "$D" "$2" <<'P'
import os, struct, sys, zipfile
folder, out = sys.argv[1:]
parts = [(0x01000007, 3, open(folder + "/amd64", "rb").read()), (0x0100000C, 0, open(folder + "/arm64", "rb").read())]
head, body, at = struct.pack(">II", 0xCAFEBABE, 2), b"", 1 << 14
for cpu, sub, data in parts:
    head += struct.pack(">IIIII", cpu, sub, at, len(data), 14)
    body += data + bytes(-len(data) % (1 << 14))
    at = (1 << 14) + len(body)
info = zipfile.ZipInfo(os.path.basename(out).removesuffix(".zip").removesuffix("-Mac"), (2026, 12, 25, 0, 0, 0))
info.create_system, info.external_attr, info.compress_type = 3, 0o100755 << 16, zipfile.ZIP_DEFLATED
with zipfile.ZipFile(out, "w") as z:
    z.writestr(info, head + bytes((1 << 14) - len(head)) + body)
P
rm "$D/amd64" "$D/arm64"; rmdir "$D"
if command -v sha256sum >/dev/null; then sha256sum "$2"; else shasum -a 256 "$2"; fi
