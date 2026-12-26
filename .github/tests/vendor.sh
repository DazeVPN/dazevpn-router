#!/bin/sh
# «Заводская» прошивка виртуального роутера: свой вход, свои разделы, запись файла, который прошёл проверку
echo "Content-Type: text/html; charset=utf-8"; echo
page() { echo "<title>Example Router One EX1234</title>$1"; }
case "$QUERY_STRING:$HTTP_COOKIE" in
  login:*) read -r P; case "$P" in
      p=stock-password-1*) page "<script>document.cookie='in=1;path=/';location='/cgi-bin/x'</script>" ;;
      *) page "Wrong password" ;; esac ;;
  upload:*in=1*) cat > /tmp/fw.bin
    if [ -s /tmp/fw.bin ] && sysupgrade -T /tmp/fw.bin >/dev/null 2>&1; then
      echo "Upgrading. Do not turn off the power"; echo x >> /tmp/uploads
      (sleep 3; sysupgrade -n /tmp/fw.bin) >/dev/null 2>&1 &
    else echo "Invalid firmware file"; fi ;;
  upgrade:*in=1*) page '<p>Firmware version 1.0.2</p><button onclick="fetch(`?danger`)">Update online</button><p>Firmware file</p><input type=file id=f>
    <button onclick="if(confirm(`Upgrade?`))fetch(`?upload`,{method:`POST`,body:f.files[0]}).then(r=>r.text()).then(t=>document.body.append(t))">Upgrade</button>' ;;
  danger:*) reboot -f ;;
  *:*in=1*) page '<a href="?danger">Reboot</a> <a href="?danger">Factory settings</a> <a href="#" onclick="m.hidden=false">Administration</a><div id=m hidden><a href="?upgrade">Firmware Update</a></div>' ;;
  *) page '<form method=post action="?login" enctype="text/plain"><input type=password name=p><button>Sign in</button></form>' ;;
esac
