#!/bin/sh
# DazeVPN · проверка роутера перед установкой. ТОЛЬКО ЧТЕНИЕ: ничего не ставит и не меняет
# Ничего не отправляет: отчёт остаётся на экране. Пароли, ключи, адреса, MAC, имя Wi-Fi
# и серийный номер не читаются. ROOT и CMD_* нужны только тестам
# Код выхода: 0 – подходит, 1 – не подходит, 2 – подходит с ограничениями
ROOT="${ROOT:-}"
bad=0; warn=0
ok()   { echo "  [да]  $1"; }
note() { echo "  [!]   $1"; warn=$((warn + 1)); }
no()   { echo "  [нет] $1"; bad=$((bad + 1)); }
val()  { sed -n "s/^$1=['\"]\{0,1\}\([^'\"]*\)['\"]\{0,1\}\$/\1/p" "$ROOT/etc/openwrt_release" 2>/dev/null | head -1; }

echo "DazeVPN · проверка роутера"
echo
if [ ! -f "$ROOT/etc/openwrt_release" ]; then
  no "На роутере не OpenWrt. Этот установщик на такой прошивке не работает"
  echo; echo "Итог: не подходит. Откройте инструкцию для вашей прошивки"
  exit 1
fi
rel=$(val DISTRIB_RELEASE); target=$(val DISTRIB_TARGET); arch=$(val DISTRIB_ARCH); id=$(val DISTRIB_ID)
board=$(cat "$ROOT/tmp/sysinfo/board_name" 2>/dev/null); model=$(cat "$ROOT/tmp/sysinfo/model" 2>/dev/null)
echo "Модель:   ${model:-неизвестно} (${board:-?})"
echo "Прошивка: ${id:-?} ${rel:-?}"
echo "Платформа: ${target:-?}, ${arch:-?}"
echo

# Прошивки производителей на основе OpenWrt имеют тот же файл
case "$id" in
  OpenWrt) ok "Официальная OpenWrt" ;;
  *) no "Это прошивка на основе OpenWrt, а не официальная OpenWrt: ${id:-неизвестно}" ;;
esac
major=${rel%%.*}
case "$rel" in
  *SNAPSHOT*) no "Сборка SNAPSHOT: программы для неё меняются каждый день, поставьте стабильный выпуск" ;;
  [0-9]*) if [ "$major" -ge 25 ]; then ok "Версия поддерживается"
          elif [ "$major" -ge 23 ]; then note "Версия старая и у нас не проверена, лучше обновить OpenWrt"
          else no "Версия слишком старая, обновите OpenWrt"; fi ;;
  *) no "Не удалось определить версию" ;;
esac

if grep -qE '^[^ ]+ / (tmpfs|ramfs) ' "$ROOT/proc/mounts" 2>/dev/null; then
  no "Запущена временная система (initramfs): после перезагрузки всё пропадёт. Сначала поставьте полную прошивку"
fi

case "$arch" in
  aarch64*|x86_64*) ok "Процессор подходит" ;;
  arm_*) note "Процессор 32-битный, скорость VPN будет ниже" ;;
  mips*) note "Процессор слабый, скорость VPN будет низкой" ;;
  *) no "Процессор не поддерживается: ${arch:-неизвестно}" ;;
esac

mem=$(awk '/^MemTotal:/{print int($2/1024)}' "$ROOT/proc/meminfo" 2>/dev/null)
free=$(awk '/^MemAvailable:/{print int($2/1024)}' "$ROOT/proc/meminfo" 2>/dev/null)
if [ "${mem:-0}" -ge 220 ] && [ "${free:-0}" -ge 90 ]; then ok "Память: $mem МБ, свободно $free МБ"
elif [ "${mem:-0}" -ge 220 ]; then note "Памяти $mem МБ, но свободно только ${free:-0} МБ, нужно 90"
else no "Памяти ${mem:-0} МБ, для этого способа нужно 256. Для WireGuard и AmneziaWG хватит и меньше"; fi

disk=${CMD_DISK_KB:-$(df -k "$ROOT/overlay" 2>/dev/null | awk 'NR>1{print $(NF-2)}' | tail -1)}
disk=$(( ${disk:-0} / 1024 ))
# Память обычных роутеров сжимает файлы сама. На дисках и картах памяти программы занимают полный размер
need=40; case "$(awk '$2=="/overlay"{o=$3} $2=="/"{r=$3} END{print o?o:r}' "$ROOT/proc/mounts" 2>/dev/null)" in ext4|f2fs|xfs) need=120 ;; esac
if [ "$disk" -ge $need ]; then ok "Место для программ: $disk МБ"
elif [ -e "$ROOT/usr/bin/xray" ] && [ -e "$ROOT/usr/bin/sing-box" ] && [ "$disk" -ge 5 ]; then
  ok "Программы уже установлены, свободно ещё $disk МБ"
else no "Места для программ $disk МБ, нужно $need"; fi

pm=""; for p in apk opkg; do [ -x "$ROOT/usr/bin/$p" ] || [ -x "$ROOT/bin/$p" ] && { pm=$p; break; }; done
[ -n "$pm" ] && ok "Установка программ: $pm" || no "Не найдена установка программ (apk или opkg)"

year=${CMD_YEAR:-$(date +%Y)}
[ "$year" -ge 2026 ] && ok "Часы роутера идут верно" || no "На роутере неверная дата, VPN не подключится. Проверьте интернет и время"

for s in passwall passwall2 podkop openclash homeproxy ssr-plus mwan3; do
  [ -e "$ROOT/etc/init.d/$s" ] && note "Уже стоит $s: он тоже управляет трафиком, вместе они могут мешать друг другу"
done
if grep -qE "^[[:space:]]*option proto '?(wireguard|amneziawg)'?" "$ROOT/etc/config/network" 2>/dev/null; then
  note "На роутере уже настроен WireGuard, проверьте, что он не направляет весь трафик"
fi

echo
if [ "$bad" -gt 0 ]; then echo "Итог: не подходит, причин: $bad. Ничего не изменено"; exit 1; fi
if [ "$warn" -gt 0 ]; then echo "Итог: подходит с ограничениями: $warn. Ничего не изменено"; exit 2; fi
echo "Итог: роутер подходит. Ничего не изменено"
