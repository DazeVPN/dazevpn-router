#!/bin/sh
# DazeVPN для роутера с OpenWrt: ставит подключение, выбранное в приложении (VLESS, WireGuard
# или AmneziaWG), само обновляет ключ и правила, меняет подключение вслед за приложением,
# делает копию настроек и возвращает всё назад, если что-то пошло не так
# Программы: xray, sing-box – из репозитория OpenWrt, AmneziaWG – из официального кода Amnezia
# daze-router install [ссылка] | update | status | on | off | restore | uninstall | watch
# Меняет только: /etc/xray/config.json, /etc/sing-box/config.json, их включение, свою
# службу /etc/init.d/daze-awg, задание в cron и папку /etc/daze-router. Сеть, Wi-Fi, пароли и файрвол не трогает
D=/etc/daze-router
LOCK=/tmp/daze-router.lock
SELF=/usr/bin/daze-router
TEST_URL="${DAZE_TEST_URL:-http://connectivitycheck.gstatic.com/generate_204}"
SITE=https://dazevpn.com/router
UPDATE_EVERY=3600      # плановое обновление
POLL="${DAZE_POLL:-50}"  # столько секунд в минуту следим, не выбрали ли в приложении другое подключение
FAILS_TO_PAUSE=3       # минут без VPN до возврата обычного интернета
umask 077

say() { echo "$*"; logger -t daze-router "$*" 2>/dev/null; }
now() { date +%s; }
get() { cat "$D/$1" 2>/dev/null; }
put() { echo "$2" > "$D/$1"; }
json() { jsonfilter -i "$1" -e "$2" 2>/dev/null; }

lock() {
  if ! mkdir "$LOCK" 2>/dev/null; then
    pid=$(cat "$LOCK/pid" 2>/dev/null)
    [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null && return 1
    rm -rf "$LOCK"; mkdir "$LOCK" || return 1
  fi
  echo $$ > "$LOCK/pid"; trap 'rm -rf /tmp/daze-router.lock' EXIT INT TERM
}
unlock() { rm -rf /tmp/daze-router.lock; trap - EXIT INT TERM; }

# Сертификат проверяется всегда. http разрешён только стенду
fetch() {
  case "$1" in https://*) ;; *) [ "$DAZE_LAB" = 1 ] || return 1 ;; esac
  # VPN может не работать, а вместе с ним и поиск адресов: свой сайт открываем по запомненному адресу
  case "$1" in https://sub.dazevpn.com/*|https://dazevpn.com/*)
    ip=$(get control); [ -n "$ip" ] && command -v curl >/dev/null &&
      curl -fsS -m 40 --connect-timeout 8 --resolve "sub.dazevpn.com:443:$ip" --resolve "dazevpn.com:443:$ip" -o "$2" "$1" 2>/dev/null && [ -s "$2" ] && return 0 ;;
  esac
  wget -q -T 15 -O "$2" "$1" 2>/dev/null && [ -s "$2" ]
}

kind() { k=$(cat "$D/kind" 2>/dev/null); echo "${k:-vless}"; }
kind_name() { case "$1" in wg) echo WireGuard ;; awg) echo AmneziaWG ;; *) echo VLESS ;; esac; }

services_stop() { /etc/init.d/sing-box stop >/dev/null 2>&1; }
link_start() {   # подключение к серверу; WireGuard держит сам sing-box
  k=$(kind)
  if [ "$k" = vless ]; then
    uci -q set xray.enabled.enabled=1; uci -q commit xray
    /etc/init.d/xray enable; /etc/init.d/xray restart >/dev/null 2>&1
  elif [ -x /etc/init.d/xray ]; then
    uci -q set xray.enabled.enabled=0; uci -q commit xray
    /etc/init.d/xray stop >/dev/null 2>&1; /etc/init.d/xray disable
  fi
  if [ "$k" = awg ]; then awg_service; /etc/init.d/daze-awg enable; /etc/init.d/daze-awg restart >/dev/null 2>&1
  elif [ -x /etc/init.d/daze-awg ]; then /etc/init.d/daze-awg stop >/dev/null 2>&1; /etc/init.d/daze-awg disable; fi
}
services_start() {
  link_start
  uci -q set sing-box.main.enabled=1; uci -q set sing-box.main.user=root; uci -q commit sing-box
  /etc/init.d/sing-box enable; sleep 2
  /etc/init.d/sing-box restart >/dev/null 2>&1
}
tun_off() {   # обычный интернет сразу, подключение к серверу остаётся: через него проверяем, ожил ли он
  services_stop
  uci -q set sing-box.main.enabled=0; uci -q commit sing-box
}

awg_service() {
  mkdir -p "$D/bin"
  cat > "$D/bin/awg-run" <<'RUN'
#!/bin/sh
D=/etc/daze-router
DAZE_UAPI_FILE=$D/awg.conf "$D/bin/awg" -f dzawg & p=$!
trap 'kill $p 2>/dev/null; wait $p; exit 0' TERM INT
i=0; while [ ! -d /sys/class/net/dzawg ] && [ $i -lt 10 ]; do sleep 1; i=$((i + 1)); done
read -r addr mtu < "$D/awg.addr"
ip addr add "$addr" dev dzawg; ip link set dzawg mtu "$mtu" up
wait $p
RUN
  chmod 700 "$D/bin/awg-run"
  cat > /etc/init.d/daze-awg <<'RC'
#!/bin/sh /etc/rc.common
START=98
STOP=10
USE_PROCD=1
start_service() {
  [ -s /etc/daze-router/awg.conf ] || return 0
  procd_open_instance
  procd_set_param command /etc/daze-router/bin/awg-run
  procd_set_param respawn 60 5 0
  procd_close_instance
}
RC
  chmod 755 /etc/init.d/daze-awg
}

link_running() {
  case "$(kind)" in vless) pidof xray >/dev/null ;; awg) pidof awg >/dev/null ;; *) true ;; esac
}
net_ok() { wget -4 -q -T 8 -O /dev/null "$TEST_URL" 2>/dev/null; }
healthy() {   # интернет через VPN с самого роутера
  pidof sing-box >/dev/null && link_running && net_ok
}
alive_behind() {   # сервер отвечает, пока домашний трафик идёт напрямую
  p=""
  if [ "$(kind)" != vless ]; then
    [ -f "$D/probe.json" ] || return 1
    sing-box run -c "$D/probe.json" >/dev/null 2>&1 & p=$!; sleep 2
  fi
  curl -s -m 8 -o /dev/null --socks5-hostname 127.0.0.1:10808 "$TEST_URL" 2>/dev/null; r=$?
  [ -n "$p" ] && { kill $p; wait $p; } 2>/dev/null
  return $r
}
wait_healthy() {   # $1 – сколько секунд ждать
  till=$(($(now) + ${1:-25})); while [ "$(now)" -lt $till ]; do sleep 2; healthy && return 0; done; return 1
}

# Рабочая настройка: конфиги служб и наши файлы подключения. Пути при удалении – только буквальные
OWN="kind probe.json awg.conf awg.addr bin/awg"
snapshot() {  # $1 – папка: текущие рабочие конфиги
  rm -rf /etc/daze-router/snap.new /etc/daze-router/snap.old
  mkdir -p /etc/daze-router/snap.new/bin
  for s in xray sing-box; do [ -f "/etc/$s/config.json" ] && cp "/etc/$s/config.json" "/etc/daze-router/snap.new/$s.json"; done
  for f in $OWN; do [ -f "$D/$f" ] && cp "$D/$f" "/etc/daze-router/snap.new/$f"; done
  [ -d "$1" ] && mv "$1" /etc/daze-router/snap.old
  mv /etc/daze-router/snap.new "$1"; rm -rf /etc/daze-router/snap.old
}
place() { mkdir -p "$(dirname "$2")"; cp "$1" "$2.new" && mv "$2.new" "$2"; }
use() {       # $1 – папка с конфигами → рабочие
  [ -f "$1/sing-box.json" ] && [ -f "$1/kind" ] || return 1
  if [ "$(cat "$1/kind")" = vless ]; then [ -f "$1/xray.json" ] && place "$1/xray.json" /etc/xray/config.json || return 1; fi
  place "$1/sing-box.json" /etc/sing-box/config.json || return 1
  rm -f /etc/daze-router/probe.json /etc/daze-router/awg.conf /etc/daze-router/awg.addr
  for f in $OWN; do if [ -f "$1/$f" ]; then place "$1/$f" "$D/$f" || return 1; fi; done
}

cpu() {
  case "$(uname -m)" in
    armv*) echo armv7l ;;
    mips*) [ "$(printf '\1\0' | hexdump -e '1/2 "%d"')" = 1 ] && echo mipsel || echo mips ;;
    *) uname -m ;;
  esac
}
packages() { case "$1" in vless) echo "xray-core sing-box kmod-tun curl" ;; *) echo "sing-box kmod-tun curl" ;; esac; }
packages_add() {   # чего не хватает для подключения $1; запоминаем, чтобы потом удалить только своё
  need=""; for p in $(packages "$1"); do pkg_installed $p || need="$need $p"; done
  [ -z "$need" ] && return 0
  say "Устанавливаю:$need"
  pkg_add $need >"$D/install.log" 2>&1 || { say "Программы не установились"; tail -3 "$D/install.log"; return 1; }
  echo "$need" >> "$D/packages"
}

# 0 – применено, 1 – ошибка, 2 – изменений нет, 3 – подписка закончилась
update() {
  link=$(get link); [ -n "$link" ] || { say "Нет ссылки на подписку. Запустите: daze-router install"; return 1; }
  W=$D/work; rm -rf "$W"; mkdir -p "$W" "$D/rules"
  fetch "$link/config" "$W/all.json" || { say "Не удалось получить настройку DazeVPN, работает прежняя"; return 1; }
  [ "$(json "$W/all.json" '@.v')" = 1 ] || { say "Нужна новая версия программы DazeVPN для роутера, работает прежняя настройка"; return 1; }
  if [ "$(json "$W/all.json" '@.status')" = expired ]; then return 3; fi
  new=$(json "$W/all.json" '@.kind')
  case "$new" in vless|wg|awg) ;; *) say "Неизвестное подключение, работает прежняя настройка"; return 1 ;; esac
  hash=$(json "$W/all.json" '@.hash'); old=$(kind)
  put updated "$(now)"; ip=$(json "$W/all.json" '@.control'); [ -n "$ip" ] && put control "$ip"
  [ -n "$hash" ] && [ "$hash" = "$(get hash)" ] && [ "$1" != force ] && { rm -rf "$W"; return 2; }

  n=0
  while name=$(json "$W/all.json" "@.rules[$n].name") && [ -n "$name" ]; do
    case "$name" in *[!a-z0-9-]*) say "Неверное имя списка"; return 1 ;; esac
    sum=$(json "$W/all.json" "@.rules[$n].sha256"); url=$(json "$W/all.json" "@.rules[$n].url")
    if [ "$(sha256sum "$D/rules/$name.srs" 2>/dev/null | cut -d' ' -f1)" != "$sum" ]; then
      fetch "$url" "$W/$name.srs" && [ "$(sha256sum "$W/$name.srs" | cut -d' ' -f1)" = "$sum" ] ||
        { say "Список $name скачался с ошибкой, работает прежняя настройка"; return 1; }
    fi
    n=$((n + 1))
  done
  packages_add "$new" || return 1
  echo "$new" > "$W/kind"; json "$W/all.json" '@.singbox' > "$W/sing-box.json"
  if [ "$new" = vless ]; then json "$W/all.json" '@.xray' > "$W/xray.json"; else json "$W/all.json" '@.probe' > "$W/probe.json"; fi
  if [ "$new" = awg ]; then
    c=$(cpu); sum=$(json "$W/all.json" "@.awg.program.$c.sha256"); url=$(json "$W/all.json" "@.awg.program.$c.url"); mkdir -p "$W/bin"
    [ -n "$sum" ] || { say "AmneziaWG для процессора $c пока нет, работает прежняя настройка"; return 1; }
    if [ "$(sha256sum "$D/bin/awg" 2>/dev/null | cut -d' ' -f1)" = "$sum" ]; then cp "$D/bin/awg" "$W/bin/awg"
    else fetch "$url" "$W/bin/awg" && [ "$(sha256sum "$W/bin/awg" | cut -d' ' -f1)" = "$sum" ] ||
      { say "Программа AmneziaWG скачалась с ошибкой, работает прежняя настройка"; return 1; }; fi
    chmod 700 "$W/bin/awg"
    json "$W/all.json" '@.awg.uapi' > "$W/awg.conf"
    echo "$(json "$W/all.json" '@.awg.address') $(json "$W/all.json" '@.awg.mtu')" > "$W/awg.addr"
  fi
  rm -rf "$D/rules.prev"; cp -r "$D/rules" "$D/rules.prev"
  for f in "$W"/*.srs; do [ -f "$f" ] && mv "$f" "$D/rules/"; done
  { [ "$new" != vless ] || xray run -test -c "$W/xray.json"; } >"$W/test.log" 2>&1 && sing-box check -c "$W/sing-box.json" >>"$W/test.log" 2>&1 || {
    say "Новая настройка не прошла проверку, работает прежняя"; rules_back; return 1; }

  snapshot "$D/previous"; put applying "$(now)"
  use "$W"
  if [ "$(get mode)" = off ]; then
    link_start   # VPN выключен человеком: конфиг обновили, не включаем
  else
    services_start
    # Серверу нужно до полуминуты, чтобы принять новый ключ
    if wait_healthy 70; then put mode on
    # Другое подключение выбрал человек, прежний ключ уже отключён: возвращаться некуда
    elif [ "$old" != "$new" ] && [ -f "$D/hash" ]; then pause "Подключение $(kind_name "$new") пока не отвечает"
    else say "С новой настройкой интернета нет, возвращаю прежнюю"; go_back; return 1; fi
  fi
  put hash "$hash"; rm -rf "$W" "$D/rules.prev" "$D/applying"; put fails 0
  [ "$(get mode)" = paused ] || say "Настройка DazeVPN обновлена, подключение $(kind_name "$new")"
  return 0
}
rules_back() { [ -d "$D/rules.prev" ] && { rm -rf "$D/rules"; mv "$D/rules.prev" "$D/rules"; }; }
go_back() {
  rules_back
  if use "$D/previous"; then services_start; wait_healthy || pause "Прежняя настройка тоже не отвечает"
  else pause "Прежней настройки нет"; fi
  rm -f "$D/applying"
}

pause() { tun_off; put mode paused; put good 0; say "$1. Включён обычный интернет, VPN вернётся сам, когда сервер ответит"; }

good_again() {   # сервер ответил два раза подряд – возвращаем VPN
  g=$(($(get good || echo 0) + 1)); put good $g; [ $g -ge 2 ] || return 0
  services_start; if wait_healthy; then put mode on; put fails 0; say "VPN снова работает"; else tun_off; put good 0; fi
}
follow() {    # выбрали другое подключение или продлили подписку – перестраиваемся сразу
  link=$(get link); [ -n "$link" ] || return 0
  fetch "$link/state" /tmp/daze-router.state || return 0
  s=$(cat /tmp/daze-router.state); [ "$s" = "$(get state)" ] && return 0
  lock || return 0
  update; r=$?
  case $r in 0|2) put state "$s" ;; 3) put state "$s"; [ "$(get mode)" = on ] && pause "Подписка закончилась" ;; esac
  # Подписку продлили, настройка та же: включаем сразу
  [ $r = 2 ] && [ "$(get mode)" = paused ] && { services_start; if wait_healthy; then put mode on; put fails 0; say "VPN снова работает"; else tun_off; fi; }
  unlock
}
watch() {     # раз в минуту из cron
  end=$(($(now) + POLL)); lock || return 0
  check_vpn; unlock
  # Последний круг заканчивается до следующей минуты, иначе cron её пропустит
  while [ -d "$D" ] && [ "$(now)" -lt $end ]; do
    follow
    if [ "$(get mode)" = paused ] && lock; then if alive_behind; then good_again; else put good 0; fi; unlock; fi
    [ $(($(now) + 10)) -lt $end ] || break; sleep 10; done
}
check_vpn() {
  [ -d "$D" ] || return 0
  # Питание пропало посреди обновления: настройка не подтверждена – возвращаем прежнюю
  if [ -f "$D/applying" ]; then say "Прошлое обновление не закончилось, возвращаю прежнюю настройку"; go_back; return; fi
  case "$(get mode)" in
    off) return ;;
    paused)
      p=$(($(get tick || echo 0) + 1)); put tick $p
      if alive_behind; then
        good_again
      else put good 0; [ $((p % 5)) = 0 ] && update >/dev/null; fi ;;
    on)
      if healthy; then
        put fails 0
        [ $(($(now) - $(get updated || echo 0))) -ge $((UPDATE_EVERY + $(get shift || echo 0))) ] && { update; [ $? = 3 ] && pause "Подписка закончилась"; }
        return
      fi
      f=$(($(get fails || echo 0) + 1)); put fails $f
      # Вход могли сменить: спрашиваем новую настройку сразу, не ждём часа
      update; r=$?
      [ $r = 0 ] && return
      [ $r = 3 ] && { pause "Подписка закончилась"; return; }
      [ $f -ge $FAILS_TO_PAUSE ] && pause "VPN не отвечает $f минуты" ;;
  esac
}

pkg_installed() { if command -v apk >/dev/null; then apk info -e "$1" >/dev/null 2>&1; else opkg list-installed 2>/dev/null | grep -q "^$1 "; fi; }
pkg_add() { if command -v apk >/dev/null; then apk update >/dev/null 2>&1; apk add "$@"; else opkg update >/dev/null 2>&1; opkg install "$@"; fi; }
pkg_del() { if command -v apk >/dev/null; then apk del "$@"; else opkg remove "$@"; fi; }

ask() { [ "$DAZE_YES" = 1 ] && return 0; printf '%s [да/нет]: ' "$1"; read -r a; case "$a" in да|Да|ДА|y|Y|yes) return 0 ;; esac; return 1; }

backup() {
  B=$D/backup; [ -d "$B" ] && return 0       # самая первая копия – до DazeVPN, её не перезаписываем
  mkdir -p "$B"; snapshot "$B/configs"
  for c in xray sing-box; do [ -f "/etc/config/$c" ] && cp "/etc/config/$c" "$B/uci-$c"; done
  crontab -l > "$B/crontab" 2>/dev/null
  if command -v sysupgrade >/dev/null; then sysupgrade -b "$B/openwrt-settings.tar.gz" >/dev/null 2>&1; fi
  [ -s "$B/openwrt-settings.tar.gz" ] || tar -czf "$B/openwrt-settings.tar.gz" -C / etc/config 2>/dev/null
  [ -s "$B/openwrt-settings.tar.gz" ]
}

# До DazeVPN на роутере мог остаться чужой нерабочий VPN: он не пускает роутер в интернет
# 0 – он мешал и теперь остановлен, 1 – не мешает или дело не в нём
old_vpn_stop() {
  pidof sing-box >/dev/null || return 1
  for i in 1 2 3; do net_ok && return 1; sleep 3; done
  services_stop; for i in 1 2 3; do sleep 2; net_ok && return 0; done
  /etc/init.d/sing-box start >/dev/null 2>&1; return 1
}

install() {
  check=$(dirname "$0")/daze-router-check.sh
  [ -f "$check" ] || { check=/tmp/daze-router-check.sh; fetch "$SITE/daze-router-check.sh" "$check" || { echo "Нет связи с dazevpn.com. Проверьте интернет на роутере. Ничего не изменено"; return 1; }; }
  sh "$check"; r=$?; [ $r = 1 ] && return 1; echo
  link=$1
  [ -n "$link" ] || { printf 'Вставьте ссылку «Подписка» из карточки профиля: '; read -r link; }
  link=$(echo "$link" | sed 's/[?#].*//; s#/$##; s#/config$##' | tr -d ' \r')
  case "$link" in https://*/api/happ/router/*) ;; *) [ "$DAZE_LAB" = 1 ] || { echo "Это не ссылка для роутера. Она начинается с https:// и содержит /router/"; return 1; } ;; esac
  # Интернет и подписку проверяем до любых изменений
  old=""; [ -d "$D" ] || { old_vpn_stop && old=1 && echo "На роутере стоит другой VPN, и он не работает. На время установки он выключен"; }
  old_back() { [ -z "$old" ] || /etc/init.d/sing-box start >/dev/null 2>&1; }
  T=/tmp/daze-router.first; if ! fetch "$link/config" "$T"; then
    rm -f "$T"; old_back; echo "Не удалось открыть подписку. Проверьте интернет на роутере и ссылку. Ничего не изменено"; return 1; fi
  first=$(json "$T" '@.status'); first_kind=$(json "$T" '@.kind'); rm -f /tmp/daze-router.first
  [ "$first" = expired ] && { old_back; echo "Подписка закончилась. Продлите её и запустите установку ещё раз. Ничего не изменено"; return 1; }
  echo "Будет сделано:"
  echo "  1. Копия настроек роутера в $D/backup"
  echo "  2. Установка программ из репозитория OpenWrt: $(packages "$first_kind")"
  [ "$first_kind" = awg ] && echo "     и AmneziaWG, собранной из официального кода Amnezia"
  echo "  3. Подключение $(kind_name "$first_kind") для всей домашней сети, российские сайты напрямую"
  echo "Интернет пропадёт на несколько секунд. Если что-то не заработает, всё вернётся само"
  ask "Продолжить?" || { old_back; echo "Отменено, ничего не изменено"; return 1; }
  mkdir -p "$D"; backup || { say "Не удалось сделать копию настроек, установка остановлена"; rm -rf "$D"; old_back; return 1; }

  put link "$link"; put mode on; put fails 0; put shift $(($(now) % 600))
  cp "$0" "$SELF.new" && chmod 755 "$SELF.new" && mv "$SELF.new" "$SELF"
  update force; r=$?
  if [ $r != 0 ]; then
    [ $r = 3 ] && say "Подписка закончилась, продлите её и запустите установку ещё раз"
    say "Подключить DazeVPN не удалось"; undo; return 1
  fi
  cron_on
  echo; echo "Готово: DazeVPN работает на роутере. Ключ и правила обновляются сами"
  echo "Другое подключение выберите в карточке профиля. Роутер перестроится сам примерно за минуту"
  echo "Команды: daze-router status, daze-router off, daze-router uninstall"
}
cron_on() {
  (crontab -l 2>/dev/null | grep -vE "daze-router watch|daze-vpn-watchdog"; echo "* * * * * $SELF watch >/dev/null 2>&1") | crontab -
  /etc/init.d/cron enable; /etc/init.d/cron restart
}

undo() {      # вернуть роутер в состояние до DazeVPN
  B=$D/backup
  /etc/init.d/sing-box stop >/dev/null 2>&1; [ -x /etc/init.d/xray ] && /etc/init.d/xray stop >/dev/null 2>&1
  if [ -x /etc/init.d/daze-awg ]; then /etc/init.d/daze-awg stop >/dev/null 2>&1; /etc/init.d/daze-awg disable; rm -f /etc/init.d/daze-awg; fi
  for c in xray sing-box; do
    if [ -f "$B/uci-$c" ]; then cp "$B/uci-$c" "/etc/config/$c"
    else uci -q set xray.enabled.enabled=0; uci -q set sing-box.main.enabled=0; uci -q commit xray; uci -q commit sing-box; [ -x /etc/init.d/$c ] && /etc/init.d/$c disable; fi
    if [ -f "$B/configs/$c.json" ]; then cp "$B/configs/$c.json" "/etc/$c/config.json"; else rm -f "/etc/$c/config.json"; fi
  done
  if [ -s "$B/crontab" ]; then crontab "$B/crontab"; else (crontab -l 2>/dev/null | grep -v "daze-router watch") | crontab -; fi
  [ -s "$D/packages" ] && pkg_del $(cat "$D/packages") >/dev/null 2>&1
  for c in xray sing-box; do [ -x "/etc/init.d/$c" ] && [ -f "$B/configs/$c.json" ] && /etc/init.d/$c start >/dev/null 2>&1; done
  rm -f "$SELF"; rm -rf "$D"
  say "Роутер возвращён к прежним настройкам"
  sleep 3; if old_vpn_stop; then
    uci -q set sing-box.main.enabled=0; uci -q commit sing-box
    say "VPN, который стоял до DazeVPN, не работает. Он выключен, включён обычный интернет"
  fi
}

status() {
  [ -d "$D" ] || { echo "DazeVPN на этом роутере не установлен"; return 1; }
  case "$(get mode)" in on) m="включён" ;; off) m="выключен вами" ;; paused) m="на паузе, работает обычный интернет" ;; *) m="неизвестно" ;; esac
  echo "VPN: $m"
  [ -f "$D/kind" ] && echo "Подключение: $(kind_name "$(kind)")"
  [ "$(get mode)" = on ] && { healthy && echo "Интернет через VPN: есть" || echo "Интернет через VPN: нет"; }
  u=$(get updated); [ -n "$u" ] && echo "Настройка проверена: $((($(now) - u) / 60)) мин назад"
}

case "$1" in
  install) lock || { echo "Уже выполняется другая операция"; exit 1; }; install "$2" ;;
  update) lock || { echo "Уже выполняется другая операция"; exit 1; }; update "$2"; r=$?; [ $r = 2 ] && { echo "Настройка уже свежая"; exit 0; }; exit $r ;;
  watch) watch ;;
  status) status ;;
  on) lock || exit 1; put mode on; put fails 0; services_start; wait_healthy && echo "VPN включён" || { pause "VPN не отвечает"; exit 1; } ;;
  off) lock || exit 1; put mode off; tun_off
    # Обычный интернет возвращается через секунду-две, до этого «работает» не пишем
    for i in 1 2 3 4 5; do net_ok && { echo "VPN выключен, работает обычный интернет"; exit 0; }; sleep 1; done
    echo "VPN выключен, но интернета на роутере нет. Проверьте кабель и подключение провайдера" ;;
  restore|uninstall) lock || exit 1; [ -d "$D/backup" ] || { echo "Копии настроек нет"; exit 1; }
    ask "Удалить DazeVPN и вернуть прежние настройки?" && undo ;;
  *) echo "daze-router install [ссылка] | update | status | on | off | uninstall"; exit 1 ;;
esac
