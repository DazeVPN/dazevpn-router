// Работает внутри страницы роутера. Моделей и производителей здесь нет: разделы, поля и кнопки ищутся по смыслу надписей.
// op: scan – что на странице, focus – поставить курсор в поле входа, enter – войти, click – нажать найденное, file – поле файла прошивки,
// send – отправить выбранный файл, confirm – подтвердить запись
(op, arg) => {
  const FIRMWARE = /firmware|прошивк|sysupgrade|software (?:update|upgrade)|router (?:update|upgrade)|upgrade|обновлени|flash|固件|升级/i;
  const SECTION = /administrat|advanced|system|settings|maintenance|management|tools|manual|local|настройк|систем|дополнительн|расширенн|администр|управлени|сервис|обслуживан|вручную|локальн|高级|系统/i;
  // Не нажимать никогда: перезагрузка, сброс, выход, установка другой прошивки из интернета, запись вопреки проверке
  const DANGER = /reboot|restart|reset|restor|log ?out|sign ?out|factory|default|erase|delete|remove|disable|force|online|automatic|auto[- ]?(?:update|upgrade)|check (?:for|now)|перезагру|сброс|восстанов|выход|выйти|удал|отключ|заводск|принудит|автоматич|онлайн|проверить|重启|恢复|退出/i;
  const PICK = /manual|local|file|image|flash|вручную|файл|локальн|образ|本地|手动/i;
  const CANCEL = /cancel|close|browse|choose|select|dismiss|^no$|отмен|закры|обзор|выбра|^нет$|取消|浏览|选择/i;
  const SEND = /upload|upgrade|update|flash|install|start|apply|begin|submit|next|обнов|загруз|установ|примен|начать|запис|прошить|отправ|далее|升级|上传|开始|更新/i;
  // Слово целиком: «Start» – подтверждение, «Startup» – раздел меню
  const YES = /^(?:yes|ok|okay|continue|proceed|confirm|accept|agree|upgrade|update|install|start|apply|next|flash|да|ок|продолжить|подтвердить|подтверждаю|согласен|согласиться|обновить|установить|начать|применить|далее|записать|确定|确认|继续|是)(?=$|[\s.,!:…>»])/i;
  const IMAGE = /firmware|прошивк|sysupgrade|upgrade|обновлени|image|固件|升级|\.(?:bin|img|trx|chk|w)\b/i;
  const OTHER = /restor|backup|config|settings file|\.cfg|\.conf|archive|certificat|vpn|theme|language|logo|восстанов|резерв|конфигур|настроек|сертификат|архив|язык/i;
  const KEEP = /keep|preserve|retain|сохран|保留/i;

  const roots = [], walk = d => {
    if (!d || roots.includes(d)) return;
    roots.push(d);
    for (const e of d.querySelectorAll("*")) {
      if (e.shadowRoot) walk(e.shadowRoot);
      if (e.tagName === "IFRAME" || e.tagName === "FRAME") try { walk(e.contentDocument) } catch {}
    }
  };
  walk(document);
  const all = s => roots.flatMap(d => [...d.querySelectorAll(s)]);
  const seen = e => {
    for (let x = e; x;) {
      const w = x.ownerDocument.defaultView;
      if (!w || !x.getClientRects().length || w.getComputedStyle(x).visibility === "hidden") return false;
      x = w === w.top ? null : w.frameElement;
      if (x && x.tagName === "FRAME") return true;
    }
    return true;
  };
  const text = e => ((e.tagName === "INPUT" ? e.value || e.alt || e.title : e.innerText || e.title || e.getAttribute("aria-label")) || "").replace(/\s+/g, " ").trim();
  const isButton = e => /^(?:BUTTON|INPUT)$/.test(e.tagName) || e.getAttribute("role") === "button" || /\bbtn|button/i.test(e.className);
  // Самый глубокий элемент с короткой надписью: нажатие всплывёт до обработчика на любом уровне
  const clickable = () => all("a,button,input[type=button],input[type=submit],input[type=image],[onclick],[role],li,td,span,div,p,b,h3,label")
    .filter(e => { const t = text(e); return t && t.length < 60 && ![...e.children].some(c => text(c) === t) && !e.disabled });
  const around = e => {
    const own = [e.name, e.id, e.accept, e.form && (e.form.getAttribute("action") || "") + " " + e.form.name].join(" ");
    for (let x = e, t = own; x; x = x.parentElement || (x.getRootNode().host || null)) {
      if (x !== e) t = x.innerText || "";
      const good = IMAGE.test(t), bad = OTHER.test(t);
      if (good || bad) return good && !bad ? 2 : good ? 1 : 0;
    }
    return 1;
  };
  const files = () => all("input[type=file]").map(e => ({ e, score: around(e) })).filter(f => f.score).sort((a, b) => b.score - a.score);
  const distance = (a, b) => { let n = 0; for (let x = a; x; x = x.parentElement, n++) if (x.contains(b)) return n; return 99 };
  const passwords = () => all("input").filter(e => (e.type === "password" || /passw|pwd/i.test(e.name + e.id) && e.type === "text") && seen(e) && !e.disabled && !e.readOnly);
  const users = p => all("input").filter(e => /^(?:text|email|)$/.test(e.type) && e !== p && seen(e) && !e.disabled && !e.readOnly && e.ownerDocument === p.ownerDocument && distance(p, e) < 9);
  const unkeep = () => { for (const c of all("input[type=checkbox]")) if (c.checked) { const l = [...(c.labels || [])].map(text).join(" ") || text(c.parentElement) || (c.closest("tr,li,div") || c).innerText || ""; if (l.length < 200 && KEEP.test(l + c.name + c.id)) c.click() } };
  const store = window.__daze ||= { items: [], before: new Set(), old: new Set() };

  if (op === "scan") {
    const p = passwords(), f = files(), items = [];
    store.items = [];
    for (const e of clickable()) {
      const t = text(e), link = e.closest("a"), hit = FIRMWARE.test(t) ? 2 : SECTION.test(t) ? 1 : 0;
      // «Backup / Flash Firmware» – нужный раздел, просто «Backup» – нет
      if (!hit || DANGER.test(t) || hit < 2 && /backup|резерв/i.test(t) || t.length > 45) continue;
      if (!seen(e) && !link) continue;
      const b = e.closest("button,input,[role=button]") || (isButton(e) ? e : null);
      if (b && !link && hit === 2 && !PICK.test(t)) continue; // кнопка «Обновить» без файла поставила бы прошивку производителя из интернета
      store.items.push(e); items.push({ text: t, score: hit });
    }
    return { url: location.href, host: location.hostname, title: document.title, text: roots.map(d => (d.body || d).innerText || "").join("\n").slice(0, 60000),
      passwords: p.length, files: f.length, score: f.length ? f[0].score : 0, items, ready: document.readyState === "complete" };
  }
  if (op === "focus") {
    const p = passwords()[0]; if (!p) return "";
    const u = users(p)[0], e = arg === "user" ? u : p;
    if (!e || arg === "user" && e.value) return "";
    e.focus(); e.select && e.select(); return "ok";
  }
  if (op === "enter") {
    const p = passwords()[0]; if (!p) return "";
    const b = clickable().filter(e => seen(e) && /^(?:log ?in|sign ?in|login|enter|ok|submit|apply|continue|войти|вход|далее|продолжить|ок|登录|确定)/i.test(text(e)) && !DANGER.test(text(e)))
      .sort((a, b) => distance(p, a) - distance(p, b))[0];
    if (!b) return "key";
    b.click(); return "ok";
  }
  if (op === "click") { const e = store.items[arg]; if (!e || !e.isConnected) return ""; (e.closest("a") || e).click(); return "ok" }
  if (op === "file") { const f = files(); return f.length ? f[0].e : null }
  if (op === "remember") { store.done = new Set(); const now = clickable().filter(seen); store.before = new Set(now.map(text)); store.old = new Set(now); return "ok" }
  if (op === "send") {
    unkeep();
    const f = files()[0], at = f && f.e;
    const b = clickable().filter(e => seen(e) && (isButton(e) || e.closest("a,button,[onclick],[role=button]")) && SEND.test(text(e)) && !CANCEL.test(text(e)) && !DANGER.test(text(e)))
      .map(e => ({ e, n: at ? distance(at, e) : store.before.has(text(e)) ? 50 : 0 })).sort((a, b) => a.n - b.n)[0];
    if (!b) return "";
    const now = clickable().filter(seen); store.before = new Set(now.map(text)); store.old = new Set(now); store.pressed = b.e;
    const t = text(b.e); b.e.click(); return t;
  }
  if (op === "confirm") {
    // Каждый вопрос подтверждается один раз: повторное нажатие во время записи отправило бы файл заново
    const box = e => { const b = dialog(e); return b && !/^(?:BODY|HTML)$/.test(b.tagName) ? b : null };
    const dialog = e => e.closest("dialog,[role=dialog],[role=alertdialog],[class*=modal i],[class*=dialog i],[class*=popup i]");
    const key = e => text(e) + "|" + ((box(e) || {}).innerText || "").replace(/[\d\s%]+/g, "").slice(0, 300);
    const done = store.done ||= new Set();
    if (done.size > 3) return "";
    let list = clickable().filter(e => seen(e) && (isButton(e) || e.closest("button,[role=button]") || box(e) && e.closest("a,[onclick]")));
    if (list.some(box)) list = list.filter(box); // открыто окно с вопросом: кнопки под ним не нажимаем
    const b = list.filter(e => YES.test(text(e)) && !CANCEL.test(text(e)) && !DANGER.test(text(e)) && !/image|file|файл|образ/i.test(text(e)))
      .find(e => e !== store.pressed && !done.has(key(e)) && (box(e) || !store.before.has(text(e)) && !store.old.has(e)));
    if (!b) return "";
    unkeep(); const t = text(b); store.before.add(t); done.add(key(b)); store.pressed = b; b.click(); return t;
  }
  return "";
}
