'use strict';

// ---------- Telegram ----------

// Данные запуска Telegram кладёт в адрес страницы после #. Читаем их сами, а не через скрипт Telegram:
// он грузится с telegram.org и может не открыться.
const launch = (() => {
  const p = new URLSearchParams(location.hash.slice(1));
  const KEY = 'tg-launch';
  if (p.get('tgWebAppData')) {
    try { sessionStorage.setItem(KEY, p.toString()); } catch {}
    return p;
  }
  try { return new URLSearchParams(sessionStorage.getItem(KEY) || ''); } catch { return p; }
})();

let initData = launch.get('tgWebAppData') || '';
let tg = null; // window.Telegram.WebApp, когда загрузится

const atLeast = (v) => !!tg && tg.isVersionAtLeast(v);
const buzz = (kind) => { if (atLeast('6.1')) kind ? tg.HapticFeedback.notificationOccurred(kind) : tg.HapticFeedback.selectionChanged(); };

// ---------- оформление: хранится на этом устройстве ----------

const PRESETS = {
  glass: ['Стекло', { glass: 60, blur: 20, glow: 80 }],
  light: ['Лёгкое', { glass: 30, blur: 12, glow: 45 }],
  flat: ['Без эффектов', { glass: 0, blur: 0, glow: 0 }],
};
// На белой надписи поверх этих цветов хватает контраста в обеих темах.
const COLORS = { blue: ['Синий', '#2b67d1'], teal: ['Бирюзовый', '#0b7a77'], green: ['Зелёный', '#1a7a43'], amber: ['Янтарный', '#9c5700'], berry: ['Малиновый', '#b92f66'], graphite: ['Графитовый', '#56606e'] };

// Слабым телефонам (Telegram сообщает класс в User-Agent) и тем, кто просил меньше прозрачности, — без эффектов.
const calmDevice = /Telegram-Android\/[^)]*;\s*LOW\)/i.test(navigator.userAgent) || matchMedia('(prefers-reduced-transparency: reduce)').matches;
const LOOK_DEFAULT = { theme: 'auto', color: 'tg', round: 26, motion: true, ...PRESETS[calmDevice ? 'flat' : 'glass'][1] };
const LOOK_RANGE = { glass: [0, 100], blur: [0, 40], glow: [0, 100], round: [8, 36] };

const look = { ...LOOK_DEFAULT };
try {
  const saved = JSON.parse(localStorage.getItem('look') || '{}');
  for (const [k, [min, max]] of Object.entries(LOOK_RANGE)) if (Number.isFinite(saved[k])) look[k] = Math.min(max, Math.max(min, saved[k]));
  if (['auto', 'light', 'dark'].includes(saved.theme)) look.theme = saved.theme;
  if (saved.color in COLORS) look.color = saved.color;
  if (typeof saved.motion === 'boolean') look.motion = saved.motion;
} catch {}
const saveLook = () => { try { localStorage.setItem('look', JSON.stringify(look)); } catch {} };

let tgTheme = {};

const rgbOf = (hex) => { const m = /^#([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})/i.exec(hex || ''); return m && m.slice(1).map((x) => parseInt(x, 16)); };

// Пятно подсветки: цвет со сдвигом по кругу и заданной светлотой. Светлота зависит от темы, иначе на ярком пятне не прочитать текст.
function spot(hex, deg, light) {
  const [r, g, b] = rgbOf(hex).map((x) => x / 255), max = Math.max(r, g, b), min = Math.min(r, g, b), d = max - min, l = (max + min) / 2;
  let hue = !d ? 0 : max === r ? ((g - b) / d) % 6 : max === g ? (b - r) / d + 2 : (r - g) / d + 4;
  const sat = d ? d / (1 - Math.abs(2 * l - 1)) : 0;
  return `hsl(${Math.round(hue * 60 + deg + 360) % 360} ${Math.round(sat * 100)}% ${light}%)`;
}

function applyLook() {
  const root = document.documentElement, set = (k, v) => (v == null ? root.style.removeProperty(k) : root.style.setProperty(k, v));
  const own = look.theme !== 'auto';
  for (const [k, v] of Object.entries(tgTheme)) set('--tg-' + k.replace(/_/g, '-'), !own && rgbOf(v) ? v : null);

  let dark = matchMedia('(prefers-color-scheme: dark)').matches;
  const bg = rgbOf(tgTheme.bg_color);
  if (bg) dark = bg[0] * 0.299 + bg[1] * 0.587 + bg[2] * 0.114 < 128;
  if (own) dark = look.theme === 'dark';
  root.dataset.theme = dark ? 'dark' : 'light';

  const picked = look.color !== 'tg' && COLORS[look.color][1];
  set('--act', picked || null);
  set('--on-act', picked ? '#ffffff' : null);
  set('--link', picked ? `color-mix(in srgb, ${picked} ${dark ? '42%, white' : '80%, black'})` : null);
  const base = picked || (!own && rgbOf(tgTheme.button_color) ? tgTheme.button_color.slice(0, 7) : '#2b6fd6');
  [0, -52, 38].forEach((deg, i) => set('--g' + (i + 1), spot(base, deg, dark ? 18 : 85)));

  const solid = 100 - look.glass * 0.7; // даже на максимуме карточка немного видна, иначе текст не прочитать
  set('--alpha', solid + '%');
  set('--alpha-bar', Math.max(solid, 100 - look.glass * 0.5) + '%');
  set('--alpha-sheet', Math.max(solid, 100 - look.glass * 0.28) + '%');
  set('--blur', look.blur + 'px');
  set('--glow', (look.glow / 100).toFixed(3));
  set('--r', look.round + 'px');
  root.dataset.blur = look.blur && look.glass ? 'on' : 'off';
  root.toggleAttribute('data-flat', !look.glass);
  root.toggleAttribute('data-still', !look.motion);

  if (atLeast('6.1')) {
    const page = own ? (dark ? '#0c1015' : '#e9edf3') : 'secondary_bg_color';
    const mark = page + (tgTheme.secondary_bg_color || '');
    if (mark !== applyLook.sent) { // ползунки зовут applyLook часто, а Telegram дёргаем только при смене цвета
      applyLook.sent = mark;
      if (!own || atLeast('6.9')) tg.setHeaderColor(page);
      tg.setBackgroundColor(page);
    }
  }
}

function sdkReady() {
  const w = window.Telegram && window.Telegram.WebApp;
  if (tg || !w) return;
  tg = w;
  tg.ready();
  tg.expand();
  if (tg.initData) initData = tg.initData;
  if (Object.keys(tg.themeParams || {}).length) tgTheme = tg.themeParams;
  applyLook();
  tg.onEvent('themeChanged', () => { tgTheme = tg.themeParams; applyLook(); });
  if (atLeast('6.1')) {
    tg.BackButton.onClick(goBack);
    syncBack();
  }
}

function openLink(url) {
  if (!/^https?:\/\//i.test(url || '')) return;
  if (tg && tg.initData) tg.openLink(url); else window.open(url, '_blank', 'noopener');
}

// ---------- мелочи ----------

const $ = (s) => document.querySelector(s);

// h('p.note', {onclick}, 'текст') — весь текст вставляется как текст, не как HTML.
function h(spec, attrs, ...kids) {
  const [tag, ...cls] = spec.split('.');
  const el = document.createElement(tag || 'div');
  if (cls.length) el.className = cls.join(' ');
  if (attrs && (typeof attrs !== 'object' || attrs instanceof Node || Array.isArray(attrs))) { kids.unshift(attrs); attrs = null; }
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v == null || v === false) continue;
    if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else if (k.startsWith('--')) el.style.setProperty(k, v);
    else el.setAttribute(k, v === true ? '' : v);
  }
  el.append(...kids.flat(9).filter((x) => x != null && x !== false && x !== ''));
  return el;
}

const ICONS = {
  today: 'M12 7v5l3 2M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18',
  week: 'M4 6h16v14H4zM4 10h16M8 3v4M16 3v4',
  due: 'M5 21V4M5 5h12l-2 4 2 4H5',
  exam: 'M2 9l10-5 10 5-10 5zM6 11v5c3 3 9 3 12 0v-5',
  more: 'M4 7h16M4 12h16M4 17h16',
  look: 'M4 7h9M17 7h3M4 17h3M11 17h9M15 9.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5M9 19.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5',
  check: 'M5 12.5l4.5 4.5L19 7.5',
  left: 'M15 5l-7 7 7 7',
  right: 'M9 5l7 7-7 7',
};
function icon(name, size = 22) {
  const NS = 'http://www.w3.org/2000/svg';
  const svg = document.createElementNS(NS, 'svg');
  for (const [k, v] of Object.entries({ viewBox: '0 0 24 24', width: size, height: size, fill: 'none', stroke: 'currentColor', 'stroke-width': 1.9, 'stroke-linecap': 'round', 'stroke-linejoin': 'round', 'aria-hidden': 'true' })) svg.setAttribute(k, v);
  const path = document.createElementNS(NS, 'path');
  path.setAttribute('d', ICONS[name]);
  svg.append(path);
  return svg;
}

// Разметка сообщений бота: только безопасные теги, ссылки — только http(s).
function rich(html) {
  const out = h('div.rich');
  const copy = (from, to) => {
    for (const n of from.childNodes) {
      if (n.nodeType === Node.TEXT_NODE) { to.append(n.data); continue; }
      if (n.nodeType !== Node.ELEMENT_NODE) continue;
      const tag = n.tagName.toLowerCase();
      let el = to;
      if (['b', 'i', 's', 'u', 'code'].includes(tag)) to.append(el = h(tag));
      else if (tag === 'a' && /^https?:\/\//i.test(n.getAttribute('href') || '')) to.append(el = extLink(n.getAttribute('href')));
      copy(n, el);
    }
  };
  copy(new DOMParser().parseFromString(html, 'text/html').body, out);
  return out;
}
const extLink = (url, ...kids) => h('a', { href: url, rel: 'noopener', target: '_blank', onclick: (e) => { e.preventDefault(); openLink(url); } }, ...kids);
const maybeLink = (url, text) => (/^https?:\/\//i.test(url || '') ? extLink(url, text) : text);

const plural = (n, one, few, many) => {
  const a = n % 10, b = n % 100;
  return a === 1 && b !== 11 ? one : a >= 2 && a <= 4 && (b < 12 || b > 14) ? few : many;
};
const count = (n, ...w) => n + ' ' + plural(n, ...w);
const nb = (s) => s.replace(/ /g, '\u00a0');
const cap = (s) => s.charAt(0).toUpperCase() + s.slice(1);

let toastTimer;
function toast(text, kind) {
  const t = $('#toast');
  t.textContent = text;
  // Сообщение должно быть видно и поверх открытой шторки.
  ($('#sheet').open ? $('#sheet') : document.body).append(t);
  t.classList.add('show');
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => t.classList.remove('show'), 3800);
  if (kind) buzz(kind);
}

// ---------- даты: день — строка 20261225, время — по часам МИРЭА, а не телефона ----------

const WD = ['вс', 'пн', 'вт', 'ср', 'чт', 'пт', 'сб'];
const WDF = ['воскресенье', 'понедельник', 'вторник', 'среда', 'четверг', 'пятница', 'суббота'];
const MON = ['января', 'февраля', 'марта', 'апреля', 'мая', 'июня', 'июля', 'августа', 'сентября', 'октября', 'ноября', 'декабря'];

const toDate = (k) => new Date(Date.UTC(+k.slice(0, 4), +k.slice(4, 6) - 1, +k.slice(6, 8)));
const toKey = (d) => d.toISOString().slice(0, 10).replace(/-/g, '');
const addDays = (k, n) => { const d = toDate(k); d.setUTCDate(d.getUTCDate() + n); return toKey(d); };
const dayDiff = (a, b) => Math.round((toDate(b) - toDate(a)) / 864e5);
const wday = (k) => toDate(k).getUTCDay();
const monday = (k) => addDays(k, -((wday(k) + 6) % 7));
const dm = (k) => +k.slice(6, 8) + ' ' + MON[+k.slice(4, 6) - 1];
const iso = (k) => k.slice(0, 4) + '-' + k.slice(4, 6) + '-' + k.slice(6, 8);
const dayName = (k) => WDF[wday(k)] + ', ' + dm(k);

const S = {
  data: null, skew: 0, loadedAt: 0,
  tab: 'today', sub: null,
  days: new Map(), schedLoaded: true,
  day: null, mode: 'day',
  filter: 'all',
  pages: {}, // ответы разделов «Ещё»
};

const now = () => Math.floor(Date.now() / 1000) + S.skew;
const parts = (unix) => {
  const o = {};
  const f = new Intl.DateTimeFormat('en-GB', { timeZone: S.data.tz, year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
  for (const p of f.formatToParts(unix * 1000)) o[p.type] = p.value;
  return o;
};
const keyOf = (unix) => { const p = parts(unix); return p.year + p.month + p.day; };
const clockOf = (unix) => { const p = parts(unix); return p.hour + ':' + p.minute; };
const today = () => keyOf(now());
const stamp = (unix) => {
  const k = keyOf(unix), n = dayDiff(k, today());
  return (n === 0 ? 'сегодня' : n === 1 ? 'вчера' : dm(k)) + ' в ' + clockOf(unix);
};
const rel = (k) => {
  const n = dayDiff(today(), k);
  return n === 0 ? 'сегодня' : n === 1 ? 'завтра' : n === 2 ? 'послезавтра' : n > 0 ? 'через ' + count(n, 'день', 'дня', 'дней') : count(-n, 'день', 'дня', 'дней') + ' назад';
};
function left(sec) {
  const m = Math.max(0, Math.floor(sec / 60)), d = Math.floor(m / 1440), hh = Math.floor(m / 60) % 24, mm = m % 60;
  if (d) return d + ' дн.' + (hh ? ' ' + hh + ' ч' : '');
  if (hh) return hh + ' ч' + (mm ? ' ' + mm + ' мин' : '');
  return mm + ' мин';
}
const leftBig = (sec) => {
  const m = Math.max(0, Math.floor(sec / 60));
  if (m >= 1440) { const d = Math.floor(m / 1440); return [d, plural(d, 'день', 'дня', 'дней')]; }
  if (m >= 60) { const x = Math.floor(m / 60); return [x, plural(x, 'час', 'часа', 'часов')]; }
  return [m, plural(m, 'минута', 'минуты', 'минут')];
};

// ---------- запросы ----------

async function api(path, body) {
  let r;
  try {
    r = await fetch('api/' + path, {
      method: body ? 'POST' : 'GET',
      headers: Object.assign({ Authorization: 'tma ' + initData }, body ? { 'Content-Type': 'application/json' } : {}),
      body: body ? JSON.stringify(body) : undefined,
    });
  } catch { throw new Error('Нет связи с ботом. Проверь интернет и попробуй ещё раз.'); }
  let j = null;
  try { j = await r.json(); } catch {}
  if (!r.ok || !j) throw new Error((j && j.error) || 'Бот сейчас недоступен. Попробуй чуть позже.');
  return j;
}

async function loadState() {
  const d = await api('state');
  S.data = d;
  S.skew = d.now - Math.floor(Date.now() / 1000);
  S.loadedAt = Date.now();
}

async function needDays(from, n) {
  for (let i = 0; i < n; i++) {
    if (S.days.has(addDays(from, i))) continue;
    const r = await api('schedule?from=' + from + '&days=' + n);
    S.schedLoaded = r.loaded;
    for (const d of r.days) S.days.set(d.day, d);
    return;
  }
}
const hasDays = (from, n) => Array.from({ length: n }, (_, i) => S.days.has(addDays(from, i))).every(Boolean);

async function refresh() {
  await loadState();
  S.days.clear();
  S.pages = {};
  await render();
}

// ---------- общие куски ----------

const futureDeadlines = () => S.data.deadlines.filter((d) => d.time > now());
const urgency = (d) => { const s = d.time - now(); return s <= 86400 ? 'u-hot' : s <= 3 * 86400 ? 'u-warm' : 'u-calm'; };

function fuse(d) {
  const s = d.time - now();
  return h('div.fuse', { 'aria-hidden': 'true' }, S.data.reminders.map((r) => h('i' + (s <= r.sec ? '.gone' : ''))));
}

function deadlineRow(d, withDay) {
  const [n, unit] = leftBig(d.time - now());
  return h('button.dl.' + urgency(d), { onclick: () => deadlineSheet(d) },
    h('span.left', h('b.num', String(n)), h('small', unit)),
    h('span', h('h3', d.name),
      d.course && h('p', d.course),
      h('p', withDay ? WD[wday(d.day)] + ', ' + dm(d.day) + ' в ' : 'До ', h('span.num', d.clock), d.kind === 'close' && ', тест закрывается', d.n && ', свой дедлайн'),
      fuse(d)));
}

const lessonMeta = (l) => [l.location, l.teacher].filter(Boolean).join(' · ');
const kindOf = (b) => 'k-' + b.lessons[0].type;

function dayTimeline(day) {
  const live = day.day === today(), t = now(), out = [];
  day.blocks.forEach((b, i) => {
    const prev = day.blocks[i - 1];
    if (prev && b.start - prev.end >= 3600) out.push(h('div.hole', h('span'), h('span'), h('span', 'Окно ' + left(b.start - prev.end))));
    const on = live && t >= b.start && t < b.end;
    out.push(h('div.pair.' + kindOf(b) + (on ? '.on' : live && t >= b.end ? '.past' : ''),
      h('div.t.num', b.from, h('small', b.to)), h('div.rail'),
      h('div.b', b.lessons.map((l) => h('div.l.k-' + l.type,
        h('div.kind', cap(l.typeName || 'занятие'), h('span', b.pairs && ' · ' + nb(b.pairs), on && ' · идёт\u00a0сейчас')),
        h('h3', l.title), l.location && h('p', l.location), l.teacher && h('p', l.teacher))))));
  });
  return h('div.day', out);
}

const pairsTotal = (day) => day.blocks.reduce((n, b) => n + b.count, 0);
const empty = (title, text) => h('div.empty', h('b', title), text);

function sdoWarning() {
  const d = S.data;
  if (!d.sdoDead) return null;
  return h('div.warn', 'Нет доступа к СДО, список может быть неполным.', d.checkedAt ? ' Обновлён ' + stamp(d.checkedAt) + '. ' : ' ',
    d.user.admin ? h('button', { onclick: () => openSub('access') }, 'Обновить доступ') : 'Владельцу бота нужно обновить доступ.');
}

// ---------- экран «Сегодня» ----------

async function viewToday() {
  const k = today();
  await needDays(k, 8);
  const day = S.days.get(k), dls = futureDeadlines();
  return [
    h('header.head', h('div', h('h1', cap(dayName(k))), h('p', [day.week, S.data.group].filter(Boolean).join(' · '))),
      h('button.round', { 'aria-label': 'Оформление', onclick: () => openSub('look') }, icon('look'))),
    nowCard(k, day),
    sdoWarning() && h('section', sdoWarning()),
    day.blocks.length > 0 && h('section',
      h('div.bar', h('h2', 'Пары'), h('span.note', count(pairsTotal(day), 'пара', 'пары', 'пар'))), dayTimeline(day)),
    h('section',
      h('div.bar', h('h2', 'Ближайшие дедлайны'), dls.length > 3 && h('button', { onclick: () => go('due') }, 'Все ' + dls.length)),
      dls.length ? h('div.list', dls.slice(0, 3).map((d) => deadlineRow(d, true))) : h('div.panel.note', 'Ничего не горит: дедлайнов впереди нет.')),
    sessionLine(),
  ];
}

function nowCard(k, day) {
  const t = now();
  if (!S.schedLoaded) return h('div.now', h('p.what', 'Расписание ещё не загружено'), h('p.where', 'Бот скачает его при ближайшей проверке.'));
  const card = (b, label, big, prog) => h('div.now.' + kindOf(b), h('p.k', label), h('p.big.num', big),
    b.lessons.map((l) => [h('p.what', l.title), h('p.where', [cap(l.typeName), l.location].filter(Boolean).join(' · '))]),
    prog != null && h('div.prog', { '--p': prog.toFixed(3) }, h('i')));
  const cur = day.blocks.find((b) => t >= b.start && t < b.end);
  if (cur) return card(cur, 'До конца ' + (cur.count > 1 ? 'пар' : 'пары'), left(cur.end - t + 59), (t - cur.start) / (cur.end - cur.start));
  const next = day.blocks.find((b) => b.start > t);
  if (next) return card(next, day.blocks[0] === next ? 'До первой пары' : 'До следующей пары', left(next.start - t + 59));
  for (let i = 1; i < 8; i++) {
    const d = S.days.get(addDays(k, i));
    if (d && d.blocks.length) {
      return h('div.now', h('p.k', day.blocks.length ? 'Пары на сегодня закончились' : 'Сегодня пар нет'),
        h('p.big', i === 1 ? ['Завтра с ', h('span.num', d.blocks[0].from)] : [cap(WDF[wday(d.day)])]),
        h('p.where', (i === 1 ? '' : dm(d.day) + ' с ' + d.blocks[0].from + ' · ') + count(pairsTotal(d), 'пара', 'пары', 'пар') + ', первая: ' + d.blocks[0].lessons[0].title));
    }
  }
  return h('div.now', h('p.k', day.blocks.length ? 'Пары на сегодня закончились' : 'Сегодня пар нет'), h('p.big', 'Свободно'), h('p.where', 'В ближайшую неделю пар нет.'));
}

function sessionLine() {
  const s = S.data.session, ex = S.data.exams.find((e) => e.typeName !== 'консультация') || S.data.exams[0];
  if (!s && !ex) return null;
  return h('section', h('div.bar', h('h2', 'Сессия'), h('button', { onclick: () => go('exam') }, 'Подробнее')),
    h('div.panel',
      s && h('p', s.running ? 'Идёт, осталось ' : 'Начнётся через ', h('b', count(s.days, 'день', 'дня', 'дней'))),
      ex && h('p.note', cap(ex.typeName) + ' ' + rel(ex.day) + ': ' + ex.title)));
}

// ---------- экран «Расписание» ----------

async function viewWeek() {
  S.day ||= today();
  const mon = monday(S.day), sun = addDays(mon, 6), k = today();
  await needDays(mon, 7);
  for (const n of [-7, 7]) needDays(addDays(mon, n), 7).catch(() => {}); // соседние недели — заранее, чтобы свайп не ждал
  const days = weekDays(mon);
  const due = new Set(futureDeadlines().map((d) => d.day));
  const range = mon.slice(0, 6) === sun.slice(0, 6) ? +mon.slice(6) + '–' + dm(sun) : dm(mon) + ' – ' + dm(sun);
  return [
    h('div.weeknav',
      h('button.round', { 'aria-label': 'Предыдущая неделя', onclick: () => turnTo(addDays(S.day, -7)) }, icon('left')),
      h('div', h('h1', range), h('p', days[0].week || S.data.group)),
      h('button.round', { 'aria-label': 'Следующая неделя', onclick: () => turnTo(addDays(S.day, 7)) }, icon('right'))),
    h('div.strip', S.mode === 'day' && h('span.ind', { '--i': days.findIndex((d) => d.day === S.day) }), days.map((d) => h('button' + (d.day === k ? '.today' : '') + (due.has(d.day) ? '.due' : '') + (d.day === S.day && S.mode === 'day' ? '.lit' : ''), {
      'aria-pressed': String(d.day === S.day && S.mode === 'day'), onclick: () => turnTo(d.day, 'day'),
      'aria-label': dayName(d.day) + ', ' + count(pairsTotal(d), 'пара', 'пары', 'пар') + (due.has(d.day) ? ', есть дедлайн' : ''),
    }, h('small', WD[wday(d.day)]), h('b.num', String(+d.day.slice(6))), h('span.dots', d.blocks.slice(0, 5).map((b) => h('i.' + kindOf(b))))))),
    h('div.seg', [['day', 'День'], ['week', 'Вся неделя']].map(([m, t]) => h('button', { 'aria-pressed': String(S.mode === m), onclick: () => turnTo(S.day, m) }, t))),
    !S.schedLoaded ? empty('Расписание ещё не загружено', 'Бот скачает его при ближайшей проверке.')
      : h('div', { id: 'pager' }, paneFor(S.day)),
  ];
}

const weekDays = (mon) => Array.from({ length: 7 }, (_, i) => S.days.get(addDays(mon, i)));

// Содержимое под полоской дней: выбранный день или вся его неделя.
function paneFor(day) {
  const mon = monday(day), ready = S.mode === 'week' ? hasDays(mon, 7) : S.days.has(day);
  return h('div.pane', !ready ? h('p.boot', 'Загружаю…') : S.mode === 'week' ? weekList(weekDays(mon)) : dayBlock(S.days.get(day)));
}

function dayBlock(d) {
  const dls = futureDeadlines().filter((x) => x.day === d.day);
  return [
    h('div.bar', h('h2', cap(dayName(d.day))), d.day !== today() ? h('button', { onclick: () => turnTo(today()) }, 'К сегодня') : h('span.note', 'сегодня')),
    d.blocks.length ? dayTimeline(d) : h('div.panel.empty', h('b', 'Пар нет'), 'Можно отдыхать или закрывать дедлайны.'),
    dls.length > 0 && h('section', h('h2.title.bar', 'Сдать в этот день'), h('div.list', dls.map((x) => deadlineRow(x)))),
  ];
}

function weekList(days) {
  const total = days.reduce((n, d) => n + pairsTotal(d), 0);
  if (!total) return empty('На этой неделе пар нет', '');
  return [h('div.list', days.filter((d) => d.blocks.length || ![0, 6].includes(wday(d.day))).map((d) => h('button.wk', { onclick: () => turnTo(d.day, 'day') },
    h('div.d', cap(WDF[wday(d.day)]), h('span', dm(d.day) + (d.day === today() ? ', сегодня' : ''))),
    d.blocks.length ? d.blocks.map((b) => b.lessons.map((l) => h('div.r.k-' + l.type, h('span.num', b.from), h('i'),
      h('span', l.type === 'control' && h('span.control', cap(l.typeName) + ': '), l.title, b.count > 1 && h('span.note', ', ' + nb(b.pairs))), h('em', l.location || '')))) : h('div.note', 'Пар нет')))),
  h('p.empty', 'Всего ' + count(total, 'пара', 'пары', 'пар'))];
}

// ---------- экран «Дедлайны» ----------

function viewDue() {
  const all = futureDeadlines();
  const courses = [...new Set(all.filter((d) => !d.n).map((d) => d.course))].sort((a, b) => a.localeCompare(b, 'ru'));
  const chips = [['all', 'Все'], ...(all.some((d) => d.n) ? [['own', 'Свои']] : []), ...(courses.length > 1 ? courses.map((c) => ['c:' + c, c]) : [])];
  if (!chips.some(([k]) => k === S.filter)) S.filter = 'all';
  const list = all.filter((d) => S.filter === 'all' || (S.filter === 'own' ? d.n : 'c:' + d.course === S.filter));
  const groups = new Map();
  for (const d of list) groups.set(d.day, [...(groups.get(d.day) || []), d]);
  return [
    h('header.head', h('div', h('h1', 'Дедлайны'), h('p', all.length ? 'Впереди ' + all.length : 'Впереди пусто')),
      S.data.user.editor && h('button.add', { onclick: addSheet }, 'Добавить свой')),
    sdoWarning(),
    chips.length > 1 && h('div.chips', chips.map(([k, t]) => h('button.chip', { 'aria-pressed': String(S.filter === k), onclick: () => { buzz(); S.filter = k; render(); } }, t))),
    list.length ? [...groups].map(([k, ds]) => h('div.group', h('h2', cap(dayName(k)), h('span', rel(k))), h('div.list', ds.map((d) => deadlineRow(d)))))
      : empty('Ближайших дедлайнов нет', 'Новое задание появится здесь, как только бот увидит его в СДО.'),
  ];
}

function deadlineSheet(d) {
  const s = d.time - now();
  const items = S.data.reminders.map((r) => {
    const at = d.time - r.sec, gone = s <= r.sec;
    return h('li' + (gone ? '.gone' : ''), h('span', 'За ' + { '7d': '7 дней', '3d': '3 дня', '1d': 'день', '3h': '3 часа', '1h': 'час' }[r.key]), h('span.num', gone ? 'прошло' : dm(keyOf(at)) + ', ' + clockOf(at)));
  });
  openSheet(
    h('h2', { id: 'sheet-title' }, d.name),
    h('p.sub', [d.course, d.kindText, d.addedBy && 'добавил(а) ' + d.addedBy].filter(Boolean).join(' · ')),
    h('div.now.' + urgency(d), h('p.k', cap(dayName(d.day)) + ', ' + d.clock), h('p.big.num', s > 0 ? left(s) : 'Срок прошёл'), fuse(d)),
    h('ul.fuse-key', { 'aria-label': 'Напоминания в чате группы' }, items),
    h('p.note', 'По этим отметкам бот напоминает в чате группы.', S.data.quiet && ' Ночью (' + S.data.quiet + ') — только за 3 часа и за час.'),
    d.url && h('button.btn', { onclick: () => openLink(d.url) }, 'Открыть в СДО'),
    d.n && S.data.user.editor && h('button.btn.danger', { onclick: () => confirmDelete(d) }, 'Удалить дедлайн'));
}

function confirmDelete(d) {
  openSheet(h('h2', { id: 'sheet-title' }, 'Удалить дедлайн?'), h('p.sub', '«' + d.name + '». Бот напишет об отмене в чат группы.'),
    h('p.err', { role: 'alert' }),
    h('button.btn', { onclick: (e) => act(e.currentTarget, async () => {
      await api('deadlines/' + d.n + '/delete', {});
      closeSheet(); toast('Дедлайн удалён', 'success'); await refresh();
    }) }, 'Удалить'),
    h('button.btn.plain', { onclick: closeSheet }, 'Оставить'));
}

function addSheet() {
  const k = today();
  const date = h('input', { type: 'date', name: 'date', required: true, min: iso(k), value: iso(addDays(k, 1)) });
  const names = new Set(S.data.deadlines.filter((d) => !d.n).map((d) => d.course));
  for (const d of S.days.values()) for (const b of d.blocks) for (const l of b.lessons) names.add(l.title);
  const quick = [['Завтра', 1], ['Через 3 дня', 3], ['Через неделю', 7]];
  openSheet(h('form', { onsubmit: (e) => {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    act(e.currentTarget.querySelector('.btn'), async () => {
      const d = await api('deadlines', Object.fromEntries(f));
      closeSheet(); toast('Добавлено: ' + dm(d.day) + ', ' + d.clock, 'success'); await refresh();
    });
  } },
  h('h2', { id: 'sheet-title' }, 'Свой дедлайн'), h('p.sub', 'Для того, чего нет в СДО. Его увидит вся группа.'),
  h('label.field', h('span', 'Что сделать'), h('input', { name: 'name', required: true, maxlength: 200, placeholder: 'Реферат по оптике', autocomplete: 'off' })),
  h('label.field', h('span', 'Предмет, если нужен'), h('input', { name: 'course', maxlength: 40, list: 'courses', placeholder: 'Физика', autocomplete: 'off' })),
  h('datalist', { id: 'courses' }, [...names].filter((n) => n.length <= 40).sort().map((n) => h('option', { value: n }))),
  h('div.two', h('label.field', h('span', 'Дата'), date), h('label.field', h('span', 'Время'), h('input', { type: 'time', name: 'clock', required: true, value: '23:59' }))),
  h('div.quick', quick.map(([t, n]) => h('button', { type: 'button', onclick: () => { date.value = iso(addDays(k, n)); buzz(); } }, t))),
  h('p.err', { role: 'alert' }), h('button.btn', { type: 'submit' }, 'Добавить')));
}

// ---------- экран «Сессия» ----------

function viewExam() {
  const s = S.data.session, groups = new Map();
  for (const e of S.data.exams) groups.set(e.day, [...(groups.get(e.day) || []), e]);
  return [
    s ? h('div.count', h('b.num', String(s.days)), h('p', plural(s.days, 'день', 'дня', 'дней') + (s.running ? ' до конца сессии' : ' до сессии')), h('small', dm(s.from) + ' – ' + dm(s.to)))
      : h('header.head', h('h1', 'Зачёты и экзамены')),
    groups.size ? [...groups].map(([k, es]) => h('div.group', h('h2', cap(dayName(k)), h('span', rel(k))), h('div.list', es.map((e) =>
      h('div.exam' + (e.typeName === 'консультация' ? '.consult' : ''), h('div.kind', cap(e.typeName) + ' в ', h('span.num', e.clock)), h('h3', e.title), lessonMeta(e) && h('p', lessonMeta(e)))))))
      : empty('Зачётов и экзаменов пока нет', 'Они появятся, когда их поставят в расписание.'),
  ];
}

// ---------- экран «Ещё» ----------

const PAGES = {
  look: ['Оформление', 'Стекло, цвета, скругления', pageLook],
  feed: ['Лента событий', 'Что бот писал в последнее время', pageFeed],
  own: ['Свои дедлайны', 'Чего нет в СДО', pageOwn],
  about: ['О боте', 'Напоминания и команды', pageAbout],
  grades: ['Оценки', 'Из отчёта по каждому курсу', pageGrades],
  courses: ['Курсы СДО', 'Задания, файлы и тесты', pageCourses],
  bell: ['Уведомления СДО', 'То, что в колокольчике', pageBell],
  report: ['Отчёт за неделю', 'Счётчики с прошлого отчёта', pageReport],
  status: ['Состояние бота', 'Проверки, ошибки, копии', pageStatus],
  access: ['Доступ к СДО', 'Cookie и автоперезаход', pageAccess],
};

const pageRow = (id) => h('button.row', { onclick: () => openSub(id) }, h('span', PAGES[id][0], h('small', PAGES[id][1])), icon('right', 18));

function viewMore() {
  if (S.sub) return subPage();
  const u = S.data.user;
  return [
    h('header.head', h('h1', 'Ещё')),
    h('div.list', ['look', 'feed', 'own', 'about'].map(pageRow)),
    u.admin && h('section', h('h2.title.bar', 'Для владельца'), h('div.list', ['grades', 'courses', 'bell', 'report', 'status', 'access'].map(pageRow))),
    u.admin && h('section', h('h2.title.bar', 'Действия'), h('div.list',
      actionRow('Проверить всё сейчас', 'СДО, расписание, оценки', 'check'),
      actionRow('Закрепить список в группе', 'Отправит новое сообщение и закрепит его', 'pin'))),
    h('section', h('div.list', h('button.row', { onclick: () => copy(String(u.id)) }, h('span', 'Твой Telegram ID', h('small', 'Нажми, чтобы скопировать')), h('span.v.num', String(u.id))))),
  ];
}

const actionRow = (title, text, path) => h('button.row', { onclick: (e) => {
  const b = e.currentTarget;
  if (b.disabled) return;
  b.disabled = true;
  api(path, {}).then((r) => toast(rich(r.html).textContent, 'success'), (err) => toast(err.message, 'error')).finally(() => { b.disabled = false; S.pages = {}; });
} }, h('span', title, h('small', text)));

async function copy(text) {
  try { await navigator.clipboard.writeText(text); toast('Скопировано', 'success'); } catch { toast(text); }
}

async function subPage() {
  const [title, , build] = PAGES[S.sub];
  return [h('button.back', { onclick: goBack }, icon('left', 18), 'Ещё'), h('header.head', h('h1', title)), await build()];
}

// page берёт ответ раздела из памяти или загружает его.
async function page(path) { return (S.pages[path] ||= await api(path)); }
const checkedNote = (t) => h('p.note.bar', t ? 'Проверено ' + stamp(t) : 'Бот ещё не проверял');

async function pageFeed() {
  const { items } = await page('feed');
  if (!items.length) return empty('Пока пусто', 'Здесь появятся новые задания, переносы и изменения расписания.');
  return h('div.list', items.map((i) => h('article.post', h('time', stamp(i.at) + (S.data.user.admin ? (i.admin ? ' · тебе в личку' : ' · в группу') : '')), rich(i.html))));
}

function pageOwn() {
  const own = futureDeadlines().filter((d) => d.n);
  return [own.length ? h('div.list', own.map((d) => deadlineRow(d, true))) : empty('Своих дедлайнов нет', S.data.user.editor ? 'Добавь то, что задали на паре, но не выложили в СДО.' : 'Их добавляют владелец бота и редакторы.'),
    S.data.user.editor && h('section', h('button.btn', { onclick: addSheet }, 'Добавить свой'))];
}

function pageAbout() {
  const q = S.data.quiet;
  return [h('div.panel.rich', 'Бот следит за СДО и расписанием группы ' + (S.data.group || '') + ' и пишет в общий чат о новых заданиях, переносах сроков и изменениях пар на сегодня и завтра.\n\nО каждом дедлайне он напоминает пять раз: за 7 дней, 3 дня, день, 3 часа и час. Полоска под дедлайном показывает, какие из этих отметок уже прошли.'
    + (q ? '\n\nС ' + q.replace('–', ' до ') + ' бот молчит. Исключение — напоминания за 3 часа и за час.' : '')),
  h('section', h('h2.title.bar', 'Команды в чате'), h('div.list', [['/deadlines', 'дедлайны'], ['/today, /tomorrow', 'пары на день'], ['/week, /nextweek', 'пары на неделю'], ['/exams', 'зачёты и экзамены'], ['/add, /manual', 'свои дедлайны'], ['/chatid, /myid', 'номера для настройки']]
    .map(([a, b]) => h('div.row', h('span', a), h('span.v', b)))))];
}

const toNum = (s) => parseFloat(String(s || '').replace(/\s/g, '').replace(',', '.'));

async function pageGrades() {
  const { courses, checkedAt } = await page('grades');
  if (!courses.length) return empty('Оценок пока нет', 'Бот соберёт их после проверки курсов. Для этого нужен доступ к СДО.');
  return [checkedNote(checkedAt), courses.map((c) => {
    const done = c.items.filter((i) => i.grade && !i.total).length, all = c.items.filter((i) => !i.total).length;
    return h('div.group', h('h2', maybeLink(c.url, c.name), h('span.num', done + ' из ' + all)), h('div.list', c.items.map((i) => {
      const p = toNum(i.grade) / toNum(i.max);
      return h('div.gr' + (i.total ? '.total' : ''), h('span', maybeLink(i.url, i.name)),
        i.grade ? h('span.num', h('b', i.grade), i.max && h('small', ' из ' + i.max)) : h('span.none', 'нет оценки'),
        i.grade && p >= 0 && p <= 1 && h('div.prog', { '--p': p.toFixed(3) }, h('i')));
    })));
  })];
}

async function pageCourses() {
  const { courses, checkedAt } = await page('courses');
  if (!courses.length) return empty('Курсов пока нет', 'Бот увидит их при ближайшей проверке. Для этого нужен доступ к СДО.');
  return [checkedNote(checkedAt), h('div.list', courses.map((c) => h('details',
    h('summary.row', h('span', c.name, h('small', count(c.count, 'элемент', 'элемента', 'элементов'))), icon('right', 18)),
    h('div.inner', h('p', maybeLink(c.url, 'Открыть курс в СДО')), c.sections.map((s) => [s.name && h('h3', s.name), h('ul', s.items.map((i) => h('li', maybeLink(i.url, i.name), h('small', ' · ' + i.type))))])))))];
}

async function pageBell() {
  const { items } = await page('notifications');
  if (!items.length) return empty('Уведомлений нет', 'В колокольчике СДО пусто.');
  const show = S.bellAll ? items : items.filter((i) => !i.reminder);
  return [h('div.seg', [[false, 'Важные'], [true, 'Все']].map(([v, t]) => h('button', { 'aria-pressed': String(!!S.bellAll === v), onclick: () => { S.bellAll = v; render(); } }, t))),
    show.length ? h('div.list', show.map((i) => h('article.post', h('time', stamp(i.at)), h('b', i.subject), i.text && h('p.note', i.text), /^https?:/.test(i.url) && h('p', extLink(i.url, 'Открыть в СДО')))))
      : empty('Важных уведомлений нет', 'Есть только напоминания СДО о сроках: они во вкладке «Все».')];
}

async function pageReport() { return h('div.panel', rich((await page('report')).html)); }

async function pageStatus() {
  const { groups } = await page('status');
  return [groups.map((g) => h('div.group', h('h2', g.title), h('div.list', g.rows.map((r) => h('div.row' + (r.value.length > 34 ? '.stack' : ''), h('span', r.label), h('span.v.num' + (r.tone ? '.' + r.tone : ''), r.value)))))),
    h('section', h('button.btn.plain', { onclick: () => { S.pages = {}; render(); } }, 'Обновить'))];
}

function pageAccess() {
  const form = (path, label, button) => h('form', { onsubmit: (e) => {
    e.preventDefault();
    const f = e.currentTarget, input = f.elements.value;
    act(f.querySelector('.btn'), async () => {
      const value = input.value;
      input.value = ''; // cookie не должна оставаться на экране
      const r = await api(path, { value });
      toast(rich(r.html).textContent, 'success');
      await loadState(); S.pages = {};
    });
  } }, h('label.field', h('span', label), h('input', { type: 'password', name: 'value', required: true, autocomplete: 'off', autocapitalize: 'off', spellcheck: 'false' })), h('p.err', { role: 'alert' }), h('button.btn', { type: 'submit' }, button));
  const li = (...x) => h('li', ...x), code = (t) => h('code', t);
  return [
    h('p.note.bar', S.data.sdoDead ? 'Сейчас доступа к СДО нет.' : 'Сейчас доступ к СДО есть.'),
    h('div.panel', h('h2.title', 'Автоперезаход через SSO'), h('p.note', 'Бот сам зайдёт в СДО, когда сессия истечёт. Делать это нужно на компьютере.'),
      h('ol.steps', li('Открой окно инкогнито и войди в СДО. На странице входа отметь «Запомнить меня».'), li('В этой же вкладке открой ', code('sso.mirea.ru/realms/mirea/account'), '. Ошибка на странице — это нормально.'),
        li('F12 → Application → Cookies → sso.mirea.ru. Скопируй значение ', code('KEYCLOAK_IDENTITY'), '.'), li('Вставь его ниже и закрой окно, не нажимая «Выход».')),
      h('p.warn', 'Эта cookie открывает все сервисы МИРЭА под твоим именем. Никому её не показывай.'),
      form('sso', 'Значение KEYCLOAK_IDENTITY', 'Подключить')),
    h('section', h('div.panel', h('h2.title', 'Сессия СДО вручную'), h('p.note', 'Если автоперезаход не подключён.'),
      h('ol.steps', li('Войди в СДО в браузере на компьютере.'), li('F12 → Console, выполни ', code('document.cookie.match(/MoodleSession=([^;]+)/)[1]')), li('Вставь результат ниже. Не нажимай «Выход» в СДО.')),
      form('cookie', 'Значение MoodleSession', 'Обновить сессию')))];
}

function pageLook() {
  const changed = () => { applyLook(); saveLook(); };
  const again = () => { changed(); buzz(); render(); };
  const slider = (key, title, hint, text) => {
    const [min, max] = LOOK_RANGE[key], out = h('output.num', text(look[key]));
    const show = (el) => { el.style.setProperty('--v', ((el.value - min) / (max - min)) * 100 + '%'); el.setAttribute('aria-valuetext', text(+el.value)); };
    const input = h('input', { type: 'range', min, max, step: 1, value: look[key],
      oninput: (e) => { look[key] = +e.target.value; out.textContent = text(look[key]); show(e.target); changed(); marks(); } });
    show(input);
    return h('label.slide', h('span', title, out), h('small', hint), input);
  };
  const same = (p) => Object.entries(p).every(([k, v]) => look[k] === v);
  const presets = Object.values(PRESETS).map(([t, p]) => [h('button', { onclick: () => { Object.assign(look, p); again(); } }, t), p]);
  const marks = () => presets.forEach(([b, p]) => b.setAttribute('aria-pressed', String(same(p))));
  marks();
  const percent = (v) => v + '%', px = (v) => (v ? v + ' px' : 'нет');
  const swatch = (id, title, color) => h('button.sw', { 'aria-label': title, 'aria-pressed': String(look.color === id), '--c': color, onclick: () => { look.color = id; again(); } }, look.color === id && icon('check', 20));
  const t = now(), sample = S.data.deadlines[0] || { name: 'Пример задания', course: 'Физика', time: t + 20 * 3600, day: keyOf(t + 20 * 3600), clock: clockOf(t + 20 * 3600) };
  return [
    h('div.list', { inert: true, 'aria-hidden': 'true' }, deadlineRow(sample, true)),
    h('section', h('h2.title.bar', 'Эффекты'), h('div.seg', presets.map(([b]) => b)), h('div.list',
      slider('glass', 'Прозрачность', 'Насколько сквозь карточки виден фон', percent),
      slider('blur', 'Размытие', 'Матовость стекла: заметнее на прозрачных карточках', px),
      slider('glow', 'Подсветка фона', 'Цветные пятна под стеклом', percent),
      slider('round', 'Скругление', 'Углы карточек и плиток', px))),
    h('section', h('h2.title.bar', 'Цвет и тема'), h('div.list',
      h('div', h('p.sub-h', 'Тема'), h('div.seg', [['auto', 'Как в Telegram'], ['light', 'Светлая'], ['dark', 'Тёмная']].map(([id, x]) => h('button', { 'aria-pressed': String(look.theme === id), onclick: () => { look.theme = id; again(); } }, x)))),
      h('div', h('p.sub-h', 'Цвет: ' + (look.color === 'tg' ? 'как в Telegram' : COLORS[look.color][0].toLowerCase())),
        h('div.sws', swatch('tg', 'Как в Telegram', rgbOf(tgTheme.button_color) ? tgTheme.button_color : '#2b6fd6'), Object.entries(COLORS).map(([id, [x, c]]) => swatch(id, x, c)))),
      h('button.row', { role: 'switch', 'aria-checked': String(look.motion), onclick: () => { look.motion = !look.motion; again(); } }, h('span', 'Анимации', h('small', 'Переходы между экранами и днями')), h('span.switch')))),
    h('section', h('button.btn.plain', { onclick: () => { Object.assign(look, LOOK_DEFAULT); again(); toast('Оформление сброшено'); } }, 'Сбросить оформление'), h('p.empty', 'Настройки хранятся на этом устройстве. Если приложение тормозит, выбери «Без эффектов».')),
  ];
}

// ---------- шторка и действия ----------

function openSheet(...kids) {
  const s = $('#sheet');
  s.replaceChildren(...kids.flat().filter(Boolean));
  s.scrollTop = 0;
  if (!s.open) s.showModal();
  syncBack();
}
function closeSheet() { const s = $('#sheet'); if (s.open) s.close(); }

// act блокирует кнопку на время действия и показывает ошибку рядом с ней.
async function act(button, fn) {
  if (button.disabled) return;
  const err = button.parentElement.querySelector('.err'), text = button.textContent;
  button.disabled = true;
  button.textContent = 'Подожди…';
  if (err) err.textContent = '';
  try { await fn(); } catch (e) {
    buzz('error');
    if (err) err.textContent = e.message; else toast(e.message);
  } finally { button.disabled = false; button.textContent = text; }
}

// ---------- навигация ----------

const TABS = [['today', 'Сегодня', viewToday], ['week', 'Расписание', viewWeek], ['due', 'Дедлайны', viewDue], ['exam', 'Сессия', viewExam], ['more', 'Ещё', viewMore]];

function drawTabs() {
  const nav = $('#tabs');
  if (!nav.childElementCount) { // панель создаём один раз, чтобы отметка вкладки ехала плавно
    nav.append(h('span.ind'), ...TABS.map(([id, t]) => h('button', { onclick: () => go(id) }, icon(id), t, id === 'due' && h('span.cnt', { hidden: true }))));
    nav.hidden = false;
  }
  const hot = futureDeadlines().filter((d) => d.time - now() <= 86400).length, cnt = nav.querySelector('.cnt');
  cnt.hidden = !hot;
  cnt.textContent = hot;
  cnt.setAttribute('aria-label', 'горит: ' + hot);
  nav.querySelectorAll('button').forEach((b, i) => {
    if (TABS[i][0] === S.tab) { b.setAttribute('aria-current', 'page'); nav.style.setProperty('--i', i); } else b.removeAttribute('aria-current');
  });
}

// show открывает другой экран: сверху и с появлением. Обычный render обновляет текущий на месте.
let enterTimer;
async function show() {
  await render();
  scrollTo(0, 0);
  const v = $('#view');
  v.classList.remove('enter');
  void v.offsetWidth; // перезапуск анимации
  v.classList.add('enter');
  clearTimeout(enterTimer);
  enterTimer = setTimeout(() => v.classList.remove('enter'), 450);
}

function go(tab) {
  buzz();
  if (tab === 'week' && S.tab === 'week') { S.day = today(); S.mode = 'day'; }
  S.tab = tab; S.sub = null;
  show();
}
function openSub(id) { S.tab = 'more'; S.sub = id; show(); }
function goBack() { if ($('#sheet').open) closeSheet(); else { S.sub = null; show(); } }
function syncBack() {
  if (!atLeast('6.1')) return;
  document.body.classList.add('native-back');
  if (S.sub || $('#sheet').open) tg.BackButton.show(); else tg.BackButton.hide();
}

let renderNo = 0;
async function render() {
  const no = ++renderNo, view = $('#view');
  drawTabs();
  syncBack();
  // Долгую загрузку показываем, а мгновенный экран не мигает.
  const slow = setTimeout(() => { if (no === renderNo) view.replaceChildren(S.sub ? h('button.back', { onclick: goBack }, icon('left', 18), 'Ещё') : '', h('p.boot', 'Загружаю…')); }, 250);
  let kids;
  try { kids = await TABS.find((t) => t[0] === S.tab)[2](); } catch (e) {
    kids = [S.sub && h('button.back', { onclick: goBack }, icon('left', 18), 'Ещё'), h('div.empty', h('b', 'Не получилось загрузить'), e.message), h('button.btn.plain', { onclick: render }, 'Попробовать ещё раз')];
  }
  clearTimeout(slow);
  if (no !== renderNo) return; // пока грузили, открыли другой экран
  const chips = view.querySelector('.chips'), x = chips ? chips.scrollLeft : 0;
  view.replaceChildren(...[kids].flat(9).filter(Boolean));
  const c2 = view.querySelector('.chips');
  if (c2) c2.scrollLeft = x;
}

// ---------- листание расписания ----------

const EASE = 'cubic-bezier(.3, .9, .3, 1)';
const moves = () => look.motion && !matchMedia('(prefers-reduced-motion: reduce)').matches;
const slideX = (x) => `translateX(${x}px)`;
const slideInd = (i) => `translateX(calc(${i} * (100% + 3px)))`;
const pageStep = (pane) => pane.offsetWidth + 16; // ширина страницы и поле у края экрана
const animate = (el, frames, ms = 320) => el.animate(frames, { duration: ms, easing: EASE });

// turnTo открывает другой день, неделю или режим. Старая страница уезжает, новая приезжает с той же скоростью.
// Прозрачность страниц не трогаем: внутри прозрачного блока размытие стекла отключается и карточки мигают.
async function turnTo(day, mode = S.mode) {
  const wasDay = S.day, wasMode = S.mode, old = $('#pager')?.firstElementChild;
  const x = old ? new DOMMatrix(getComputedStyle(old).transform).m41 : 0; // страницу могли уже сдвинуть пальцем
  const height = old ? old.offsetHeight : 0, wasInd = $('.strip .ind')?.style.getPropertyValue('--i');
  buzz();
  S.day = day; S.mode = mode;
  await render();
  const pager = $('#pager'), pane = pager?.firstElementChild;
  if (!pane || S.day !== day || S.mode !== mode) return; // пока грузили, выбрали другое
  if (scrollY > 0) scrollTo({ top: 0, behavior: moves() ? 'smooth' : 'auto' });
  if (!moves() || !old || old === pane) return;

  if (mode !== wasMode) {
    for (const el of pane.children) animate(el, [{ transform: 'translateY(14px)', opacity: 0 }, {}]);
    return;
  }
  const a = mode === 'week' ? monday(wasDay) : wasDay, b = mode === 'week' ? monday(day) : day;
  if (a === b) return;
  const dir = b > a ? 1 : -1, step = pageStep(pane);
  old.getAnimations().forEach((an) => an.cancel());
  old.classList.add('gone');
  old.inert = true;
  pager.append(old);
  pager.style.minHeight = height + 'px'; // иначе короткий день дёрнет прокрутку
  setTimeout(() => { pager.style.minHeight = ''; }, 600);
  const out = animate(old, [{ transform: slideX(x) }, { transform: slideX(-dir * step) }]);
  out.effect.updateTiming({ fill: 'forwards' });
  out.onfinish = () => old.remove();
  animate(pane, [{ transform: slideX(x + dir * step) }, { transform: slideX(0) }]);

  const ind = $('.strip .ind');
  if (monday(wasDay) !== monday(day)) {
    for (const el of [...$('.strip').children, $('.weeknav div')]) {
      const to = el === ind ? slideInd(el.style.getPropertyValue('--i')) : '';
      animate(el, [{ transform: `translateX(${dir * 30}px) ${to}`, opacity: 0 }, { transform: to || 'none', opacity: 1 }]);
    }
  } else if (ind && wasInd) {
    animate(ind, [{ transform: slideInd(wasInd) }, { transform: slideInd(ind.style.getPropertyValue('--i')) }]);
    animate($('.strip .lit'), [{ color: 'var(--ink)' }, {}], 200);
  }
}

// Белым пишем тот день, под которым сейчас отметка.
function light(i) { document.querySelectorAll('.strip button').forEach((b, n) => b.classList.toggle('lit', n === i)); }

// Свайп: страница идёт за пальцем, рядом сразу видна соседняя.
let drag = null;

function dragMove(dx) {
  const { pane, step } = drag, dir = dx < 0 ? 1 : -1;
  drag.dx = dx;
  if (!moves()) return;
  if (dir !== drag.dir) {
    drag.next?.remove();
    drag.dir = dir;
    drag.next = paneFor(addDays(S.day, dir * (S.mode === 'week' ? 7 : 1)));
    drag.next.classList.add('gone');
    drag.next.inert = true;
    drag.pager.append(drag.next);
  }
  pane.style.transform = slideX(dx);
  drag.next.style.transform = slideX(dx + dir * step);
  if (!drag.ind) return;
  const at = Math.min(6, Math.max(0, drag.i - dx / step));
  drag.ind.style.setProperty('--i', at.toFixed(3));
  light(Math.round(at));
}

function dragEnd(commit) {
  const d = drag;
  drag = null;
  if (!d || !d.on) return;
  const dir = d.dx < 0 ? 1 : -1;
  if (commit && (Math.abs(d.dx) > d.step * 0.3 || (Math.abs(d.dx) > 24 && d.speed * -dir > 0.35))) {
    turnTo(addDays(S.day, dir * (S.mode === 'week' ? 7 : 1)));
    return;
  }
  if (!d.next) return;
  d.pane.style.transform = '';
  animate(d.pane, [{ transform: slideX(d.dx) }, { transform: slideX(0) }], 240);
  const back = animate(d.next, [{ transform: slideX(d.dx + dir * d.step) }, { transform: slideX(dir * d.step) }], 240);
  back.effect.updateTiming({ fill: 'forwards' });
  back.onfinish = () => d.next.remove();
  if (d.ind) {
    const from = d.ind.style.getPropertyValue('--i');
    d.ind.style.setProperty('--i', d.i);
    light(d.i);
    animate(d.ind, [{ transform: slideInd(from) }, { transform: slideInd(d.i) }], 240);
  }
}

$('#view').addEventListener('touchstart', (e) => {
  dragEnd(false); // второй палец отменяет свайп
  const pager = e.target.closest('#pager');
  if (!pager || e.touches.length !== 1) return;
  const { clientX, clientY } = e.touches[0];
  drag = { pager, x: clientX, y: clientY, lastX: clientX, lastT: e.timeStamp, dx: 0, speed: 0, on: false };
}, { passive: true });
$('#view').addEventListener('touchmove', (e) => {
  if (!drag) return;
  const { clientX, clientY } = e.touches[0], dx = clientX - drag.x, dy = clientY - drag.y;
  if (!drag.on) {
    if (Math.hypot(dx, dy) < 10) return;
    if (!drag.pager.isConnected || Math.abs(dx) < Math.abs(dy) * 1.3) { drag = null; return; } // это прокрутка
    const pane = drag.pager.firstElementChild, ind = $('.strip .ind');
    drag.pager.querySelectorAll('.gone').forEach((el) => el.remove());
    pane.getAnimations().forEach((an) => an.cancel());
    Object.assign(drag, { on: true, x: clientX, pane, step: pageStep(pane), ind, i: ind ? +ind.style.getPropertyValue('--i') : 0 });
    ind?.getAnimations().forEach((an) => an.cancel());
  }
  const dt = e.timeStamp - drag.lastT;
  if (dt > 0) drag.speed = drag.speed * 0.4 + ((clientX - drag.lastX) / dt) * 0.6;
  drag.lastX = clientX; drag.lastT = e.timeStamp;
  dragMove(clientX - drag.x);
}, { passive: true });
$('#view').addEventListener('touchend', (e) => {
  if (drag && e.timeStamp - drag.lastT > 80) drag.speed = 0; // палец остановился перед тем, как отпустить
  dragEnd(true);
});
$('#view').addEventListener('touchcancel', () => dragEnd(false));

$('#sheet').addEventListener('click', (e) => { if (e.target === e.currentTarget && e.offsetY < 0) closeSheet(); });
$('#sheet').addEventListener('close', () => { document.body.append($('#toast')); syncBack(); });

// Раз в полминуты обновляем «осталось», раз в 5 минут и при возвращении — данные.
async function tick() {
  if (document.hidden || !S.data || $('#sheet').open || S.sub || drag) return;
  if (Date.now() - S.loadedAt > 5 * 60e3) { try { await refresh(); } catch {} return; }
  if (S.tab !== 'more') render();
}
setInterval(tick, 30e3);
document.addEventListener('visibilitychange', () => { if (!document.hidden && S.data && Date.now() - S.loadedAt > 60e3) { S.loadedAt = 0; tick(); } });

async function start() {
  if (!initData) {
    $('#view').replaceChildren(empty('Открой приложение в Telegram', 'Напиши боту /app в личку и нажми кнопку.'));
    return;
  }
  try { await loadState(); } catch (e) {
    $('#view').replaceChildren(h('div.empty', h('b', 'Не получилось открыть'), e.message), h('button.btn.plain', { onclick: start }, 'Попробовать ещё раз'));
    return;
  }
  const p = launch.get('tgWebAppStartParam') || '';
  if (TABS.some((t) => t[0] === p)) S.tab = p;
  render();
}

try { tgTheme = JSON.parse(launch.get('tgWebAppThemeParams') || '{}') || {}; } catch {}
applyLook();
matchMedia('(prefers-color-scheme: dark)').addEventListener('change', applyLook);
$('#tg-sdk').addEventListener('load', sdkReady);
sdkReady();
start();
