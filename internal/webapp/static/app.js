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
  files: 'M13.5 3H7a1.5 1.5 0 0 0-1.5 1.5v15A1.5 1.5 0 0 0 7 21h10a1.5 1.5 0 0 0 1.5-1.5V8zM13.5 3v5h5M12 11.5v5M9.8 14.5l2.2 2.2 2.2-2.2',
  exam: 'M2 9l10-5 10 5-10 5zM6 11v5c3 3 9 3 12 0v-5',
  more: 'M4 7h16M4 12h16M4 17h16',
  look: 'M4 7h9M17 7h3M4 17h3M11 17h9M15 9.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5M9 19.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5',
  check: 'M5 12.5l4.5 4.5L19 7.5',
  search: 'M10.5 17a6.5 6.5 0 1 0 0-13 6.5 6.5 0 0 0 0 13M20 20l-4.8-4.8',
  up: 'M12 19V6M6 11.5L12 5.5l6 6',
  photo: 'M4 6.5h16v12H4zM4 16l4.5-4.5 4 4 2.5-2.5 5 5M15.5 10.2v.1',
  sticker: 'M12 20.5H7A3.5 3.5 0 0 1 3.5 17V7A3.5 3.5 0 0 1 7 3.5h10A3.5 3.5 0 0 1 20.5 7v5zM12 20.5v-5a3.5 3.5 0 0 1 3.5-3.5h5M8.5 9v.1M14 9v.1',
  heart: 'M12 19.5S4 14.6 4 9.2a4.2 4.2 0 0 1 8-1.9 4.2 4.2 0 0 1 8 1.9c0 5.4-8 10.3-8 10.3z',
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
  tab: 'today', sub: null, arg: null, // открытая вкладка, страница поверх неё и её данные
  stack: [], // откуда пришли, для кнопки «Назад»
  syncError: '',
  filter: 'all', fileFilter: 'all',
  pages: {}, // ответы разделов «Ещё»
};

// Расписание: дни, выбранный день и режим. Своё у группы и у каждого открытого преподавателя.
const newSched = (path, more) => ({ path, days: new Map(), loaded: true, day: null, mode: 'day', ...more });
const group = newSched('schedule?');
const sched = () => (S.sub === 'teacher' ? S.arg : group);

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

// Ответ «state» несёт и ближайшие две недели расписания, поэтому первому экрану хватает одного запроса.
function applyState({ days, loaded, ...data }, at) {
  S.data = data;
  S.skew = data.now - Math.floor(at / 1000);
  S.loadedAt = at;
  group.loaded = loaded;
  group.days = new Map(days.map((d) => [d.day, d]));
}

async function needDays(from, n, w = group) {
  if (hasDays(from, n, w)) return;
  const r = await api(w.path + 'from=' + from + '&days=' + n);
  w.loaded = r.loaded;
  for (const d of r.days) w.days.set(d.day, d);
  if (w === group) saveCache();
}
const hasDays = (from, n, w = group) => Array.from({ length: n }, (_, i) => w.days.has(addDays(from, i))).every(Boolean);

// Прошлые данные на устройстве: с ними приложение открывается сразу, а свежие догружаются следом.
// Оценки, курсы и уведомления сюда не попадают.
// Номер в CACHE меняй, когда меняется состав state: иначе новый код получит старые данные.
const CACHE = 'cache-6', CACHE_DAYS = 5;
const userId = (() => { try { return JSON.parse(new URLSearchParams(initData).get('user')).id; } catch { return 0; } })();

function saveCache() {
  if (!userId || !S.data) return;
  const from = addDays(today(), -7), to = addDays(today(), 21);
  const days = [...group.days.values()].filter((d) => d.day >= from && d.day <= to);
  try { localStorage.setItem(CACHE, JSON.stringify({ id: userId, at: S.loadedAt, state: { ...S.data, loaded: group.loaded, days } })); } catch {}
}
function readCache() {
  try {
    const c = JSON.parse(localStorage.getItem(CACHE));
    const age = Date.now() - c.at;
    if (c.id !== userId || age < 0 || age > CACHE_DAYS * 864e5) return false; // чужие и слишком старые данные не показываем
    applyState(c.state, c.at);
    return true;
  } catch { return false; }
}

const wait = (ms) => new Promise((ok) => setTimeout(ok, ms));

// refresh берёт свежие данные. Старые остаются на экране, пока новые не придут целиком.
async function refresh(redraw = true) {
  const d = await api('state'), at = Date.now();
  if (S.tab === 'week' && group.day && !d.days.some((x) => x.day === monday(group.day))) {
    d.days.push(...(await api(group.path + 'from=' + monday(group.day) + '&days=7')).days);
  }
  while (drag) await wait(150); // не выдёргиваем страницу из-под пальца
  applyState(d, at);
  S.fresh = true;
  S.pages = {};
  S.syncError = '';
  saveCache();
  if (redraw || !S.sub) await render(); else drawTabs();
}

// sync обновляет данные в фоне. Если не вышло, прошлые остаются с пометкой.
let syncing = null;
const sync = () => (syncing ||= load());
async function load() {
  document.body.classList.add('sync');
  try { await refresh(false); } catch (e) {
    S.syncError = e.message;
    if (!S.sub && !drag) render();
  } finally { syncing = null; document.body.classList.remove('sync'); }
}

// ---------- общие куски ----------

const isMuted = (kind) => (S.data.muted || []).includes(kind); // владелец выключил такие сообщения в группу
const noRemind = (d) => d.place === 'campus'; // о сроках очных работ бот не напоминает
const marksOf = (d) => (d.personal ? S.data.reminders : S.data.marks); // отметки для группы выбирает владелец
// Что приходит в группу в тихие часы.
const nightNote = () => (S.data.night ? 'только за ' + S.data.night : 'ничего, всё утром');
const schedSpan = () => ({ 1: 'на сегодня', 2: 'на сегодня и завтра' }[S.data.schedDays] || 'на ближайшие ' + count(S.data.schedDays, 'день', 'дня', 'дней'));
// Закрытые у себя дедлайны видны только в фильтре «Закрытые», в поиске и среди личных.
const futureDeadlines = (closed = false) => S.data.deadlines.filter((d) => d.time > now() && !!d.closed === closed);
const urgency = (d) => { const s = d.time - now(); return s <= 86400 ? 'u-hot' : s <= 3 * 86400 ? 'u-warm' : 'u-calm'; };

function fuse(d) {
  const s = d.time - now();
  return h('div.fuse', { 'aria-hidden': 'true' }, marksOf(d).map((r, i, all) => h('i' + (s <= r.sec ? '.gone' : ''), { '--w': Math.max(1.4, all.length - i) })));
}

function deadlineRow(d, withDay) {
  const [n, unit] = leftBig(d.time - now());
  return h('button.dl.' + (d.closed ? 'u-calm.done' : urgency(d)), { onclick: () => deadlineSheet(d) },
    h('span.left', h('b.num', String(n)), h('small', unit)),
    h('span', h('h3', d.name),
      d.course && h('p', d.course),
      h('p', withDay ? WD[wday(d.day)] + ', ' + dm(d.day) + ' в ' : 'До ', h('span.num', d.clock), d.kind === 'close' && ', тест закрывается', d.n && (d.personal ? ', личный' : ', от старосты')),
      d.place && h('span.place.p-' + d.place, PLACES[d.place][0]),
      d.closed ? h('span.place', 'Закрыт у тебя') : !noRemind(d) && fuse(d)));
}

// ---------- как сдавать: лично или из дома ----------

const PLACES = {
  campus: ['Сдать лично', 'Очно'],
  home: ['Из дома', 'Из дома'],
  both: ['Из дома и защита', 'Дом + защита'],
};
const inPerson = (d) => d.place === 'campus' || d.place === 'both';
const placeText = { campus: 'Сдать лично, на паре или консультации', home: 'Из дома: загрузить в СДО', both: 'Загрузить в СДО, а потом защитить лично' };

// Блок в карточке дедлайна: как сдавать и когда последняя пара до срока.
function placeInfo(d) {
  const canSet = S.data.user.editor && !d.personal && d.course && d.course !== 'Своё';
  if (!d.place && !canSet) return null;
  return h('div.how',
    h('p', d.place ? h('span.place.p-' + d.place, PLACES[d.place][0]) : 'Как сдавать, не указано', d.placeNote && ' ' + d.placeNote),
    inPerson(d) && (d.chances || []).map((c) => h('p', 'Последняя пара до срока', c.sub && ' (' + c.sub + ' подгруппа)', ': ', h('b', cap(rel(c.day)) + ', ' + dm(c.day) + ' в ' + c.clock), c.room && ', ' + c.room)),
    d.noClass && h('p.late', 'Пар до срока больше нет. Договоритесь с преподавателем заранее.'),
    canSet && h('button.link', { onclick: () => placeSheet({ subject: d.course, work: d.work, item: d.name, place: d.place, note: d.placeNote }) }, d.place ? 'Изменить, как сдавать' : 'Указать, как сдавать'));
}

const WORKS = { practice: 'Все практические', control: 'Все контрольные', lab: 'Все лабораторные', self: 'Все самостоятельные', test: 'Все онлайн-тесты' };

async function ruleSaved(r, text) {
  S.undo = r.batch;
  delete S.pages.rules;
  closeSheet();
  toast(text, 'success');
  await refresh();
}

const pressed = (e) => { buzz(); for (const b of e.currentTarget.parentElement.children) b.setAttribute('aria-pressed', String(b === e.currentTarget)); };

// x – правило из раздела (в нём есть target) или дедлайн, по которому его создают.
function placeSheet(x) {
  const scopes = x.target ? [] : [[true, WORKS[x.work] || 'Весь предмет'], [false, 'Только это']];
  let place = x.place, wide = true;
  const note = h('p.note'), say = () => {
    note.textContent = x.target ? '' : !wide ? 'Только «' + x.item + '».' : x.work ? WORKS[x.work] + ' по этому предмету, и будущие тоже.' : 'Все работы по этому предмету, кроме онлайн-тестов.';
  };
  say();
  openSheet(h('form', { onsubmit: (e) => {
    e.preventDefault();
    const f = e.currentTarget;
    act(f.querySelector('.btn[type=submit]'), async () => {
      if (!place) throw new Error('Выбери, как сдавать.');
      const to = x.target ? { work: x.work, item: x.item } : wide ? { work: x.work } : { item: x.item };
      await ruleSaved(await api('rules', { subject: x.subject, place, note: f.elements.note.value.trim(), ...to }), 'Сохранено');
    });
  } },
  h('h2', { id: 'sheet-title' }, 'Как сдавать'),
  h('p.sub', x.subject + (x.target ? ', ' + x.target : ''), x.example && ', например «' + x.example + '»'),
  h('div.choices', { role: 'group', 'aria-label': 'Как сдавать' }, Object.keys(PLACES).map((k) => h('button', { type: 'button', 'aria-pressed': String(k === place), onclick: (e) => { place = k; pressed(e); } }, placeText[k]))),
  h('p.note', 'О сроках работ, которые сдают только лично, бот не напоминает.'),
  scopes.length > 0 && h('div.seg.kinds', scopes.map(([v, t]) => h('button', { type: 'button', 'aria-pressed': String(v === wide), onclick: (e) => { wide = v; pressed(e); say(); } }, t))),
  scopes.length > 0 && note,
  h('label.field.gap', h('span', 'Уточнение, если нужно'), h('input', { name: 'note', maxlength: 150, value: x.note, placeholder: 'Только на консультации', autocomplete: 'off' })),
  h('p.err', { role: 'alert' }), h('button.btn', { type: 'submit' }, 'Сохранить'),
  x.id && h('button.btn.danger', { type: 'button', onclick: () => dropRuleSheet(x) }, 'Убрать')));
}

function dropRuleSheet(x) {
  openSheet(h('h2', { id: 'sheet-title' }, 'Убрать правило?'), h('p.sub', x.subject + ', ' + x.target + '. Метка у таких дедлайнов пропадёт.'),
    h('p.err', { role: 'alert' }),
    h('button.btn', { onclick: (e) => act(e.currentTarget, async () => { await ruleSaved(await api('rules', { drop: x.id }), 'Правило убрано'); }) }, 'Убрать'),
    h('button.btn.plain', { onclick: () => placeSheet(x) }, 'Оставить'));
}

const ruleText = (r) => (r.place ? PLACES[r.place][0] : 'Не указано') + (r.note ? ': ' + r.note : '');

// Своими словами: ИИ показывает, как понял, и ничего не сохраняет без «Верно».
function ruleSaid() {
  const quota = leftNote('rule', 'таких фраз');
  const form = h('form.said', { onsubmit: (e) => {
    e.preventDefault();
    act(form.querySelector('.btn'), async () => {
      const text = form.elements.text.value.trim();
      if (!text) throw new Error('Напиши, как преподаватели принимают работы.');
      let r;
      try { r = await api('rules/parse', { text }); } catch (err) { quota.reload(); throw err; }
      quota.set(r.left);
      openSheet(h('h2', { id: 'sheet-title' }, 'Понял так, верно?'),
        h('div.list.in', r.rules.map((x) => h('div.row', h('span', x.subject + ', ' + x.target, h('small', ruleText(x)))))),
        r.unknown && h('p.warn', 'Не нашёл предмет: ' + r.unknown.join(', ')),
        h('p.err', { role: 'alert' }),
        h('button.btn', { onclick: (ev) => act(ev.currentTarget, async () => { await ruleSaved(await api('rules/confirm', { id: r.id }), 'Сохранено'); }) }, 'Верно'),
        h('button.btn.plain', { onclick: closeSheet }, 'Нет, исправлю'));
    });
  } }, h('label.field', h('span', 'Своими словами'), h('textarea', { name: 'text', rows: 3, maxlength: 500, placeholder: 'По физике практики сдаём лично, а контрольные из дома' })),
  h('p.err', { role: 'alert' }), h('button.btn.plain', { type: 'submit' }, 'Разобрать'),
  h('p.note', 'Текст разберёт ИИ, это внешний сервис. Перед сохранением покажу, как он понял.'), quota.el);
  return form;
}

async function pageRules() {
  const d = await page('rules'), by = new Map();
  for (const r of d.rules) by.set(r.subject, [...(by.get(r.subject) || []), r]);
  const line = (r) => [h('span', cap(r.target), h('small', ruleText(r) + (r.by ? ' · ' + r.by + ', ' + dm(keyOf(r.at)) : '')), r.ask && r.place && h('small', 'С прошлого семестра, проверь')), d.can && icon('right', 18)];
  const undo = S.undo;
  return [
    d.can && d.total > 0 && h('p.note.bar', d.wait ? 'Без ответа: ' + d.wait + ' из ' + d.total + '. Нажми на строку и выбери вариант.' : 'На все вопросы опроса есть ответ.'),
    undo && h('section', h('button.btn.plain', { onclick: (e) => act(e.currentTarget, async () => {
      S.undo = 0;
      try { await api('rules', { undo }); toast('Вернул как было', 'success'); } finally { delete S.pages.rules; await refresh(); }
    }) }, 'Отменить последнее изменение')),
    by.size ? [...by].map(([s, list]) => h('section', h('h2.title.bar', s), h('div.list', list.map((r) => (d.can ? h('button.row', { onclick: () => placeSheet(r) }, line(r)) : h('div.row', line(r)))))))
      : empty('Пока ничего не указано', d.can ? 'Напиши своими словами или открой любой дедлайн.' : 'Как сдавать работы, отмечают староста и зам.'),
    d.can && d.ai && h('section', ruleSaid()),
    S.data.user.admin && h('section', h('div.list', actionRow('Отправить опрос старосте', 'Бот пришлёт его в личку', 'rules', { send: true }))),
    h('p.note.bar', 'Онлайн-тесты СДО сдают из дома, если не указано другое. О сроках работ, которые сдают только лично, бот не напоминает, но новые задания и переносы присылает.'),
  ];
}

const lessonMeta = (l) => [l.location, l.teacher].filter(Boolean).join(' · ');
const kindOf = (b) => 'k-' + b.lessons[0].type;

// ИКБО-10-24, ИКБО-12-24 → «ИКБО-10-24, 12-24»
function groupsText(list) {
  let last = '';
  return list.map((g) => {
    const i = g.indexOf('-'), head = g.slice(0, i), same = i > 0 && head === last;
    last = head;
    return same ? g.slice(i + 1) : g;
  }).join(', ').replace(/-/g, '\u2011'); // неразрывный дефис: номер группы не рвётся на две строки
}

// Имена преподавателей: нажатие открывает их расписание.
function teacherLinks(l) {
  const names = (l.teacher || '').split(', ').filter((n) => n && !(S.sub === 'teacher' && n === S.arg.title));
  return names.length > 0 && h('p.who', names.map((n) => h('button', { onclick: () => openTeacher(n) }, n)));
}

// Окно перед парой i в секундах. Перерывы короче часа окнами не считаем.
const gapBefore = (day, i) => { const g = i > 0 ? day.blocks[i].start - day.blocks[i - 1].end : 0; return g >= 3600 ? g : 0; };

function dayTimeline(day) {
  const live = day.day === today(), t = now(), out = [];
  day.blocks.forEach((b, i) => {
    const prev = day.blocks[i - 1];
    if (gapBefore(day, i)) out.push(h('div.hole', h('span'), h('span'), h('span', 'Окно ' + left(b.start - prev.end))));
    const on = live && t >= b.start && t < b.end;
    out.push(h('div.pair.' + kindOf(b) + (on ? '.on' : live && t >= b.end ? '.past' : ''),
      h('div.t.num', b.from, h('small', b.to)), h('div.rail'),
      h('div.b', b.lessons.map((l) => h('div.l.k-' + l.type,
        h('div.kind', cap(l.typeName || 'занятие'), h('span', b.pairs && ' · ' + nb(b.pairs), on && ' · идёт\u00a0сейчас')),
        h('h3', l.title), l.location && h('p', l.location), l.groups && h('p', groupsText(l.groups)), teacherLinks(l))))));
  });
  return h('div.day', out);
}

const pairsTotal = (day) => day.blocks.reduce((n, b) => n + b.count, 0);
const empty = (title, text) => h('div.empty', h('b', title), text);

function sdoWarning() {
  const d = S.data;
  if (S.syncError) return h('div.warn', 'Данные получены ' + stamp(d.now) + '. ' + S.syncError + ' ', h('button', { onclick: sync }, 'Повторить'));
  if (!d.sdoDead) return null;
  return h('div.warn', 'Нет доступа к СДО, список может быть неполным.', d.checkedAt ? ' Обновлён ' + stamp(d.checkedAt) + '. ' : ' ',
    d.user.admin ? h('button', { onclick: () => openSub('access') }, 'Обновить доступ') : 'Владельцу бота нужно обновить доступ.');
}

// ---------- экран «Сегодня» ----------

async function viewToday() {
  const k = today();
  await needDays(k, 8);
  const day = group.days.get(k), dls = futureDeadlines();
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
  if (!group.loaded) return h('div.now', h('p.what', 'Расписание ещё не загружено'), h('p.where', 'Бот скачает его при ближайшей проверке.'));
  const card = (b, label, big, prog) => h('div.now.' + kindOf(b), h('p.k', label), h('p.big.num', big),
    b.lessons.map((l) => [h('p.what', l.title), h('p.where', [cap(l.typeName), l.location].filter(Boolean).join(' · '))]),
    prog != null && h('div.prog', { '--p': prog.toFixed(3) }, h('i')));
  const cur = day.blocks.find((b) => t >= b.start && t < b.end);
  if (cur) return card(cur, 'До конца ' + (cur.count > 1 ? 'пар' : 'пары'), left(cur.end - t + 59), (t - cur.start) / (cur.end - cur.start));
  const next = day.blocks.find((b) => b.start > t);
  if (next) return card(next, day.blocks[0] === next ? 'До первой пары' : 'До следующей пары', left(next.start - t + 59));
  for (let i = 1; i < 8; i++) {
    const d = group.days.get(addDays(k, i));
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
  const w = sched(), own = w === group;
  w.day ||= today();
  const mon = monday(w.day), sun = addDays(mon, 6), k = today();
  await needDays(mon, 7, w);
  for (const n of [-7, 7]) needDays(addDays(mon, n), 7, w).catch(() => {}); // соседние недели — заранее, чтобы свайп не ждал
  const days = weekDays(w, mon);
  const due = new Set(!own ? [] : futureDeadlines().map((d) => d.day));
  const range = mon.slice(0, 6) === sun.slice(0, 6) ? +mon.slice(6) + '–' + dm(sun) : dm(mon) + ' – ' + dm(sun);
  return [
    h('div.weeknav',
      h('button.round', { 'aria-label': 'Предыдущая неделя', onclick: () => turnTo(addDays(w.day, -7)) }, icon('left')),
      h('div', h('h1', range), h('p', days[0].week || (own ? S.data.group : ''))),
      h('button.round', { 'aria-label': 'Следующая неделя', onclick: () => turnTo(addDays(w.day, 7)) }, icon('right'))),
    h('div.strip', w.mode === 'day' && h('span.ind', { '--i': days.findIndex((d) => d.day === w.day) }), days.map((d) => h('button' + (d.day === k ? '.today' : '') + (due.has(d.day) ? '.due' : '') + (d.day === w.day && w.mode === 'day' ? '.lit' : ''), {
      'aria-pressed': String(d.day === w.day && w.mode === 'day'), onclick: () => turnTo(d.day, 'day'),
      'aria-label': dayName(d.day) + ', ' + count(pairsTotal(d), 'пара', 'пары', 'пар') + (due.has(d.day) ? ', есть дедлайн' : ''),
    }, h('small', WD[wday(d.day)]), h('b.num', String(+d.day.slice(6))), h('span.dots', d.blocks.slice(0, 5).map((b) => h('i.' + kindOf(b))))))),
    h('div.tools', h('div.seg', [['day', 'День'], ['week', 'Вся неделя']].map(([m, t]) => h('button', { 'aria-pressed': String(w.mode === m), onclick: () => turnTo(w.day, m) }, t))),
      own && searchButton()),
    !w.loaded ? (own ? empty('Расписание ещё не загружено', 'Бот скачает его при ближайшей проверке.') : empty('Занятий нет', 'На сайте МИРЭА у преподавателя сейчас пустое расписание.'))
      : h('div', { id: 'pager' }, paneFor(w.day)),
  ];
}

const weekDays = (w, mon) => Array.from({ length: 7 }, (_, i) => w.days.get(addDays(mon, i)));

// Содержимое под полоской дней: выбранный день или вся его неделя.
function paneFor(day) {
  const w = sched(), mon = monday(day), ready = w.mode === 'week' ? hasDays(mon, 7, w) : w.days.has(day);
  return h('div.pane', !ready ? h('p.boot', 'Загружаю…') : w.mode === 'week' ? weekList(weekDays(w, mon)) : dayBlock(w.days.get(day)));
}

function dayBlock(d) {
  const own = sched() === group, dls = own ? futureDeadlines().filter((x) => x.day === d.day) : [];
  return [
    h('div.bar', h('h2', cap(dayName(d.day))), d.day !== today() ? h('button', { onclick: () => turnTo(today()) }, 'К сегодня') : h('span.note', 'сегодня')),
    d.blocks.length ? dayTimeline(d) : h('div.panel.empty', h('b', 'Пар нет'), own ? 'Можно отдыхать или закрывать дедлайны.' : 'В этот день занятий нет.'),
    dls.length > 0 && h('section', h('h2.title.bar', 'Сдать в этот день'), h('div.list', dls.map((x) => deadlineRow(x)))),
  ];
}

// Плотный день: пары и дедлайны совпали. То же правило в schedule_view.go (packed).
const packed = (pairs, due) => pairs > 0 && due > 0 && pairs + 2 * due >= 6;

function weekList(days) {
  const total = days.reduce((n, d) => n + pairsTotal(d), 0), all = sched() === group ? futureDeadlines() : [];
  const due = (d) => all.filter((x) => x.day === d.day).length;
  if (!total && !days.some(due)) return empty('На этой неделе пар нет', '');
  const gaps = days.flatMap((d) => d.blocks.map((_, i) => gapBefore(d, i))).filter(Boolean);
  return [h('div.list', days.filter((d) => d.blocks.length || due(d) || ![0, 6].includes(wday(d.day))).map((d) => h('button.wk', { onclick: () => turnTo(d.day, 'day') },
    h('div.d', cap(WDF[wday(d.day)]), h('span', dm(d.day) + (d.day === today() ? ', сегодня' : ''))),
    due(d) > 0 && h('div.load', h('b', 'Сдать: ' + count(due(d), 'дедлайн', 'дедлайна', 'дедлайнов')), packed(pairsTotal(d), due(d)) && h('span.tight', 'плотный день')),
    d.blocks.length ? d.blocks.map((b, i) => [gapBefore(d, i) > 0 && h('div.gap', 'Окно ' + left(gapBefore(d, i))), b.lessons.map((l) => h('div.r.k-' + l.type, h('span.num', b.from), h('i'),
      h('span', l.type === 'control' && h('span.control', cap(l.typeName) + ': '), l.title, b.count > 1 && h('span.note', ', ' + nb(b.pairs)), l.groups && h('span.note.gs', groupsText(l.groups))), h('em', l.location || '')))]) : h('div.note', 'Пар нет')))),
  h('p.empty', 'Всего ' + count(total, 'пара', 'пары', 'пар') + (gaps.length ? ', ' + count(gaps.length, 'окно', 'окна', 'окон') + ' (' + left(gaps.reduce((a, b) => a + b)) + ')' : ''))];
}

// ---------- экран «Дедлайны» ----------

function viewDue() {
  const all = futureDeadlines(), closed = futureDeadlines(true);
  const courses = [...new Set(all.filter((d) => !d.n).map((d) => d.course))].sort((a, b) => a.localeCompare(b, 'ru'));
  const fits = { 'p:in': inPerson, 'p:home': (d) => d.place === 'home' || d.place === 'both' };
  const chips = [['all', 'Все'], ...[['p:in', 'Очно'], ['p:home', 'Из дома']].filter(([k]) => all.some(fits[k])), ...(all.some((d) => d.personal) ? [['own', 'Личные']] : []), ...(all.some((d) => d.n && !d.personal) ? [['shared', 'От старосты']] : []), ...(closed.length ? [['closed', 'Закрытые']] : []), ...(courses.length > 1 ? courses.map((c) => ['c:' + c, c]) : [])];
  if (!chips.some(([k]) => k === S.filter)) S.filter = 'all';
  const list = S.filter === 'closed' ? closed : all.filter((d) => S.filter === 'all' || (fits[S.filter] ? fits[S.filter](d) : S.filter === 'own' ? d.personal : S.filter === 'shared' ? d.n && !d.personal : 'c:' + d.course === S.filter));
  const groups = new Map();
  for (const d of list) groups.set(d.day, [...(groups.get(d.day) || []), d]);
  return [
    h('header.head', h('div', h('h1', 'Дедлайны'), h('p', all.length ? 'Впереди ' + all.length : 'Впереди пусто')),
      h('div.acts', searchButton(), h('button.add', { onclick: addSheet }, 'Добавить'))),
    sdoWarning(),
    chips.length > 1 && h('div.chips', chips.map(([k, t]) => h('button.chip', { 'aria-pressed': String(S.filter === k), onclick: () => { buzz(); S.filter = k; render(); } }, t))),
    list.length ? [...groups].map(([k, ds]) => h('div.group', h('h2', cap(dayName(k)), h('span', rel(k))), h('div.list', ds.map((d) => deadlineRow(d)))))
      : closed.length ? empty('Всё закрыто', 'Закрытые дедлайны лежат в фильтре «Закрытые».') : empty('Ближайших дедлайнов нет', 'Новое задание появится здесь, как только бот увидит его в СДО.'),
  ];
}

function deadlineSheet(d) {
  const s = d.time - now();
  const items = marksOf(d).map((r) => {
    const at = d.time - r.sec, gone = s <= r.sec;
    return h('li' + (gone ? '.gone' : ''), h('span', r.title), h('span.num', gone ? 'прошло' : dm(keyOf(at)) + ', ' + clockOf(at)));
  });
  const near = h('div'); // файлы по этому предмету: загружаются следом
  if (d.course && d.course !== 'Своё') {
    page('files?course=' + enc(d.course)).then(({ files }) => {
      if (!files.length) return;
      near.append(h('p.note.near', 'Файлы по предмету'), h('div.list.in', files.slice(0, 5).map(fileRow)),
        files.length > 5 && h('button.btn.plain', { onclick: () => { closeSheet(); S.fileFilter = files[0].subject; go('files'); } }, 'Все файлы: ' + files.length) || '');
    }).catch(() => {}); // без файлов карточка всё равно полезна
  }
  openSheet(
    h('h2', { id: 'sheet-title' }, d.name),
    h('p.sub', [d.course, d.kindText, d.addedBy && 'добавил(а) ' + d.addedBy].filter(Boolean).join(' · ')),
    h('div.now.' + urgency(d), h('p.k', cap(dayName(d.day)) + ', ' + d.clock), h('p.big.num', s > 0 ? left(s) : 'Срок прошёл'), !d.closed && !noRemind(d) && fuse(d)),
    placeInfo(d),
    !d.closed && !noRemind(d) && h('ul.fuse-key', { 'aria-label': 'Напоминания' }, items),
    h('p.note', d.closed ? 'Дедлайн закрыт у тебя, в личку бот о нём не напомнит.' + (d.personal ? '' : ' В чате группы напоминания остаются, они одни на всех.') : noRemind(d) ? 'Эту работу сдают лично, поэтому о сроке бот не напоминает.' : d.personal ? 'Этот дедлайн видишь только ты. По этим отметкам бот напомнит тебе в личку.' : isMuted('remind') ? 'Напоминания в чат группы сейчас выключены.' : 'По этим отметкам бот напоминает в чате группы.', !d.closed && (d.personal || !isMuted('remind')) && !noRemind(d) && S.data.quiet && ' Ночью (' + S.data.quiet + ') — ' + (d.personal ? 'только за 3 часа и за час' : nightNote()) + '.'),
    near,
    h('p.err', { role: 'alert' }),
    s > 0 && h('button.btn' + (d.closed ? '' : '.plain'), { onclick: (e) => act(e.currentTarget, async () => {
      await api('deadlines/close', { key: d.key, closed: !d.closed });
      closeSheet(); toast(d.closed ? 'Дедлайн снова в списке' : 'Закрыт у тебя. В личку бот о нём не напомнит', 'success'); await refresh();
    }) }, d.closed ? 'Вернуть в список' : 'Уже сдано, закрыть у себя'),
    !d.closed && !d.personal && !noRemind(d) && h('button.btn.plain', { onclick: () => { closeSheet(); openSub('notify'); } }, 'Напоминать мне в личку'),
    d.url && h('button.btn', { onclick: () => openLink(d.url) }, 'Открыть в СДО'),
    d.canEdit && h('button.btn', { onclick: () => deadlineForm(d) }, 'Изменить'),
    d.canEdit && h('button.btn.danger', { onclick: () => confirmDelete(d) }, 'Удалить дедлайн'));
}

function confirmDelete(d) {
  openSheet(h('h2', { id: 'sheet-title' }, 'Удалить дедлайн?'), h('p.sub', '«' + d.name + '». ' + (d.personal ? 'Он пропадёт из твоего списка, напоминаний больше не будет.' : isMuted('manual') ? 'Он пропадёт у всей группы.' : 'Бот напишет об отмене в чат группы.')),
    h('p.err', { role: 'alert' }),
    h('button.btn', { onclick: (e) => act(e.currentTarget, async () => {
      await api('deadlines/' + d.n + '/delete', {});
      closeSheet(); toast('Дедлайн удалён', 'success'); await refresh();
    }) }, 'Удалить'),
    h('button.btn.plain', { onclick: closeSheet }, 'Оставить'));
}

// Форма своего дедлайна: новый или правка существующего d.
const addSheet = () => deadlineForm(null);
function deadlineForm(d) {
  const k = today();
  const date = h('input', { type: 'date', name: 'date', required: true, min: iso(k), value: iso(d ? d.day : addDays(k, 1)) });
  const names = new Set(S.data.deadlines.filter((d) => !d.n).map((d) => d.course));
  for (const x of group.days.values()) for (const b of x.blocks) for (const l of b.lessons) names.add(l.title);
  // Общий дедлайн могут добавить только владелец, староста и зам, остальным выбор не показываем.
  let shared = false;
  const note = h('p.sub'), say = () => {
    note.textContent = d ? (d.personal ? 'Его видишь только ты.' : isMuted('manual') ? 'Его видит вся группа.' : 'Бот напишет об изменении в чат группы.')
      : shared ? 'Его увидит вся группа' + (isMuted('manual') ? '.' : ', бот напишет о нём в чат.') : 'Для того, чего нет в СДО. Увидишь его только ты, бот напомнит в личку.';
  };
  const who = !d && S.data.user.editor && h('div.seg', [[false, 'Только мне'], [true, 'Всей группе']].map(([v, t]) => h('button', { type: 'button', 'aria-pressed': String(v === shared), onclick: (e) => {
    shared = v; say(); buzz();
    for (const b of e.currentTarget.parentElement.children) b.setAttribute('aria-pressed', String(b === e.currentTarget));
  } }, t)));
  say();
  // Своими словами: ИИ заполняет поля ниже, человек проверяет и добавляет сам.
  const saidLeft = !d && S.data.ai && leftNote('said', 'таких дедлайнов');
  const said = saidLeft && h('div.said', h('label.field', h('span', 'Своими словами'), h('input', { name: 'said', maxlength: 500, placeholder: 'В пятницу реферат по физике', autocomplete: 'off', enterkeyhint: 'done',
    onkeydown: (e) => { if (e.key === 'Enter') { e.preventDefault(); said.querySelector('.btn').click(); } } })),
    h('p.err', { role: 'alert' }),
    h('button.btn.plain', { type: 'button', onclick: (e) => act(e.currentTarget, async () => {
      const el = e.target.form.elements, text = el.said.value.trim();
      if (!text) throw new Error('Напиши, что и когда сдать.');
      let r;
      try { r = await api('deadlines/parse', { text }); } catch (err) { saidLeft.reload(); throw err; }
      saidLeft.set(r.left);
      date.value = r.date;
      for (const k of ['name', 'course', 'clock']) el[k].value = r[k];
      buzz('success');
      toast('Заполнил. Проверь поля и нажми «Добавить».');
    }) }, 'Заполнить поля'),
    h('p.note', 'Текст разберёт ИИ, это внешний сервис.'), saidLeft.el);
  const quick = [['Завтра', 1], ['Через 3 дня', 3], ['Через неделю', 7]];
  openSheet(h('form', { onsubmit: (e) => {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    f.delete('said');
    act(e.currentTarget.querySelector('.btn[type=submit]'), async () => {
      const r = await api('deadlines' + (d ? '/' + d.n : ''), { ...Object.fromEntries(f), shared });
      closeSheet();
      if (r.noDM) toast('Добавлено, но напоминания не дойдут: открой личку с ботом и нажми «Старт».', 'warning');
      else toast((d ? 'Сохранено: ' : 'Добавлено: ') + dm(r.day) + ', ' + r.clock, 'success');
      await refresh();
    });
  } },
  h('h2', { id: 'sheet-title' }, d ? 'Изменить дедлайн' : 'Свой дедлайн'), note, who, said,
  h('label.field', h('span', 'Что сделать'), h('input', { name: 'name', required: true, maxlength: 200, placeholder: 'Реферат по оптике', value: d && d.name, autocomplete: 'off' })),
  h('label.field', h('span', 'Предмет, если нужен'), h('input', { name: 'course', maxlength: 100, list: 'courses', placeholder: 'Физика', value: d && d.course !== 'Своё' && d.course, autocomplete: 'off' })),
  h('datalist', { id: 'courses' }, [...names].filter((n) => n.length <= 100).sort().map((n) => h('option', { value: n }))),
  h('div.two', h('label.field', h('span', 'Дата'), date), h('label.field', h('span', 'Время'), h('input', { type: 'time', name: 'clock', required: true, value: d ? d.clock : '23:59' }))),
  h('div.quick', quick.map(([t, n]) => h('button', { type: 'button', onclick: () => { date.value = iso(addDays(k, n)); buzz(); } }, t))),
  h('p.err', { role: 'alert' }), h('button.btn', { type: 'submit' }, d ? 'Сохранить' : 'Добавить')));
}

// ---------- экран «Файлы» ----------

const sizeText = (n) => (n >= 1048576 ? (n / 1048576).toFixed(1).replace('.0', '').replace('.', ',') + ' МБ' : (n && Math.max(1, Math.round(n / 1024))) + ' КБ');
const FILE_TYPES = { word: 'Word', slides: 'Презентация', photo: 'Фото' };
// Что за файл: домашка или материал к экзамену.
const EXAM_KINDS = [['', 'Домашка'], ['q', 'Вопросы'], ['t', 'Билеты'], ['n', 'Конспект']];
const examKind = (id) => EXAM_KINDS.find(([k]) => k === id)?.[1];
const fileInfo = (f) => [f.exam && examKind(f.exam) + ' к\u00a0экзамену', FILE_TYPES[f.type] || 'PDF', f.author, stamp(f.at).replace(/^(\d.*) в .*$/, '$1'), f.size && sizeText(f.size)].filter(Boolean).join(' · ');

const fileRow = (f) => h('button.row.file', { onclick: () => fileSheet(f) }, icon(f.exam ? 'exam' : f.type === 'photo' ? 'photo' : 'files', 24), h('span', f.title, h('small', fileInfo(f))));
// Списки файлов запоминаются по запросу: весь и отдельно по предметам.
const forgetFiles = () => { for (const k of Object.keys(S.pages)) if (k.startsWith('files')) delete S.pages[k]; };

async function viewFiles() {
  const { member, files, used, limit, archive } = await page('files');
  const head = h('header.head', h('div', h('h1', 'Файлы'), h('p', member && S.data.user.editor ? 'Занято ' + nb(sizeText(used)) + ' из ' + nb(sizeText(limit)) : 'Домашка и материалы к экзаменам')), h('div.acts', member && searchButton(), S.data.user.editor && h('button.add', { onclick: addFileSheet }, 'Добавить')));
  if (!member) return [head, empty('Только для группы', 'Файлы видят участники чата группы. Вступи в него и открой вкладку ещё раз.')];
  const old = archive > 0 && h('section', h('div.list', pageRow('semesters')));
  if (!files.length) return [head, empty('Пока ни одного файла', S.data.user.editor ? 'Пришли боту в личку файл с домашкой, и он появится здесь у всей группы.' : 'Домашка появится здесь, когда её добавит староста или зам.'), old];
  const subjects = [...new Set(files.map((f) => f.subject))].sort((a, b) => a.localeCompare(b, 'ru'));
  const exams = files.some((f) => f.exam), fits = (f) => S.fileFilter === 'all' || (S.fileFilter === 'exam' ? f.exam : f.subject === S.fileFilter);
  if (S.fileFilter === 'exam' ? !exams : !subjects.includes(S.fileFilter)) S.fileFilter = 'all';
  const chip = (id, title) => h('button.chip', { 'aria-pressed': String(S.fileFilter === id), onclick: () => { buzz(); S.fileFilter = id; render(); } }, title);
  return [
    head,
    (subjects.length > 1 || exams) && h('div.chips', chip('all', 'Все'), exams && chip('exam', 'К экзаменам'), subjects.map((s) => chip(s, s))),
    subjects.map((s) => {
      const own = files.filter((f) => f.subject === s && fits(f));
      return own.length > 0 && h('div.group', h('h2', s, h('span.num', String(own.length))), h('div.list', own.map(fileRow)));
    }),
    old,
  ];
}

// Открывает личку с ботом: туда приходят файлы и туда же их присылают.
const chatButton = () => S.data.bot && atLeast('6.1') && h('button.btn', { onclick: () => { tg.openTelegramLink('https://t.me/' + S.data.bot); tg.close(); } }, 'Открыть чат с ботом');

function addFileSheet() {
  openSheet(h('h2', { id: 'sheet-title' }, 'Добавить файл'), h('p.sub', 'Файл увидят все участники группы.'),
    h('ol.steps', h('li', 'Открой личку с ботом.'), h('li', 'Отправь PDF, Word, презентацию или фото, до 15 МБ.'), h('li', 'Выбери предмет кнопкой под ответом бота.'), h('li', 'Для экзамена нажми там же «Домашка или к экзамену».')),
    h('p.note', 'Поменять вид файла или удалить его можно здесь же: нажми на него в списке.'),
    chatButton() || h('button.btn', { onclick: closeSheet }, 'Понятно'));
}

function fileSheet(f) {
  openSheet(h('h2', { id: 'sheet-title' }, f.title), h('p.sub', f.subject), h('p.note', fileInfo(f)),
    f.canDrop && h('div.seg.kinds', EXAM_KINDS.map(([id, t]) => h('button', { 'aria-pressed': String(id === (f.exam || '')), onclick: async (e) => {
      const box = e.currentTarget.parentElement;
      if (box.inert || id === (f.exam || '')) return;
      box.inert = true;
      try {
        const next = await api('files/' + f.id + '/exam', { exam: id });
        forgetFiles();
        fileSheet(next);
        toast(id ? 'Теперь это видно в карточке экзамена' : 'Теперь это домашка', 'success');
        render();
      } catch (err) { box.inert = false; toast(err.message, 'error'); }
    } }, t))),
    h('p.note', 'Бот пришлёт файл тебе в личку. Там его можно открыть и сохранить.'), h('p.err', { role: 'alert' }),
    h('button.btn', { onclick: (e) => act(e.currentTarget, async () => {
      await api('files/' + f.id + '/send', {});
      buzz('success');
      openSheet(h('h2', { id: 'sheet-title' }, 'Файл у тебя в личке'), h('p.sub', '«' + f.title + '» ждёт в чате с ботом.'), chatButton(), h('button.btn.plain', { onclick: closeSheet }, 'Остаться здесь'));
    }) }, 'Скачать'),
    f.canDrop && h('button.btn.danger', { onclick: () => confirmDropFile(f) }, 'Удалить файл'));
}

function confirmDropFile(f) {
  openSheet(h('h2', { id: 'sheet-title' }, 'Удалить файл?'), h('p.sub', '«' + f.title + '». Группа больше не сможет его скачать.'), h('p.err', { role: 'alert' }),
    h('button.btn', { onclick: (e) => act(e.currentTarget, async () => {
      await api('files/' + f.id + '/delete', {});
      forgetFiles();
      closeSheet(); toast('Файл удалён', 'success'); await render();
    }) }, 'Удалить'),
    h('button.btn.plain', { onclick: closeSheet }, 'Оставить'));
}

// ---------- экран «Сессия» ----------

function examSheet(e) {
  const box = h('div'); // материалы загружаются следом
  const part = (title, list) => list.length > 0 && [h('p.note.near', title), h('div.list.in', list.map(fileRow))];
  page('files?course=' + enc(e.title)).then(({ member, files }) => {
    if (!member) return;
    const kinds = EXAM_KINDS.slice(1).map(([id, t]) => part(t, files.filter((f) => f.exam === id))), work = files.filter((f) => !f.exam);
    box.append(...[kinds.some(Boolean) ? kinds : h('p.note.near', 'Вопросов, билетов и конспектов пока нет.' + (S.data.user.editor ? '' : ' Их добавляют староста и зам.')),
      part('Домашка по предмету', work.slice(0, 5)),
      work.length > 5 && h('button.btn.plain', { onclick: () => { closeSheet(); S.fileFilter = work[0].subject; go('files'); } }, 'Все файлы: ' + files.length),
      S.data.user.editor && h('button.btn.plain', { onclick: addFileSheet }, 'Добавить материалы')].flat(9).filter(Boolean));
  }).catch((err) => box.append(h('p.note.near', 'Материалы не загрузились. ' + err.message)));
  openSheet(h('h2', { id: 'sheet-title' }, e.title), h('p.sub', cap(e.typeName) + ', ' + rel(e.day)),
    h('p', cap(dayName(e.day)) + ' в ' + e.clock), lessonMeta(e) && h('p.note', lessonMeta(e)), box);
}

function viewExam() {
  // Сколько материалов к экзамену: дописываем, когда загрузится, чтобы экран открывался сразу.
  const mark = (e) => {
    const el = h('p.mats');
    page('files').then(({ exams }) => { const n = (exams || {})[e.title]; if (n) el.append(icon('files', 16), count(n, 'материал', 'материала', 'материалов')); }).catch(() => {});
    return el;
  };
  const s = S.data.session, groups = new Map();
  for (const e of S.data.exams) groups.set(e.day, [...(groups.get(e.day) || []), e]);
  return [
    s ? h('div.count', h('b.num', String(s.days)), h('p', plural(s.days, 'день', 'дня', 'дней') + (s.running ? ' до конца сессии' : ' до сессии')), h('small', dm(s.from) + ' – ' + dm(s.to)))
      : h('header.head', h('h1', 'Зачёты и экзамены')),
    groups.size ? [...groups].map(([k, es]) => h('div.group', h('h2', cap(dayName(k)), h('span', rel(k))), h('div.list', es.map((e) =>
      h('button.exam' + (e.typeName === 'консультация' ? '.consult' : ''), { onclick: () => examSheet(e) }, h('div.kind', cap(e.typeName) + ' в ', h('span.num', e.clock)), h('h3', e.title), lessonMeta(e) && h('p', lessonMeta(e)), mark(e))))))
      : empty('Зачётов и экзаменов пока нет', 'Они появятся, когда их поставят в расписание.'),
    groups.size > 0 && !isMuted('exams') && h('p.empty', 'Бот напомнит в чате группы ' + S.data.examWhen + '.'),
  ];
}

// ---------- экран «Ещё» ----------

const PAGES = {
  search: ['Поиск', 'Предметы, преподаватели, дедлайны, файлы', pageSearch],
  releases: ['Что нового', 'Что изменилось в боте', pageReleases],
  subject: ['Предмет', '', pageSubject],
  teacher: ['Преподаватель', '', pageTeacher],
  look: ['Оформление', 'Стекло, цвета, скругления', pageLook],
  feed: ['Лента событий', 'Что бот писал в последнее время', pageFeed],
  ask: ['Спросить ИИ', 'О расписании и дедлайнах', pageAsk],
  notify: ['Личные уведомления', 'О чём писать тебе в личку', pageNotify],
  rules: ['Как сдавать', 'Что лично, а что из дома', pageRules],
  own: ['Личные дедлайны', 'Видишь только ты', pageOwn],
  support: ['Поддержка', 'Вопрос о боте', pageSupport],
  ideas: ['Предложка', 'Идеи для бота, можно анонимно', pageIdeas],
  ticket: ['Обращение', '', pageTicket],
  inbox: ['Обращения', 'Вопросы и идеи группы', pageInbox],
  archive: ['Архив', 'Убранные и удалённые авторами', pageArchive],
  semesters: ['Архив семестров', 'Прошлые файлы и дедлайны', pageSemesters],
  semester: ['Семестр', '', pageSemester],
  newsem: ['Новый семестр', 'Старые файлы и дедлайны в архив', pageNewSemester],
  about: ['О боте', 'Напоминания и команды', pageAbout],
  grades: ['Оценки', 'Из отчёта по каждому курсу', pageGrades, 'Beta'],
  courses: ['Курсы СДО', 'Задания, файлы и тесты', pageCourses],
  bell: ['Уведомления СДО', 'То, что в колокольчике', pageBell],
  report: ['Отчёт за неделю', 'Счётчики с прошлого отчёта', pageReport],
  settings: ['Настройки бота', 'Напоминания, ИИ, староста, Boosty', pageSettings],
  status: ['Состояние бота', 'Проверки, ошибки, копии', pageStatus],
  access: ['Доступ к СДО', 'Cookie и автоперезаход', pageAccess],
};

const badge = (id) => PAGES[id][3] && [' ', h('span.beta', PAGES[id][3])]; // раздел ещё не доделан
const pageRow = (id) => h('button.row', { onclick: () => openSub(id) }, h('span', PAGES[id][0], badge(id), h('small', PAGES[id][1])), id === 'inbox' && num(S.data.inbox), icon('right', 18));

function viewMore() {
  const u = S.data.user;
  return [
    h('header.head', h('h1', 'Ещё')),
    h('div.list', ['search', S.data.ai && 'ask', 'rules', 'notify', 'own', 'feed', 'look', 'about'].filter(Boolean).map(pageRow)),
    h('section', h('h2.title.bar', 'Обратная связь', num(S.data.unread)), h('div.list', ['support', 'ideas'].map(pageRow))),
    S.data.donate && h('section', h('div.list', h('button.row.donate', { onclick: () => openLink(S.data.donate) }, h('span', 'Поддержать автора', h('small', 'Донат на Boosty, по желанию')), icon('heart', 20)))),
    u.admin && h('section', h('h2.title.bar', 'Для владельца'), h('div.list', ['inbox', 'settings', 'newsem', 'grades', 'courses', 'bell', 'report', 'status', 'access'].map(pageRow))),
    u.admin && h('section', h('h2.title.bar', 'Действия'), h('div.list',
      actionRow('Проверить всё сейчас', 'СДО, расписание, оценки', 'check'),
      actionRow('Закрепить список в группе', 'Отправит новое сообщение и закрепит его', 'pin'))),
    h('section', h('div.list', h('button.row', { onclick: () => copy(String(u.id)) }, h('span', 'Твой Telegram ID', h('small', 'Нажми, чтобы скопировать')), h('span.v.num', String(u.id))),
      h('button.row', { onclick: () => openSub('releases') }, h('span', 'Версия бота', h('small', 'Что нового' + (S.data.built ? ' · собрана ' + S.data.built : ''))), h('span.v.num', S.data.version), icon('right', 18)))),
  ];
}

const actionRow = (title, text, path, body = {}) => h('button.row', { onclick: (e) => {
  const b = e.currentTarget;
  if (b.disabled) return;
  b.disabled = true;
  api(path, body).then((r) => toast(r.text || rich(r.html).textContent, 'success'), (err) => toast(err.message, 'error')).finally(() => { b.disabled = false; S.pages = {}; });
} }, h('span', title, h('small', text)));

async function copy(text) {
  try { await navigator.clipboard.writeText(text); toast('Скопировано', 'success'); } catch { toast(text); }
}

async function subPage() {
  const [title, , build] = PAGES[S.sub];
  return [backButton(), h('header.head', h('h1', (S.arg && S.arg.title) || title, badge(S.sub))), await build()];
}

// page берёт ответ раздела из памяти или загружает его.
async function page(path) { return (S.pages[path] ||= await api(path)); }
const checkedNote = (t) => h('p.note.bar', t ? 'Проверено ' + stamp(t) : 'Бот ещё не проверял');

async function pageFeed() {
  const { items } = await page('feed');
  if (!items.length) return empty('Пока пусто', 'Здесь появятся новые задания, переносы и изменения расписания.');
  return h('div.list', items.map((i) => h('article.post', h('time', stamp(i.at) + (S.data.user.admin ? (i.admin ? ' · тебе в личку' : ' · в группу') : '')), rich(i.html))));
}

// ---------- поиск ----------

const enc = encodeURIComponent;
const plain = (t) => t.toLowerCase().replace(/ё/g, 'е');
const openTeacher = (name, id) => openSub('teacher', newSched('', { title: name, id, mode: 'week' }));
const searchButton = () => h('button.round', { 'aria-label': 'Поиск', onclick: () => openSub('search') }, icon('search'));
const teacherRow = (name, id) => h('button.row', { onclick: () => openTeacher(name, id) }, h('span', name), icon('right', 18));

async function pageSearch() {
  const a = (S.arg ||= { q: '' }), { subjects } = await page('subjects');
  const ours = [...new Set(subjects.flatMap((s) => s.teachers))].sort((x, y) => x.localeCompare(y, 'ru'));
  const local = h('div'), far = h('div');
  let timer, no = 0, files = null; // файлы загружаются следом, чтобы поиск открывался сразу
  const section = (title, rows) => rows.length > 0 && h('section', h('h2.title.bar', title), h('div.list', rows));
  const draw = (ask) => {
    const words = plain(a.q).split(/\s+/).filter(Boolean), fits = (t) => words.every((w) => plain(t).includes(w));
    const subj = subjects.filter((s) => fits(s.title)), names = ours.filter(fits);
    // Бот присылает только общие и свои личные дедлайны, а файлы – только участникам группы.
    const dls = words.length ? [...futureDeadlines(), ...futureDeadlines(true)].filter((d) => fits([d.name, d.course, d.personal && 'личный', d.place && PLACES[d.place][0]].filter(Boolean).join(' '))) : [];
    const docs = words.length ? (files || []).filter((f) => fits([f.title, f.subject, f.exam ? examKind(f.exam) + ' к экзамену' : 'Домашка', FILE_TYPES[f.type] || 'PDF'].join(' '))) : [];
    const own = dls.length + docs.length > 0;
    local.replaceChildren(...[
      section('Дедлайны', dls.map((d) => deadlineRow(d, true))),
      section('Файлы', docs.map(fileRow)),
      section(words.length ? 'Предметы' : 'Предметы группы', subj.map((s) => h('button.row', { onclick: () => openSub('subject', { title: s.title, teachers: s.teachers }) },
        h('span', s.title, h('small', cap(rel(s.next.day)) + ' в ' + s.next.from + (s.next.location ? ' · ' + s.next.location : ''))), icon('right', 18)))),
      section('Преподаватели группы', names.map((n) => teacherRow(n))),
    ].filter(Boolean));
    // Остальных преподавателей ищет сайт МИРЭА: спрашиваем, когда человек перестал печатать.
    clearTimeout(timer);
    const mine = ++no, q = a.q.trim(), nothing = !subj.length && !names.length && !own;
    if (q.length < 3) { far.replaceChildren(nothing ? empty('Ничего не нашлось', 'Чтобы искать среди всех преподавателей, введи хотя бы три буквы фамилии.') : ''); return; }
    // Нашлись дедлайн или файл: их названия чужому сайту сами не отправляем, только по кнопке.
    if (own && !ask) { far.replaceChildren(h('section', h('button.btn.plain', { onclick: () => draw(true) }, 'Искать среди всех преподавателей'))); return; }
    far.replaceChildren(h('p.boot', 'Ищу преподавателей…'));
    timer = setTimeout(async () => {
      let out;
      try {
        const rest = (await page('teachers?q=' + enc(q))).teachers.filter((t) => !names.includes(t.name));
        out = section(names.length ? 'Другие преподаватели' : 'Преподаватели', rest.map((t) => teacherRow(t.name, t.id))) || (nothing ? empty('Ничего не нашлось', 'Проверь, как пишется слово или фамилия.') : '');
      } catch (e) { out = h('p.err', { role: 'alert' }, e.message); }
      if (mine === no) far.replaceChildren(out);
    }, 350);
  };
  draw();
  page('files').then((r) => { files = r.files; if (files.length && a.q) draw(); }).catch(() => {}); // без файлов остальной поиск работает
  return [h('label.field.find', icon('search', 20), h('input', { type: 'search', 'aria-label': 'Что найти', placeholder: 'Предмет, дедлайн, файл, фамилия', value: a.q, maxlength: 100, autocomplete: 'off', enterkeyhint: 'search',
    oninput: (e) => { a.q = e.target.value; draw(); }, onkeydown: (e) => { if (e.key === 'Enter') e.target.blur(); } })), local, far];
}

async function pageSubject() {
  const { title, teachers } = S.arg, { days } = await page('subject?title=' + enc(title));
  const open = (day) => { group.day = day; group.mode = 'day'; S.tab = 'week'; S.sub = S.arg = null; S.stack = []; buzz(); show(); };
  return [
    days.length ? h('section', h('h2.title.bar', 'Ближайшие занятия'), h('div.list', days.map((d) => h('button.wk', { onclick: () => open(d.day) },
      h('div.d', cap(dayName(d.day)), h('span', rel(d.day))),
      d.blocks.map((b) => b.lessons.map((l) => h('div.r.k-' + l.type, h('span.num', b.from), h('i'),
        h('span', h(l.type === 'control' ? 'span.control' : 'span', cap(l.typeName || 'занятие')), b.count > 1 && h('span.note', ', ' + nb(b.pairs))), h('em', l.location || '')))))))) : empty('Занятий больше нет', 'В расписании группы этот предмет закончился.'),
    teachers.length > 0 && h('section', h('h2.title.bar', teachers.length > 1 ? 'Преподаватели' : 'Преподаватель'), h('div.list', teachers.map((n) => teacherRow(n)))),
  ];
}

async function pageTeacher() {
  const w = S.arg;
  if (!w.id) { // открыли по имени из пары — узнаём номер на сайте
    const t = (await page('teachers?q=' + enc(w.title))).teachers.find((x) => plain(x.name) === plain(w.title));
    if (!t) return empty('Не нашёл расписание', 'На сайте МИРЭА нет преподавателя с таким именем.');
    w.id = t.id;
  }
  w.path = 'teacher/' + w.id + '?';
  return viewWeek();
}

// ---------- вопросы ИИ ----------

// Сколько обращений к ИИ осталось сегодня: kind – ask или said. Число могло измениться в личке, поэтому при открытии
// оно обновляется, а вчерашнее не показывается.
function leftNote(kind, what) {
  const el = h('p.note.quota', { role: 'status' });
  const draw = () => {
    const n = S.data[kind + 'Left'], limit = S.data[kind + 'Limit'];
    el.textContent = !limit || keyOf(Math.floor(S.loadedAt / 1000) + S.skew) !== today() ? '' : n ? 'Сегодня осталось ' + what + ': ' + n + ' из ' + limit + '.' : 'На сегодня запросы к ИИ закончились.';
  };
  const reload = () => sync().then(draw);
  draw(); reload();
  // set – новое число из ответа. Без него спрашиваем у бота: неудачный запрос тоже мог потратиться.
  return { el, reload, set: (n) => { S.data[kind + 'Left'] = n; draw(); } };
}

const ASK = ['Когда следующая физика?', 'Что сдать на этой неделе?', 'Есть ли завтра окна?'];
const asked = []; // вопросы с этого запуска: на устройстве и на сервере переписка не хранится

function pageAsk() {
  const talk = h('div.talk', { 'aria-live': 'polite' }), box = h('input', { name: 'text', required: true, maxlength: 500, autocomplete: 'off', enterkeyhint: 'send', placeholder: ASK[0], 'aria-label': 'Вопрос' }), left = leftNote('ask', 'вопросов');
  const draw = () => talk.replaceChildren(...asked.flatMap((a) => [h('article.msg.own', h('small', 'Ты'), h('p', a.q)), h('article.msg', h('small', 'ИИ'), h('p', a.text || 'Думаю…'), a.note && h('small.after', a.note))]));
  const form = h('form', { onsubmit: (e) => {
    e.preventDefault();
    const q = box.value.trim();
    if (!q) return;
    act(form.querySelector('.btn'), async () => {
      const a = { q };
      asked.push(a); draw(); box.value = '';
      try { const r = await api('ask', { text: q }); a.text = r.answer; a.note = r.note; left.set(r.left); buzz('success'); } catch (err) {
        asked.splice(asked.indexOf(a), 1); box.value ||= q; left.reload(); throw err;
      } finally { draw(); }
    });
  } }, h('label.field', box), h('p.err', { role: 'alert' }), h('button.btn', { type: 'submit' }, 'Спросить'), left.el);
  draw();
  return [talk, form, h('div.quick.asks', ASK.map((q) => h('button', { onclick: () => { box.value = q; form.requestSubmit(); } }, q))),
    h('p.note.bar', 'Вопрос, расписание и общие дедлайны уйдут внешнему сервису, без имени. Личные дедлайны туда не попадут. Прошлых вопросов ИИ не помнит, поэтому пиши каждый целиком.')];
}

// ---------- личные уведомления ----------

const switchRow = (title, text, on, save) => h('button.row', { role: 'switch', 'aria-checked': String(on), onclick: async (e) => {
  const b = e.currentTarget;
  if (b.disabled) return;
  b.disabled = true;
  b.setAttribute('aria-checked', String(!on));
  await save();
  b.disabled = false;
} }, h('span', title, text && h('small', text)), h('span.switch'));

async function pageNotify() {
  const d = await page('notify'), q = S.data.quiet;
  // Сервер присылает все настройки заново, экран перерисовываем на месте.
  const save = (body) => async () => {
    try {
      const r = S.pages.notify = await api('notify', body);
      buzz();
      if (r.noDM) toast('Включено, но сообщения не дойдут: открой личку с ботом и нажми «Старт».', 'warning');
    } catch (e) { toast(e.message, 'error'); }
    if (S.sub === 'notify') await render();
  };
  return [
    h('div.list', switchRow('Напоминать мне в личку', 'О дедлайнах группы. В чате группы ничего не меняется', d.on, save({ on: !d.on }))),
    d.on && h('section', h('h2.title.bar', 'За сколько'), h('div.quick.marks', d.marks.map((m) => h('button', { 'aria-pressed': String(m.on), onclick: save({ mark: m.key, set: !m.on }) }, m.title))),
      q && h('p.note.bar', 'Ночью (' + q + ') бот пишет только за 3 часа и за час, остальное придёт утром.')),
    d.on && h('section', h('h2.title.bar', 'Предметы'), h('div.list', switchRow('Все предметы', 'И новые, когда появятся', d.all, save({ all: !d.all })),
      !d.all && d.subjects.map((s) => switchRow(s.title, '', s.on, save({ subject: s.name, set: !s.on })))),
      !d.all && !d.subjects.some((s) => s.on) && h('p.warn', 'Не выбран ни один предмет, напоминаний не будет.')),
    d.pulse.length > 0 && h('section', h('h2.title.bar', 'Отметка на парах'),
      h('div.list', d.pulse.map((k) => switchRow(k.title, k.text, k.on, save({ pulse: k.id, set: !k.on })))),
      h('p.note.bar', 'Бот смотрит в «Пульс» во время пар. Сам он никого не отмечает.')),
    h('p.note.bar', 'О личных дедлайнах бот напоминает всегда, по всем пяти отметкам. О работах с меткой «Сдать лично» и о закрытых у тебя не напоминает.'),
  ];
}

function pageOwn() {
  const own = [...futureDeadlines(), ...futureDeadlines(true)].filter((d) => d.personal);
  return [own.length ? h('div.list', own.map((d) => deadlineRow(d, true))) : empty('Личных дедлайнов нет', 'Добавь то, о чём напомнить только тебе. Другие этого не увидят.'),
    h('section', h('button.btn', { onclick: addSheet }, 'Добавить свой'))];
}

function pageAbout() {
  const q = S.data.quiet, all = !(S.data.muted || []).length;
  return [h('div.panel.rich', 'Бот следит за СДО и расписанием группы ' + (S.data.group || '') + ' и пишет в общий чат о новых заданиях, переносах сроков и изменениях пар ' + schedSpan() + '.\n\nО дедлайнах он напоминает заранее: ' + S.data.marks.map((m) => m.title.toLowerCase()).join(', ') + '. Полоска под дедлайном показывает, какие из этих отметок уже прошли. О зачётах и экзаменах – ' + S.data.examWhen + '.'
    + (all ? '' : '\n\nЧасть сообщений в группу владелец бота выключил.')
    + (q ? '\n\nС ' + q.replace('–', ' до ') + ' бот в группе молчит.' + (S.data.night ? ' Исключение — напоминания за ' + S.data.night + '.' : '') : '')),
  h('section', h('h2.title.bar', 'Команды в чате'), h('div.list', [['/deadlines', 'дедлайны'], ['/today, /tomorrow', 'пары на день'], ['/week, /nextweek', 'пары на неделю'], ['/exams', 'зачёты и экзамены'], ['/add, /manual', 'личные дедлайны'], ['/notify', 'что присылать в личку'], ['/files', 'домашка и материалы'], ['/rules', 'что сдавать лично, а что из дома'], ['/chatid, /myid', 'номера для настройки']]
    .map(([a, b]) => h('div.row', h('span', a), h('span.v', b)))))];
}

// ---------- архив семестров ----------

const semesterInfo = (s) => [count(s.files.length, 'файл', 'файла', 'файлов'), count(s.deadlines.length, 'дедлайн', 'дедлайна', 'дедлайнов')].join(' · ');
const semesterRows = (list) => h('div.list', list.map((s) => h('button.row', { onclick: () => openSub('semester', { title: s.title, id: s.id }) }, h('span', s.title, h('small', semesterInfo(s))), icon('right', 18))));

async function pageSemesters() {
  const { list } = await page('semesters');
  return list.length ? semesterRows(list) : empty('Архив пуст', 'Сюда попадают файлы и дедлайны прошлых семестров.');
}

async function pageSemester() {
  const s = (await page('semesters')).list.find((x) => x.id === S.arg.id);
  if (!s) return empty('Не нашёл семестр', 'Возможно, его вернули из архива.');
  const by = (list, key) => { const m = new Map(); for (const x of list) m.set(x[key], [...(m.get(x[key]) || []), x]); return [...m].sort(([a], [b]) => a.localeCompare(b, 'ru')); };
  const back = () => openSheet(h('h2', { id: 'sheet-title' }, 'Вернуть семестр из архива?'), h('p.sub', 'Файлы снова появятся во вкладке «Файлы» и займут место из общего лимита.'), h('p.err', { role: 'alert' }),
    h('button.btn', { onclick: (e) => act(e.currentTarget, async () => {
      const r = await api('semesters/' + s.id + '/return', {});
      forgetFiles(); S.pages.semesters = r;
      closeSheet(); toast('Семестр вернулся из архива', 'success'); goBack();
    }) }, 'Вернуть'), h('button.btn.plain', { onclick: closeSheet }, 'Оставить в архиве'));
  const part = (title, rows) => rows.length > 0 && h('section', h('h2.title.bar', title), rows);
  return [h('p.note.bar', 'В архиве с ' + dm(keyOf(s.at)) + ' ' + keyOf(s.at).slice(0, 4)),
    part('Файлы', by(s.files, 'subject').map(([t, list]) => h('div.group', h('h2', t, h('span.num', String(list.length))), h('div.list', list.map(fileRow))))),
    part('Дедлайны', by(s.deadlines, 'course').map(([t, list]) => h('div.group', h('h2', t || 'Без предмета', h('span.num', String(list.length))), h('div.list', list.map((d) =>
      h('div.row', h('span', maybeLink(d.url, d.name), h('small', dm(keyOf(d.time)) + ', ' + clockOf(d.time)))))))) ),
    S.data.user.admin && h('section', h('button.btn.plain', { onclick: back }, 'Вернуть из архива'))];
}

async function pageNewSemester() {
  const { next, list } = await page('semesters'), n = next.files + next.deadlines;
  return [
    h('div.panel', n ? [h('p', 'Уйдут в архив: ', h('b', count(next.files, 'файл', 'файла', 'файлов') + ' и ' + count(next.deadlines, 'прошедший дедлайн', 'прошедших дедлайна', 'прошедших дедлайнов')), '.'),
      h('p.note', 'Ничего не удалится: группа сможет скачать файлы из архива, а ты – вернуть всё обратно. Личные и будущие дедлайны останутся на месте.'),
      h('form.newsem', { onsubmit: (e) => {
        e.preventDefault();
        const f = e.currentTarget, title = f.elements.title.value;
        act(f.querySelector('.btn'), async () => {
          const r = await api('semesters', { title });
          forgetFiles(); S.pages.semesters = r;
          toast('Готово: «' + r.list[0].title + '» в архиве', 'success'); await render();
        });
      } }, h('label.field', h('span', 'Как назвать в архиве'), h('input', { name: 'title', required: true, maxlength: 60, value: next.title, autocomplete: 'off' })),
      h('p.err', { role: 'alert' }), h('button.btn', { type: 'submit' }, 'Убрать в архив'))]
      : [h('p', h('b', 'Пока нечего убирать')), h('p.note', 'Файлов и прошедших дедлайнов нет.')]),
    list.length > 0 && h('section', h('h2.title.bar', 'Архив'), semesterRows(list)),
  ];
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
  const bad = [...new Set(groups.flatMap((g) => g.rows).filter((r) => r.tone === 'bad').map((r) => cap(r.label.split(' · ')[0])))];
  return [h('p.health' + (bad.length ? '.bad' : ''), { role: 'status' }, h('b', bad.length ? 'Нужно внимание' : 'Всё в порядке'), bad.length > 0 && h('span', bad.join(', '))),
    groups.map((g) => h('div.group', h('h2', g.title), h('div.list', g.rows.map((r) => h('div.row' + (r.value.length > 34 ? '.stack' : ''), h('span', r.label), h('span.v.num' + (r.tone ? '.' + r.tone : ''), r.value)))))),
    h('section', h('button.btn.plain', { onclick: () => { S.pages = {}; render(); } }, 'Обновить'))];
}

async function pageSettings() {
  const d = await page('settings');
  // save меняет что-то одно: сервер присылает все настройки заново.
  const save = async (body) => {
    try { S.pages.settings = await api('settings', body); } catch (e) { toast(e.message, 'error'); await render(); return false; }
    buzz();
    await refresh();
    return true;
  };
  const toggle = (title, text, on, body) => switchRow(title, text, on, () => save(body));
  const time = (name, value) => h('input', { type: 'time', name, required: true, value, 'aria-label': name === 'from' ? 'Начало тихих часов' : 'Конец тихих часов' });
  const hours = h('form.hours', { onsubmit: (e) => {
    e.preventDefault();
    const f = e.currentTarget.elements;
    act(e.currentTarget.querySelector('.btn'), async () => { if (await save({ quiet: f.from.value + '-' + f.to.value })) toast('Тихие часы сохранены', 'success'); });
  } }, h('div.two.even', h('label.field', h('span', 'Не писать с'), time('from', d.from)), h('label.field', h('span', 'до'), time('to', d.to))), h('button.btn.plain', { type: 'submit' }, 'Сохранить время'));
  const donate = h('form.hours', { onsubmit: (e) => {
    e.preventDefault();
    const link = e.currentTarget.elements.donate.value;
    act(e.currentTarget.querySelector('.btn'), async () => { // ошибку показываем под полем, чтобы ссылку можно было поправить
      S.pages.settings = await api('settings', { donate: link });
      toast(S.pages.settings.donate ? 'Ссылка сохранена' : 'Кнопка убрана', 'success'); await refresh();
    });
  } }, h('label.field', h('span', 'Ссылка на твою страницу'), h('input', { name: 'donate', inputmode: 'url', autocomplete: 'off', autocapitalize: 'off', spellcheck: 'false', maxlength: 300, placeholder: 'boosty.to/имя', value: d.donate || '' })),
  h('p.err', { role: 'alert' }), h('button.btn.plain', { type: 'submit' }, 'Сохранить ссылку'));
  const roleName = (id) => d.roles.find((r) => r.id === id)?.title;
  // Выбор роли. Староста один: предупреждаем, если роль перейдёт от другого человека.
  const rolePick = (p, choose) => {
    const note = h('p.note'), head = d.editors.find((x) => x.role === 'head' && x.id !== p.id);
    const say = (role) => { note.textContent = role === 'head' ? 'Опрос о сдаче работ будет приходить этому человеку.' + (head ? ' Сейчас староста: ' + (head.name || 'ID ' + head.id) + '. Там роль снимется, а права останутся.' : '') : ''; };
    say(p.role);
    return [h('div.choices', { role: 'group', 'aria-label': 'Роль' }, d.roles.map((r) => h('button', { type: 'button', 'aria-pressed': String(r.id === p.role), onclick: (e) => { choose(r.id); pressed(e); say(r.id); } }, r.title))), note];
  };
  const personSheet = (p) => {
    let role = p.role;
    openSheet(h('h2', { id: 'sheet-title' }, p.name || 'Без имени'), h('p.sub', 'Может добавлять файлы и общие дедлайны и указывать, как сдавать работы. Права у всех ролей одинаковые.'),
    rolePick(p, (r) => { role = r; }),
    h('p.note', 'Telegram ID: ' + p.id), h('p.err', { role: 'alert' }),
    h('button.btn', { onclick: (e) => act(e.currentTarget, async () => {
      if (!role) throw new Error('Выбери роль.');
      S.pages.settings = await api('settings', { who: p.id, role });
      closeSheet(); toast(roleName(role) + ': ' + (p.name || p.id), 'success'); await refresh();
    }) }, 'Сохранить роль'),
    h('button.btn.danger', { onclick: (e) => act(e.currentTarget, async () => { if (await save({ drop: p.id })) { closeSheet(); toast('Права убраны', 'success'); } }) }, 'Убрать права'),
    h('button.btn.plain', { onclick: closeSheet }, 'Закрыть'));
  };
  const person = (p) => h('button.row', { onclick: () => personSheet(p) }, h('span', p.name || 'Нет в чате группы', h('small', (roleName(p.role) || 'Роль не выбрана') + ' · ID ' + p.id)), icon('right', 18));
  let newRole;
  const add = () => { newRole = ''; openSheet(h('form', { onsubmit: (e) => {
    e.preventDefault();
    const box = e.currentTarget.elements.id;
    act(e.currentTarget.querySelector('.btn'), async () => {
      if (!newRole) throw new Error('Выбери роль.');
      S.pages.settings = await api('settings', { add: box.value, role: newRole });
      closeSheet(); toast('Права выданы', 'success'); await refresh();
    });
  } }, h('h2', { id: 'sheet-title' }, 'Староста или зам'), h('p.sub', 'Сможет добавлять домашку и общие дедлайны и указывать, как сдавать работы.'),
  rolePick({ id: 0 }, (r) => { newRole = r; }),
  d.suggest.length > 0 && [h('p.note', 'Админы группы:'), h('div.quick', d.suggest.map((p) => h('button', { type: 'button', onclick: (e) => { e.currentTarget.form.elements.id.value = p.id; buzz(); } }, p.name || String(p.id))))],
  h('label.field', h('span', 'Telegram ID'), h('input', { name: 'id', required: true, inputmode: 'numeric', autocomplete: 'off', placeholder: '123456789' })),
  h('p.note', 'Человек узнаёт свой ID командой /myid у бота или внизу вкладки «Ещё».'), h('p.err', { role: 'alert' }), h('button.btn', { type: 'submit' }, 'Выдать права'))); };
  // Кнопки: marks — включить и выключить каждую, pick — выбрать одну.
  const marks = (list, key) => h('div.quick.marks', list.map((m) => h('button', { 'aria-pressed': String(m.on), onclick: () => save({ [key]: m.key, set: !m.on }) }, m.title)));
  const pick = (title, c, text, body) => h('div.option', { role: 'group', 'aria-label': title }, h('p', title), h('div.quick.marks', c.options.map((v) => h('button', { 'aria-pressed': String(v === c.value), onclick: () => v !== c.value && save(body(v)) }, text(v)))));
  const kind = (k) => toggle(k.title, k.text, k.on, { kinds: { [k.id]: !k.on } });
  const on = (id) => d.kinds.some((k) => k.id === id && k.on);
  const options = {
    remind: () => h('div.option', { role: 'group', 'aria-label': 'За сколько напоминать о дедлайнах' }, h('p', 'За сколько напоминать'), marks(d.marks, 'mark')),
    exams: () => [h('div.option', { role: 'group', 'aria-label': 'За сколько напоминать о зачётах и экзаменах' }, h('p', 'За сколько напоминать'), marks(d.examMarks, 'examMark')),
      pick('Не раньше', d.examHour, (v) => v + ':00', (v) => ({ examHour: v }))],
    schedule: () => pick('На сколько дней вперёд', d.scheduleDays, (v) => ({ 1: 'Сегодня', 2: 'И завтра' }[v] || count(v, 'день', 'дня', 'дней')), (v) => ({ scheduleDays: v })),
  };
  return [
    h('section', h('h2.title.bar', 'Что писать в группу'), h('div.list', d.kinds.map((k) => [kind(k), on(k.id) && options[k.id] && options[k.id]()]))),
    h('section', h('h2.title.bar', 'Тихие часы'), h('div.list', toggle('Не писать ночью', 'Отложенное придёт утром', d.quietOn, { quiet: d.quietOn ? 'off' : '23:00-08:00' }), d.quietOn && hours,
      d.quietOn && toggle('Срочные напоминания ночью', 'За 3 часа и за час, в чат группы', d.night, { night: !d.night }))),
    h('section', h('h2.title.bar', 'Что писать мне в личку'), h('div.list', d.owner.map(kind)), h('p.note.bar', 'Выключенное остаётся в ленте событий. О потере доступа к СДО и ошибках бот пишет всегда.')),
    d.ai && h('section', h('h2.title.bar', 'ИИ'), h('div.list', toggle('Отвечать с помощью ИИ', 'Вопросы, поддержка и дедлайны обычным текстом', d.ai.on, { ai: !d.ai.on }),
      d.ai.on && d.ai.limits.map((l) => pick(l.title, l.choice, String, (v) => ({ limit: l.key, value: v }))))),
    h('section', h('h2.title.bar', 'Староста и замы'), h('div.list', d.editors.map(person), h('button.row', { onclick: add }, h('span.link', 'Добавить человека'))),
      !d.editors.some((p) => p.role === 'head') && h('p.note.bar', 'Староста не выбран, поэтому опрос о сдаче работ придёт тебе.')),
    h('section', h('h2.title.bar', 'Поддержка автора'), h('div.list', donate),
      h('p.note.bar', d.donate ? 'Кнопку «Поддержать автора» видят все во вкладке «Ещё». Чтобы её убрать, сотри ссылку и сохрани.' : 'Когда впишешь ссылку на Boosty, во вкладке «Ещё» у всех появится кнопка «Поддержать автора».')),
    h('section', d.changed && h('button.btn.plain', { onclick: () => openSheet(h('h2', { id: 'sheet-title' }, 'Сбросить настройки?'), h('p.sub', 'Всё, что ты поменял на этом экране, вернётся к обычному. Староста и замы, тихие часы и лимит ИИ на группу снова возьмутся из .env, а роли нужно будет выбрать заново. Ссылка на Boosty сотрётся.'), h('p.err', { role: 'alert' }),
      h('button.btn', { onclick: (e) => act(e.currentTarget, async () => { if (await save({ reset: true })) { closeSheet(); toast('Настройки сброшены', 'success'); } }) }, 'Сбросить'),
      h('button.btn.plain', { onclick: closeSheet }, 'Оставить как есть')) }, 'Сбросить настройки'),
    h('p.empty', 'Действует сразу, перезапускать бота не нужно.')),
  ];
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
      await refresh(false);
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

// ---------- поддержка и предложка ----------

const IDEA = { new: 'на рассмотрении', plan: 'в планах', done: 'сделано', no: 'отклонено' };
const votes = (n) => count(n, 'голос', 'голоса', 'голосов');
const msgLine = (m) => m.text || (m.sticker ? ((m.emoji || '') + ' Стикер').trim() : 'Скриншот');
const ticketName = (t) => (t.kind === 'idea' ? 'Идея №' : 'Вопрос №') + t.num;
const ticketState = (t, owner) => ticketStage(t, owner) + (t.deleted ? ' · удалено автором' : '');
const ticketStage = (t, owner) => (t.kind === 'idea' ? IDEA[t.status] + (t.poll ? ' · ' + votes(t.votes || 0) : '') : t.status === 'closed' ? 'закрыт' : t.wait ? (owner ? 'ждёт ответа' : 'ждёт владельца') : t.msgs[t.msgs.length - 1].from === 'user' ? 'ИИ думает…' : owner ? 'отвечено' : 'есть ответ');
// Длинная переписка открывается с конца.
const openTicket = (t, owner) => openSub('ticket', { title: ticketName(t), id: t.id, owner }).then(() => scrollTo(0, document.body.scrollHeight));
const num = (n) => n > 0 && h('span.num.cnt', { 'aria-label': 'новых: ' + n }, String(n));

const ticketRow = (t, owner) => h('button.row', { onclick: () => openTicket(t, owner) },
  h('span', h('span.two-lines', msgLine(t.msgs[0])), h('small', [owner && (t.author || 'аноним'), cap(ticketState(t, owner)), stamp(t.updated)].filter(Boolean).join(' · '))),
  (owner ? t.wait : t.unread) && h('span.dot', { role: 'img', 'aria-label': owner ? 'ждёт ответа' : 'новый ответ' }), icon('right', 18));

// ---------- скриншоты ----------

// Уменьшаем на телефоне: так быстрее отправляется, а текст на снимке ещё читается.
const SHOT_SIDE = 1600;
async function shrink(file) {
  let pic;
  try { pic = await createImageBitmap(file); } catch { throw new Error('Не получилось открыть картинку. Подойдёт JPG или PNG.'); }
  const k = Math.min(1, SHOT_SIDE / Math.max(pic.width, pic.height)), c = h('canvas', { width: Math.round(pic.width * k), height: Math.round(pic.height * k) });
  const g = c.getContext('2d');
  g.fillStyle = '#fff'; // у прозрачных PNG
  g.fillRect(0, 0, c.width, c.height);
  g.drawImage(pic, 0, 0, c.width, c.height);
  pic.close();
  return c.toDataURL('image/jpeg', 0.85);
}

// shotPicker — кнопка «Приложить скриншот» с предпросмотром. base64() — выбранная картинка для запроса. more — кнопка рядом.
function shotPicker(more) {
  let data = '';
  const box = h('div.pick'), err = h('p.err', { role: 'alert' });
  const file = h('input', { type: 'file', accept: 'image/*', hidden: true, onchange: async () => {
    const f = file.files[0];
    file.value = '';
    if (!f) return;
    err.textContent = '';
    try { data = await shrink(f); } catch (e) { err.textContent = e.message; }
    draw();
  } });
  const clear = () => { data = ''; draw(); };
  const draw = () => box.replaceChildren(...(data ? [h('img', { src: data, alt: 'Выбранный скриншот' }), h('button', { type: 'button', onclick: clear }, 'Убрать')]
    : [h('button', { type: 'button', onclick: () => file.click() }, icon('photo', 20), 'Приложить скриншот'), more].filter(Boolean)));
  draw();
  return { el: h('div', box, file, err), base64: () => data.slice(data.indexOf(',') + 1), clear, set: (d) => { data = d; draw(); }, get: () => data };
}

// Картинки из переписки: загружаются по одной с подписью Telegram, поэтому обычная ссылка в <img> не подойдёт.
const shots = new Map();
function loadShot(id, i) {
  const key = id + '/' + i;
  if (!shots.has(key)) {
    shots.set(key, fetch('api/tickets/' + id + '/photo/' + i, { headers: { Authorization: 'tma ' + initData } }).then(async (r) => {
      if (!r.ok) throw new Error();
      return URL.createObjectURL(await r.blob());
    }));
    shots.get(key).then((url) => shots.set(key, url), () => shots.delete(key));
  }
  return shots.get(key);
}
function shot(id, i) {
  const img = h('img', { alt: 'Скриншот' }), got = loadShot(id, i);
  const el = h('button.shot', { 'aria-label': 'Открыть скриншот', onclick: () => img.src && openSheet(h('h2', { id: 'sheet-title' }, 'Скриншот'), h('img.full', { src: img.src, alt: 'Скриншот' })) }, img);
  if (typeof got === 'string') img.src = got; // уже загружали: без мигания
  else got.then((url) => { img.src = url; }, () => el.replaceChildren('Скриншот не загрузился'));
  return el;
}

// Стикер в переписке. Анимированный видно неподвижным, а если картинки нет, остаётся его эмодзи.
function sticker(id, i, m) {
  const name = msgLine(m), el = h('div.sticker', { role: 'img', 'aria-label': name });
  const none = () => el.replaceChildren(m.emoji || name);
  if (!m.photo) { none(); return el; }
  const img = h('img', { alt: '' }), got = loadShot(id, i);
  el.append(img);
  if (typeof got === 'string') img.src = got;
  else got.then((url) => { img.src = url; }, none);
  return el;
}

// Стикеры отправляют в личке с ботом: набора стикеров у приложения нет, Telegram его не даёт.
const stickerSheet = (id, unsent) => openSheet(h('h2', { id: 'sheet-title' }, 'Отправить стикер'),
  h('p.sub', 'Бот напишет тебе в личку. Ответь на его сообщение стикером, и он появится в этой переписке.' + (unsent ? ' Приложение закроется, а недописанное сообщение пропадёт: лучше сначала отправь его.' : '')),
  h('p.err', { role: 'alert' }),
  h('button.btn', { onclick: (e) => act(e.currentTarget, async () => {
    await api('tickets/' + id + '/sticker', {});
    closeSheet();
    if (S.data.bot && atLeast('6.1')) { tg.openTelegramLink('https://t.me/' + S.data.bot); tg.close(); } else toast('Бот ждёт стикер в личке', 'success');
  }) }, 'Перейти в чат'),
  h('button.btn.plain', { onclick: closeSheet }, 'Отмена'));

async function ticketsPage(kind, button, none, middle) {
  const { mine } = await page('tickets'), list = mine.filter((t) => t.kind === kind);
  return [h('button.btn', { onclick: () => askSheet(kind) }, button), middle,
    list.length ? h('section', h('h2.title.bar', kind === 'idea' ? 'Твои идеи' : 'Твои вопросы'), h('div.list', list.map((t) => ticketRow(t)))) : empty(...none)];
}
function pageSupport() { return ticketsPage('support', 'Задать вопрос', ['Вопросов пока нет', 'Если в боте что-то непонятно или сломалось, напиши сюда.']); }
async function pageIdeas() {
  let list = [];
  try { list = (await page('polls')).polls; } catch {} // голосуют только участники группы, остальным раздел не показываем
  return ticketsPage('idea', 'Предложить идею', ['Своих идей пока нет', 'Расскажи, чего не хватает. Прочитает владелец бота.'],
    list.length > 0 && h('section', h('h2.title.bar', 'Голосование группы'), h('div.list', list.map(pollRow))));
}
const pollRow = (p) => h('div.row.poll', h('span', p.text, p.status === 'plan' && h('small', 'Уже в планах')),
  h('button.vote', { 'aria-pressed': String(!!p.voted), 'aria-label': (p.voted ? 'Снять голос' : 'Поддержать') + ', ' + votes(p.votes), onclick: async (e) => {
    const b = e.currentTarget;
    if (b.disabled) return;
    b.disabled = true;
    try {
      Object.assign(p, await api('polls/' + p.id + '/vote', {}));
      buzz();
      b.closest('.poll').replaceWith(pollRow(p)); // порядок не меняем, чтобы строка не убежала из-под пальца
    } catch (err) { toast(err.message, 'error'); b.disabled = false; }
  } }, icon('up', 18), h('span.num', String(p.votes))));

async function pageInbox() {
  const { all } = await page('tickets'), wait = all.filter((t) => t.wait), rest = all.filter((t) => !t.wait && !t.archived), old = all.filter((t) => t.archived).length;
  if (!all.length) return empty('Пока пусто', 'Здесь появятся вопросы в поддержку и идеи.');
  return [wait.length ? ticketPart('Ждут тебя', wait) : h('p.note.bar', 'Всё разобрано, новых обращений нет.'), byKind(rest),
    old > 0 && h('section', h('div.list', h('button.row', { onclick: () => openSub('archive') }, h('span', 'Архив', h('small', PAGES.archive[1])), h('span.num', String(old)), icon('right', 18))))];
}
const ticketPart = (title, list) => list.length > 0 && h('section', h('h2.title.bar', title), h('div.list', list.map((t) => ticketRow(t, true))));
const byKind = (list) => [ticketPart('Идеи', list.filter((t) => t.kind === 'idea')), ticketPart('Вопросы', list.filter((t) => t.kind === 'support'))];

async function pageArchive() {
  const list = (await page('tickets')).all.filter((t) => t.archived);
  return list.length ? byKind(list) : empty('Архив пуст', 'Сюда попадают обращения, которые ты убрал сам или удалили авторы.');
}

const textArea = (label, placeholder, max) => h('label.field', h('span', label), h('textarea', { name: 'text', rows: 4, maxlength: max, placeholder }));

async function askSheet(kind) {
  let info;
  try { info = await page('tickets'); } catch (e) { toast(e.message, 'error'); return; }
  const idea = kind === 'idea';
  let anon = false;
  const who = h('small'), say = () => { who.textContent = anon ? 'Имя не покажем, но ответ до тебя дойдёт' : 'Владелец увидит твоё имя'; };
  say();
  const pick = shotPicker();
  openSheet(h('form', { onsubmit: (e) => {
    e.preventDefault();
    const f = e.currentTarget;
    act(f.querySelector('.btn'), async () => {
      const t = await api('tickets', { kind, anon, text: f.elements.text.value, photo: pick.base64() });
      closeSheet();
      delete S.pages.tickets;
      if (idea) { toast('Идея отправлена, спасибо!', 'success'); await render(); return; }
      buzz('success');
      openTicket(t);
    });
  } },
  h('h2', { id: 'sheet-title' }, idea ? 'Предложить идею' : 'Вопрос о боте'),
  h('p.sub', idea ? 'Прочитает только владелец бота. Удачную идею он может вынести на голосование группы, без твоего имени.' : info.ai ? 'Сначала ответит ИИ: текст вопроса уйдёт внешнему сервису, без имени. Не поможет – позовёшь владельца бота. Переписку он видит.' : 'Ответит владелец бота.'),
  textArea(idea ? 'Что добавить или изменить' : 'Что случилось или непонятно', idea ? 'Например, напоминание перед первой парой' : 'Например, не приходят напоминания', info.maxText), pick.el,
  idea && h('div.list.in', h('button.row', { type: 'button', role: 'switch', 'aria-checked': 'false', onclick: (e) => { anon = !anon; e.currentTarget.setAttribute('aria-checked', String(anon)); say(); buzz(); } }, h('span', 'Анонимно', who), h('span.switch'))),
  !idea && h('p.note', (info.ai ? 'Скриншоты ИИ не видит, вопрос с ними сразу уйдёт владельцу. ' : '') + 'Пароли и cookie сюда не пиши.'),
  h('p.err', { role: 'alert' }), h('button.btn', { type: 'submit' }, 'Отправить')));
}

const ticketOf = (info, { id, owner }) => (owner ? info.all : info.mine).find((x) => x.id === id);

async function pageTicket() {
  const arg = S.arg, { id, owner } = arg, info = await page('tickets');
  if (!ticketOf(info, arg)) return empty('Не нашёл обращение', 'Возможно, его уже убрали из истории.');
  const own = owner ? 'owner' : 'user', top = h('div'), bottom = h('div.after');

  // send отправляет действие и сразу показывает результат, не дожидаясь следующей проверки.
  const send = (path, body = {}) => async () => {
    const r = await api('tickets/' + id + '/' + path, { ...body, owner }), was = S.pages.tickets || info;
    const put = (list) => list.map((x) => (x.id === id ? { ...x, ...r, wait: r.wait, status: r.status, archived: r.archived, poll: r.poll, votes: r.votes, unread: false } : x));
    setTickets({ ...was, rev: '', mine: put(was.mine), all: put(was.all) }); // без версии: следующая проверка возьмёт всё заново
    if (r.noDM) toast('Ответ сохранён. В личку не дошёл, автор увидит его в приложении.', 'warning');
    else buzz('success');
    draw();
  };
  // Из архива и в архив: обращение уходит из списка, поэтому возвращаемся к нему.
  const shelve = (path, text) => async () => { await send(path)(); toast(text, 'success'); goBack(); };
  const confirmDelete = () => openSheet(h('h2', { id: 'sheet-title' }, 'Удалить обращение?'), h('p.sub', 'У тебя оно исчезнет вместе с перепиской. У владельца бота переписка останется в архиве.'), h('p.err', { role: 'alert' }),
    h('button.btn', { onclick: (e) => act(e.currentTarget, async () => {
      await api('tickets/' + id + '/delete', {});
      const was = S.pages.tickets || info;
      setTickets({ ...was, rev: '', mine: was.mine.filter((x) => x.id !== id), all: was.all.map((x) => (x.id === id ? { ...x, wait: false, archived: true, deleted: true } : x)) });
      closeSheet(); toast('Обращение удалено', 'success'); goBack();
    }) }, 'Удалить'),
    h('button.btn.plain', { onclick: closeSheet }, 'Оставить'));
  const button = (text, path, body) => h('button.btn.plain', { onclick: (e) => act(e.currentTarget, send(path, body)) }, text);
  // Группа видит только то, что здесь написано: лишнее можно убрать.
  const publish = (t) => openSheet(h('form', { onsubmit: (e) => {
    e.preventDefault();
    const text = e.currentTarget.elements.text.value;
    act(e.currentTarget.querySelector('.btn'), async () => { await send('publish', { text })(); delete S.pages.polls; closeSheet(); toast('Опубликовано', 'success'); });
  } }, h('h2', { id: 'sheet-title' }, 'Вынести на голосование'), h('p.sub', 'Бот напишет в группу. Имени автора там не будет, но проверь, что его не выдаёт сам текст.'),
  h('label.field', h('span', 'Что увидит группа'), h('textarea', { name: 'text', required: true, rows: 5, maxlength: 600 }, t.msgs[0].text)), h('p.err', { role: 'alert' }), h('button.btn', { type: 'submit' }, 'Опубликовать')));
  const pick = shotPicker(h('button', { type: 'button', onclick: () => stickerSheet(id, form.elements.text.value.trim() || pick.get()) }, icon('sticker', 20), 'Стикер'));
  const form = h('form.talk-form', { onsubmit: (e) => {
    e.preventDefault();
    const box = form.elements.text, text = box.value, photo = pick.base64(), was = pick.get();
    act(form.querySelector('.btn'), async () => {
      box.value = ''; pick.clear();
      try { await send('reply', { text, photo })(); } catch (err) { box.value ||= text; if (was) pick.set(was); throw err; }
    });
  } }, textArea(owner ? 'Ответ автору' : 'Написать ещё', '', info.maxText), pick.el, h('p.err', { role: 'alert' }), h('button.btn', { type: 'submit' }, 'Отправить'));

  // draw меняет только переписку и кнопки: поле с недописанным текстом и клавиатура остаются как были.
  const draw = arg.draw = () => {
    const t = ticketOf(S.pages.tickets || info, arg);
    if (!t) return;
    if (!owner) readNews(t);
    if (!owner && t.unread) { // ответ на экране — больше не новый
      t.unread = false;
      S.data.unread = Math.max(0, S.data.unread - 1);
      api('tickets/' + id + '/seen', {}).catch(() => {});
      drawTabs();
    }
    const WHO = { user: owner ? t.author || 'Аноним' : 'Ты', ai: 'ИИ', owner: owner ? 'Ты' : 'Владелец бота' };
    const open = t.kind === 'support' && t.status !== 'closed', last = t.msgs[t.msgs.length - 1];
    form.hidden = !!t.deleted;
    const y = form.isConnected ? form.getBoundingClientRect().top : Infinity;
    top.replaceChildren(...[
      h('p.note.bar', { role: 'status' }, cap(ticketState(t, owner))),
      h('div.talk', t.msgs.map((m, i) => h('article.msg' + (m.from === own ? '.own' : ''), h('small', WHO[m.from] + ' · ' + stamp(m.at)), m.sticker ? sticker(id, i, m) : m.photo && shot(id, i), m.text && h('p', m.text)))),
      !owner && open && last.from === 'ai' && !t.human && h('p.note.bar', 'ИИ может ошибаться. Если не помогло, позови владельца бота.'),
      owner && t.kind === 'idea' && h('div.seg', [['plan', 'В планы'], ['done', 'Сделано'], ['no', 'Отклонить']].map(([s, x]) =>
        h('button', { 'aria-pressed': String(t.status === s), onclick: (e) => act(e.currentTarget, send('status', { status: s })) }, x))),
    ].filter(Boolean));
    bottom.replaceChildren(...[
      open && !owner && !t.wait && info.ai && !t.human && button('Позвать человека', 'human'),
      open && button(owner ? 'Закрыть вопрос' : 'Помогло, закрыть', 'status', { status: 'closed' }),
      owner && t.kind === 'idea' && !t.deleted && (t.poll
        ? h('button.btn.plain', { onclick: (e) => act(e.currentTarget, async () => { await send('unpublish')(); delete S.pages.polls; }) }, 'Закончить голосование')
        : h('button.btn.plain', { onclick: () => publish(t) }, 'Вынести на голосование')),
      owner && h('button.btn.plain', { onclick: (e) => act(e.currentTarget, t.archived ? shelve('restore', 'Вернул из архива') : shelve('archive', 'Убрал в архив')) }, t.archived ? 'Вернуть из архива' : 'В архив'),
      !owner && h('button.btn.danger', { onclick: confirmDelete }, t.kind === 'idea' ? 'Удалить идею' : 'Удалить вопрос'),
    ].filter(Boolean));
    // Новое сообщение не сдвигает поле ввода, если оно на экране.
    if (y < innerHeight) scrollBy(0, form.getBoundingClientRect().top - y);
  };
  draw();
  return h('div.ticket', top, form, bottom);
}

// setTickets запоминает список обращений и обновляет счётчики.
function setTickets(info) {
  S.pages.tickets = info;
  S.data.unread = info.mine.filter((t) => t.unread).length;
  S.data.inbox = info.all.filter((t) => t.wait).length;
  drawTabs();
}

// live проверяет, нет ли новых сообщений: на экранах обращений раз в 3 секунды, на остальных — раз в 10, ради счётчика и плашки об ответе.
const TICKET_PAGES = ['ticket', 'support', 'ideas', 'inbox', 'archive'];
let liveAt = 0, liveBusy = false;
async function live() {
  if (liveBusy || document.hidden || !S.data || Date.now() < liveAt) return;
  liveBusy = true;
  const had = S.pages.tickets;
  let pause = 10e3;
  try {
    const r = await api('tickets' + (had && had.rev ? '?rev=' + enc(had.rev) : ''));
    if (TICKET_PAGES.includes(S.sub)) pause = 0;
    if (!r.same && S.pages.tickets === had) { // иначе за это время список уже обновили
      const counts = () => S.data.unread + '/' + S.data.inbox, was = counts();
      setTickets(r);
      if (S.sub === 'ticket') S.arg.draw?.();
      else if (had && TICKET_PAGES.includes(S.sub) || S.tab === 'more' && !S.sub && counts() !== was) render();
    }
  } catch { pause = 15e3; } // нет связи: не долбим бота
  liveAt = Date.now() + pause;
  liveBusy = false;
}

// ---------- плашка об ответе ----------

// Бот пишет об ответе и в личку, и тогда сервер считает его прочитанным. Поэтому, что человек уже видел именно
// в приложении, помнит само устройство: по каждому обращению — время последнего ответа, статус идеи и голосование.
const NEWS = 'news', NO_NEWS = [0, 'new', false];
let known = null, newsTimer, newsId = 0;
try { const c = JSON.parse(localStorage.getItem(NEWS)); if (c.id === userId) known = c.list; } catch {}

// Ответ ИИ считаем новостью, только если его ещё не видели: в личке он приходит сразу на вопрос.
const newsMsg = (t) => t.msgs.findLast((m) => m.from === 'owner' || m.from === 'ai' && t.unread);
const newsOf = (t) => [newsMsg(t)?.at || 0, t.kind === 'idea' ? t.status : 'new', !!t.poll];
function saveKnown(list) {
  known = list;
  try { localStorage.setItem(NEWS, JSON.stringify({ id: userId, list })); } catch {}
}
function hideNews() { clearTimeout(newsTimer); newsId = 0; $('#news').classList.remove('show'); }
// readNews — обращение открыто, плашка о нём не нужна.
function readNews(t) {
  if (known) saveKnown({ ...known, [t.id]: newsOf(t) });
  if (newsId === t.id) hideNews();
}

function checkNews() {
  const info = S.pages.tickets;
  if (!info || document.hidden || $('#sheet').open) return; // шторку с недописанным текстом не перебиваем, покажем после неё
  const list = {}, fresh = [];
  let changed = !known;
  for (const t of info.mine) {
    const is = list[t.id] = newsOf(t), was = known ? known[t.id] || NO_NEWS : t.unread ? NO_NEWS : is; // первый запуск: о старых ответах молчим
    const reply = is[0] > was[0], state = is[1] !== was[1] || is[2] && !was[2];
    if (reply || state) fresh.push({ t, reply });
    changed ||= String(is) !== String(was) || !known[t.id];
  }
  if (changed) saveKnown(list);
  if (!fresh.length) return;
  showNews(fresh.reduce((a, b) => (b.t.updated > a.t.updated ? b : a)), fresh.length - 1);
}

function showNews({ t, reply }, more) {
  const m = reply && newsMsg(t);
  const title = m ? (m.from === 'ai' ? 'ИИ ответил' : 'Тебе ответили') + (t.kind === 'idea' ? ' в\u00a0предложке' : ' в\u00a0поддержке') : ticketName(t) + (t.poll ? ' на голосовании' : ': ' + ticketStage(t));
  newsId = t.id;
  $('#news').replaceChildren(
    h('button.open', { onclick: () => { hideNews(); openTicket(t); } }, h('b', title), h('span.two-lines', msgLine(m || t.msgs[0])), more > 0 && h('small', 'И ещё ' + count(more, 'обращение', 'обращения', 'обращений') + ' с новостями')),
    h('button.x', { 'aria-label': 'Скрыть', onclick: hideNews }, '×'));
  $('#news').classList.add('show');
  clearTimeout(newsTimer);
  newsTimer = setTimeout(hideNews, 12e3);
  buzz('success');
}

// ---------- что нового ----------

// Какую версию человек уже видел, помнит устройство. Кто открыл приложение впервые, список изменений не получает.
const RELEASE = 'release';
let seen = null, releaseBusy = false;
try {
  const of = (key) => { const c = JSON.parse(localStorage.getItem(key)); return c && c.id === userId ? c : null; };
  seen = of(RELEASE)?.version ?? (known || of(CACHE) ? '' : null); // '' – пользовался приложением, когда списка ещё не было
} catch {}

function saveSeen(v) {
  seen = v;
  try { localStorage.setItem(RELEASE, JSON.stringify({ id: userId, version: v })); } catch {}
}

// newer('1.10', '1.9') – по числам, а не по буквам.
function newer(a, b) {
  const x = a.split('.').map(Number), y = b.split('.').map(Number);
  for (let i = 0; i < Math.max(x.length, y.length); i++) if ((x[i] || 0) !== (y[i] || 0)) return (x[i] || 0) > (y[i] || 0);
  return false;
}

const releaseList = (r) => h('ul.news', [...r.items, ...(r.owner || [])].map((t) => h('li', t)));

// Показываем, только когда человек ничем не занят: не поверх шторки, раздела или начатого жеста.
async function checkRelease() {
  if (!S.fresh || releaseBusy || seen === S.data.version) return;
  if (seen === null) { saveSeen(S.data.version); return; }
  const free = () => !document.hidden && !$('#sheet').open && !S.sub && !drag && !newsId; // плашка об ответе важнее
  if (!free()) return;
  releaseBusy = true;
  try {
    const { list } = await api('releases');
    const fresh = seen ? list.filter((r) => newer(r.version, seen)) : list.slice(0, 1);
    if (!free()) return;
    saveSeen(S.data.version);
    if (fresh.length) {
      openSheet(h('h2', { id: 'sheet-title' }, 'Что нового'), h('p.sub', 'Бот обновился до версии ' + S.data.version),
        fresh.map((r) => [fresh.length > 1 && h('p.note.near', 'Версия ' + r.version), releaseList(r)]).flat(), h('button.btn', { onclick: closeSheet }, 'Понятно'));
      $('#sheet').scrollTop = 0; // длинный список браузер прокручивает к кнопке
    }
  } catch {} finally { releaseBusy = false; } // не загрузилось – попробуем при следующей проверке
}

async function pageReleases() {
  const { list } = await page('releases');
  return list.map((r) => h('section', h('h2.title.bar', 'Версия ' + r.version), h('div.panel', releaseList(r))));
}

// ---------- шторка и действия ----------

function openSheet(...kids) {
  const s = $('#sheet');
  s.replaceChildren(...kids.flat().filter(Boolean));
  pullReset();
  s.scrollTop = 0;
  if (!s.open) s.showModal();
  syncBack();
}
function closeSheet() { const s = $('#sheet'); if (s.open) s.close(); pullReset(); }

// act блокирует кнопку на время действия и показывает ошибку рядом с ней.
async function act(button, fn) {
  if (button.disabled) return;
  const err = button.parentElement.querySelector(':scope > .err'), text = button.textContent;
  button.disabled = true;
  button.textContent = 'Подожди…';
  if (err) err.textContent = '';
  try { await fn(); } catch (e) {
    buzz('error');
    if (err) err.textContent = e.message; else toast(e.message);
  } finally { button.disabled = false; button.textContent = text; }
}

// ---------- навигация ----------

// Четвёртым идёт короткая подпись для нижней панели, если полная не помещается.
const TABS = [['today', 'Сегодня', viewToday], ['week', 'Расписание', viewWeek, 'Пары'], ['due', 'Дедлайны', viewDue], ['files', 'Файлы', viewFiles], ['exam', 'Сессия', viewExam], ['more', 'Ещё', viewMore]];

function drawTabs() {
  const nav = $('#tabs');
  if (!nav.childElementCount) { // панель создаём один раз, чтобы отметка вкладки ехала плавно
    nav.append(h('span.ind'), ...TABS.map(([id, t, , short]) => h('button', { onclick: () => go(id), 'aria-label': short && t }, icon(id), short || t, (id === 'due' || id === 'more') && h('span.cnt', { hidden: true }))));
    nav.hidden = false;
  }
  const hot = futureDeadlines().filter((d) => d.time - now() <= 86400).length, news = (S.data.unread || 0) + (S.data.inbox || 0);
  nav.querySelectorAll('.cnt').forEach((cnt, i) => { // по порядку вкладок: «Дедлайны», «Ещё»
    const [n, what] = [[hot, 'горит'], [news, 'новых']][i];
    cnt.hidden = !n;
    cnt.textContent = n;
    cnt.setAttribute('aria-label', what + ': ' + n);
  });
  nav.querySelectorAll('button').forEach((b, i) => {
    if (TABS[i][0] === S.tab) { b.setAttribute('aria-current', 'page'); nav.style.setProperty('--i', i); } else b.removeAttribute('aria-current');
  });
}

// show открывает другой экран: сверху и с появлением. Обычный render обновляет текущий на месте.
let enterTimer;
async function show(y = 0) {
  await render();
  scrollTo(0, y);
  const v = $('#view');
  v.classList.remove('enter');
  void v.offsetWidth; // перезапуск анимации
  v.classList.add('enter');
  clearTimeout(enterTimer);
  enterTimer = setTimeout(() => v.classList.remove('enter'), 450);
}

function go(tab) {
  buzz();
  if (tab === 'week' && S.tab === 'week' && !S.sub) { group.day = today(); group.mode = 'day'; }
  if (tab === 'files') forgetFiles(); // могли добавить новые
  S.tab = tab; S.sub = null; S.arg = null; S.stack = [];
  show();
}
function openSub(id, arg = null) {
  if (['support', 'ideas', 'inbox', 'archive'].includes(id)) delete S.pages.tickets; // могли ответить
  if (id === 'ideas') delete S.pages.polls; // могли проголосовать в группе
  S.stack.push({ sub: S.sub, arg: S.arg, y: scrollY });
  S.sub = id; S.arg = arg;
  liveAt = 0;
  return show();
}
function goBack() {
  if ($('#sheet').open) { closeSheet(); return; }
  const from = S.stack.pop() || { sub: null, arg: null, y: 0 };
  S.sub = from.sub; S.arg = from.arg;
  show(from.y);
}
function backButton() {
  const from = S.stack[S.stack.length - 1];
  return h('button.back', { onclick: goBack }, icon('left', 18), from && from.sub ? PAGES[from.sub][0] : TABS.find((t) => t[0] === S.tab)[1]);
}
function syncBack() {
  if (!atLeast('6.1')) return;
  document.body.classList.add('native-back');
  const open = $('#sheet').open;
  if (S.sub || open) tg.BackButton.show(); else tg.BackButton.hide();
  // Пока открыта шторка, свайп вниз закрывает её, а не сворачивает всё приложение.
  if (atLeast('7.7') && tg.isVerticalSwipesEnabled === open) { if (open) tg.disableVerticalSwipes(); else tg.enableVerticalSwipes(); }
}

let renderNo = 0;
async function render() {
  const no = ++renderNo, view = $('#view');
  drawTabs();
  syncBack();
  // Долгую загрузку показываем, а мгновенный экран не мигает.
  const slow = setTimeout(() => { if (no === renderNo) view.replaceChildren(S.sub ? backButton() : '', h('p.boot', 'Загружаю…')); }, 250);
  let kids;
  try { kids = await (S.sub ? subPage() : TABS.find((t) => t[0] === S.tab)[2]()); } catch (e) {
    kids = [S.sub && backButton(), h('div.empty', h('b', 'Не получилось загрузить'), e.message), h('button.btn.plain', { onclick: render }, 'Попробовать ещё раз')];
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
async function turnTo(day, mode = sched().mode) {
  const w = sched();
  const wasDay = w.day, wasMode = w.mode, old = $('#pager')?.firstElementChild;
  const x = old ? new DOMMatrix(getComputedStyle(old).transform).m41 : 0; // страницу могли уже сдвинуть пальцем
  const height = old ? old.offsetHeight : 0, wasInd = $('.strip .ind')?.style.getPropertyValue('--i');
  buzz();
  w.day = day; w.mode = mode;
  await render();
  const pager = $('#pager'), pane = pager?.firstElementChild;
  if (!pane || sched() !== w || w.day !== day || w.mode !== mode) return; // пока грузили, выбрали другое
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
    drag.next = paneFor(addDays(sched().day, dir * (sched().mode === 'week' ? 7 : 1)));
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
    turnTo(addDays(sched().day, dir * (sched().mode === 'week' ? 7 : 1)));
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

// Шторку можно закрыть, потянув вниз за любое место, если её содержимое не прокручено.
let pull = null;

function pullTo(y) {
  const s = $('#sheet');
  s.style.transform = y > 0 ? `translateY(${y}px)` : '';
  s.style.setProperty('--fade', y > 0 ? Math.max(0, 1 - y / s.offsetHeight).toFixed(3) : 1);
}
function pullReset() {
  pull = null;
  $('#sheet').getAnimations().forEach((an) => an.cancel());
  pullTo(0);
}
function pullEnd(commit) {
  const p = pull, s = $('#sheet');
  pull = null;
  if (!p || !p.on || !s.open) return;
  const close = commit && (p.dy > s.offsetHeight * 0.3 || (p.dy > 24 && p.speed > 0.4));
  if (close) buzz();
  if (!moves()) { if (close) closeSheet(); else pullTo(0); return; }
  const from = { transform: `translateY(${p.dy}px)` };
  if (close) {
    pullTo(s.offsetHeight); // затемнение и шторка уже не вернутся, пока идёт анимация
    animate(s, [from, { transform: `translateY(${s.offsetHeight}px)` }], 200).onfinish = closeSheet;
  } else {
    pullTo(0);
    animate(s, [from, { transform: 'none' }], 240);
  }
}

$('#sheet').addEventListener('touchstart', (e) => {
  if (pull) { pullEnd(false); return; } // второй палец отменяет жест
  const s = e.currentTarget, { clientX, clientY } = e.touches[0];
  // Поле с текстом прокручивается и растягивается само.
  if (e.touches.length !== 1 || s.scrollTop > 0 || clientY < s.getBoundingClientRect().top || e.target.closest('textarea')) return;
  pull = { x: clientX, y: clientY, lastY: clientY, lastT: e.timeStamp, dy: 0, speed: 0, on: false };
}, { passive: true });
$('#sheet').addEventListener('touchmove', (e) => {
  if (!pull) return;
  const { clientX, clientY } = e.touches[0], dy = clientY - pull.y;
  if (!pull.on) {
    if (dy <= 0 || Math.abs(clientX - pull.x) > dy) { pull = null; return; } // это прокрутка или движение вбок
    if (e.cancelable) e.preventDefault(); // иначе браузер заберёт жест себе
    if (dy < 6) return;
    pull.on = true;
    pull.y = clientY;
    e.currentTarget.getAnimations().forEach((an) => an.cancel());
  }
  if (e.cancelable) e.preventDefault();
  const dt = e.timeStamp - pull.lastT;
  if (dt > 0) pull.speed = pull.speed * 0.4 + ((clientY - pull.lastY) / dt) * 0.6;
  pull.lastY = clientY; pull.lastT = e.timeStamp;
  pull.dy = Math.max(0, clientY - pull.y);
  pullTo(pull.dy);
}, { passive: false });
$('#sheet').addEventListener('touchend', (e) => {
  if (pull && e.timeStamp - pull.lastT > 80) pull.speed = 0;
  pullEnd(true);
});
$('#sheet').addEventListener('touchcancel', () => pullEnd(false));

$('#sheet').addEventListener('click', (e) => { if (e.target === e.currentTarget && e.offsetY < 0) closeSheet(); });
$('#sheet').addEventListener('close', () => { document.body.append($('#toast')); syncBack(); });

// Раз в полминуты обновляем «осталось», раз в 5 минут и при возвращении — данные.
async function tick(maxAge = 5 * 60e3) {
  if (document.hidden || !S.data || $('#sheet').open || S.sub || drag) return;
  if (Date.now() - S.loadedAt > maxAge) { sync(); return; }
  if (S.tab !== 'more') render();
}
setInterval(() => tick(), 30e3);
const watch = () => live().then(checkNews).then(checkRelease);
setInterval(watch, 3e3);
document.addEventListener('visibilitychange', () => {
  // Вернулись из чата с ботом: возможно, только что прислали файл.
  if (!document.hidden && S.data && S.tab === 'files' && !S.sub && !$('#sheet').open) { forgetFiles(); render(); }
  tick(60e3);
  liveAt = 0;
  watch();
});

async function start() {
  if (!initData) {
    $('#view').replaceChildren(empty('Открой приложение в Telegram', 'Напиши боту /app в личку и нажми кнопку.'));
    return;
  }
  const p = launch.get('tgWebAppStartParam') || '';
  if (TABS.some((t) => t[0] === p)) S.tab = p;
  if (readCache()) { render(); sync(); return; }
  try { await refresh(); } catch (e) {
    $('#view').replaceChildren(h('div.empty', h('b', 'Не получилось открыть'), e.message), h('button.btn.plain', { onclick: start }, 'Попробовать ещё раз'));
  }
}

try { tgTheme = JSON.parse(launch.get('tgWebAppThemeParams') || '{}') || {}; } catch {}
applyLook();
matchMedia('(prefers-color-scheme: dark)').addEventListener('change', applyLook);
$('#tg-sdk').addEventListener('load', sdkReady);
sdkReady();
start();
