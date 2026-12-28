// ccx web. One script for every page and for exported files; each part
// starts only if its element is on the page. No dependencies.
(function () {
'use strict';
const $ = (s, el) => (el || document).querySelector(s);
const $$ = (s, el) => Array.from((el || document).querySelectorAll(s));
const root = document.documentElement;
const store = {
  get(k) { try { return localStorage.getItem(k); } catch { return null; } },
  set(k, v) { try { localStorage.setItem(k, v); } catch { /* private mode */ } },
};
function t(key, ...args) {
  let i = 0;
  const s = (window.CCX && CCX.t[key]) || key;
  return s.replace(/%(?:%|s|d)/g, m => m === '%%' ? '%' : (i < args.length ? String(args[i++]) : m));
}
const el = (tag, cls, text) => { const n = document.createElement(tag); if (cls) n.className = cls; if (text != null) n.textContent = text; return n; };
let toastTimer;
function toast(msg) {
  const n = $('#toast'); if (!n) return;
  n.textContent = msg; n.classList.add('on');
  clearTimeout(toastTimer); toastTimer = setTimeout(() => n.classList.remove('on'), Math.max(1600, msg.length * 70));
}
async function copy(text) {
  try { await navigator.clipboard.writeText(text); }
  catch { // plain http on another host has no clipboard API
    const a = el('textarea'); a.value = text; document.body.append(a); a.select();
    document.execCommand('copy'); a.remove();
  }
  toast(t('copied'));
}
async function get(url, as) {
  const r = await fetch(url);
  if (!r.ok) throw new Error(r.status + ' ' + url);
  return as === 'json' ? r.json() : r.text();
}
const typing = e => /^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName) || e.target.isContentEditable;

/* --- Everywhere: theme, language, menus, copy, stars --- */
function setTheme(v) {
  store.set('ccx-theme', v);
  if (v === 'light' || v === 'dark') root.setAttribute('data-theme', v); else root.removeAttribute('data-theme');
  paintTheme();
}
function paintTheme() {
  const now = root.getAttribute('data-theme') || 'system';
  $$('[data-theme-set]').forEach(b => b.setAttribute('aria-pressed', String(b.dataset.themeSet === now)));
}
paintTheme();
const lang = $('#lang-switch');
if (lang) lang.onchange = () => { const u = new URL(location.href); u.searchParams.set('lang', lang.value); location.href = u; };

function closeMenu() {
  const m = $('.menu:not([hidden])'); if (!m) return false;
  m.hidden = true; $('[data-menu="' + m.id + '"]').setAttribute('aria-expanded', 'false');
  return true;
}
const acts = {
  outline() {
    if (matchMedia('(max-width: 860px)').matches) { document.body.classList.toggle('outline-open'); return; }
    store.set('ccx-outline', root.classList.toggle('outline-closed') ? 'closed' : 'open');
  },
  keys() { closeMenu(); showKeys(); },
};
async function toggleStar(b) {
  const id = b.dataset.star, on = b.getAttribute('aria-pressed') !== 'true';
  const row = b.closest('.row');
  try {
    const r = await fetch('/api/star', { method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ action: on ? 'add' : 'remove', type: 'session', target_id: id, project_id: b.dataset.project || '' }) });
    if (!r.ok) throw new Error(await r.text());
    $$('[data-star="' + CSS.escape(id) + '"]').forEach(x => x.setAttribute('aria-pressed', String(on)));
    const n = $('#filters .chip[data-key="starred"] .n'); if (n) n.textContent = Math.max(0, +n.textContent.replace(/\D/g, '') + (on ? 1 : -1));
    if (!row) toast(t(on ? 'starred' : 'unstarred'));
  } catch (e) { toast(String(e.message || e)); }
}
document.addEventListener('click', e => {
  const menuBtn = e.target.closest('[data-menu]');
  if (menuBtn) {
    const m = document.getElementById(menuBtn.dataset.menu), open = m.hidden;
    closeMenu(); m.hidden = !open; menuBtn.setAttribute('aria-expanded', String(open));
    return;
  }
  if (!e.target.closest('.menu')) closeMenu();
  const b = e.target.closest('button, a');
  if (!b) return;
  if (b.dataset.themeSet) return setTheme(b.dataset.themeSet);
  if (b.dataset.star) return void toggleStar(b);
  if (b.dataset.copy != null && b.dataset.copy !== '') { closeMenu(); return void copy(b.dataset.copy); }
  if (b.dataset.act && acts[b.dataset.act]) return void acts[b.dataset.act](b);
  if (b.classList.contains('more')) {
    const c = b.parentElement, all = c.classList.toggle('all');
    b.dataset.text = b.dataset.text || b.textContent;
    b.textContent = all ? t('show_less') : b.dataset.text;
    if (!all) c.scrollIntoView({ block: 'nearest' });
  }
});
// Copy buttons appear on the block under the pointer, not in the markup
// of every block.
document.addEventListener('pointerover', e => {
  const pre = e.target.closest && e.target.closest('pre');
  if (!pre || pre.querySelector('.copy') || pre.closest('.menu')) return;
  const b = el('button', 'copy', t('copy')); b.type = 'button';
  b.onclick = ev => { ev.stopPropagation(); const c = pre.cloneNode(true); $$('.copy', c).forEach(x => x.remove()); copy(c.textContent.replace(/^\$ /, '')); };
  pre.append(b);
});

const keyHelp = [];
function showKeys() {
  const dl = $('#keys-list'); dl.textContent = '';
  for (const [k, what] of keyHelp) dl.append(el('dt', '', k), el('dd', '', t(what)));
  $('#keys').showModal();
}
const keys = {};
function bind(k, help, fn) { for (const one of k.split(' ')) keys[one] = fn; if (help) keyHelp.push([k.replace(/ /g, '  '), help]); }
document.addEventListener('keydown', e => {
  if (e.key === 'Escape') {
    if ($('#keys').open) return;
    if (closeMenu()) return;
    if (document.body.classList.contains('outline-open')) { document.body.classList.remove('outline-open'); return; }
    // Left alone, the browser empties a search field here and tells nobody:
    // the results would stand under an empty query.
    if (typing(e)) { e.preventDefault(); e.target.blur(); if (e.target.id !== 'find') return; }
    if (keys.Escape) keys.Escape(e);
    return;
  }
  if (typing(e) || e.metaKey || e.ctrlKey || e.altKey || $('#keys').open) return;
  const fn = keys[e.key];
  if (fn && fn(e) !== false) e.preventDefault();
});
const focusOn = s => () => { const n = $(s); if (!n) return false; n.focus(); n.select(); };

/* --- The tip: a name with its figure, a few rows, what a press does.
   The language is described in web/tips.go; cctrace draws the same one. A
   title= is folded into it on the first hover, so the browser's own never
   shows, and it is there for a reader without the script. --- */
const tipBox = el('div', 'tip'); document.body.append(tipBox);
let tipFor = null, tipTimer;
function drawTip(text) {
  tipBox.textContent = '';
  let list = null;
  text.split('\n').forEach((line, i) => {
    const kv = i && /^([^:]{1,26}): (\S.*)$/.exec(line);
    if (kv) {
      if (!list) { list = el('div', 'tip-rows'); tipBox.append(list); }
      const [value, more] = kv[2].split('\t');
      list.append(el('span', '', kv[1]), el('span', '', value), el('span', '', more || ''));
      return;
    }
    list = null;
    if (line === '---') tipBox.append(el('div', 'tip-sep'));
    else if (line.startsWith('> ')) tipBox.append(el('div', 'tip-hint', line.slice(2)));
    else if (!i) {
      const [name, figure] = line.split('\t'), head = el('div', 'tip-head');
      head.append(el('span', '', name)); if (figure) head.append(el('b', '', figure));
      tipBox.append(head);
    } else tipBox.append(el('div', 'tip-text', line));
  });
}
function showTip(n) {
  drawTip(n.dataset.tip); tipBox.classList.add('on');
  tipBox.style.left = tipBox.style.top = '0px';
  const r = n.getBoundingClientRect(), w = tipBox.offsetWidth, h = tipBox.offsetHeight;
  // Beside the outline and not under the row, which would cover the next ones.
  const side = n.closest('.side');
  let x = side ? side.getBoundingClientRect().right + 8 : r.left, y = side ? r.top : r.bottom + 6;
  if (y + h > innerHeight - 8) y = Math.max(8, side ? innerHeight - h - 8 : r.top - h - 6);
  tipBox.style.left = Math.max(8, Math.min(x, innerWidth - w - 12)) + 'px';
  tipBox.style.top = y + 'px';
}
function hideTip() { clearTimeout(tipTimer); tipFor = null; tipBox.classList.remove('on'); }
// A row of a list is one link laid over its cells, so the pointer is never on
// a cell itself: look through the link.
function underPointer(e) {
  const tips = '[data-tip], [title]', n = e.target.closest && e.target.closest(tips);
  if (n || !e.target.classList || !e.target.classList.contains('what')) return n;
  const below = document.elementsFromPoint(e.clientX, e.clientY).find(x => x !== e.target && x.closest('.row ' + tips.replace(', ', ', .row ')));
  return below ? below.closest(tips) : null;
}
let tipFrame = 0;
document.addEventListener('pointermove', e => {
  if (tipFrame || e.pointerType === 'touch') return;
  tipFrame = requestAnimationFrame(() => { tipFrame = 0; aimTip(underPointer(e)); });
});
function aimTip(n) {
  if (n && n.hasAttribute('title')) {
    n.dataset.tip = n.getAttribute('title'); n.removeAttribute('title');
    if (!n.textContent.trim() && !n.hasAttribute('aria-label')) n.setAttribute('aria-label', n.dataset.tip.split(/[\t\n]/)[0]);
  }
  if (n === tipFor) return;
  hideTip(); tipFor = n;
  if (n && n.dataset.tip) tipTimer = setTimeout(() => { if (n.isConnected) showTip(n); }, 400);
}
document.addEventListener('scroll', hideTip, true);
document.addEventListener('click', hideTip, true);
document.addEventListener('keydown', hideTip, true);
document.addEventListener('mouseleave', hideTip);

/* --- Hover belongs to the pointer ---
   Scrolling moves text under a still pointer. What a hover reveals would then
   hop from block to block and look as if it followed the reader, so it waits
   until the pointer itself has moved. */
let pointer = '';
document.addEventListener('pointermove', e => {
  const now = e.clientX + ',' + e.clientY;
  if (now !== pointer) { pointer = now; document.body.classList.add('pointing'); }
});
document.addEventListener('scroll', () => document.body.classList.remove('pointing'), true);

/* --- A strip: one row of values that scrolls sideways --- */
function stripEdges(n) {
  n.classList.toggle('more-l', n.scrollLeft > 2);
  n.classList.toggle('more-r', n.scrollLeft + n.clientWidth < n.scrollWidth - 2);
}
function wireStrip(n, left) {
  n.addEventListener('scroll', () => stripEdges(n), { passive: true });
  n.addEventListener('wheel', e => {
    if (n.scrollWidth <= n.clientWidth || Math.abs(e.deltaX) > Math.abs(e.deltaY)) return;
    e.preventDefault(); n.scrollLeft += e.deltaY;
  }, { passive: false });
  n.addEventListener('keydown', e => {
    const d = e.key === 'ArrowRight' ? 1 : e.key === 'ArrowLeft' ? -1 : 0; if (!d) return;
    const all = $$('.chip', n), next = all[all.indexOf(document.activeElement) + d];
    e.preventDefault(); e.stopPropagation(); if (next) next.focus();
  });
  new ResizeObserver(() => stripEdges(n)).observe(n);
  // It stays where it was; only a chosen value out of sight moves it.
  if (left != null) n.scrollLeft = left;
  const on = $('[aria-current]:not(:first-child)', n);
  if (on) {
    const a = on.getBoundingClientRect(), b = n.getBoundingClientRect();
    if (a.left < b.left + 24) n.scrollLeft -= b.left + 60 - a.left;
    else if (a.right > b.right - 24) n.scrollLeft += a.right - b.right + 60;
  }
  stripEdges(n);
}

/* --- Panes: their width is the reader's ---
   Drag the edge, or focus it and use the arrow keys; a double-click gives the
   width back. CSS caps every pane, so the text keeps a width to be read at. */
const panes = { outline: { min: 180, max: 640, side: 1 }, details: { min: 280, max: 960, side: -1 } };
const paneOf = g => panes[g.dataset.grip].side > 0 ? g.previousElementSibling : g.nextElementSibling;
function setPane(id, px) {
  const p = panes[id];
  if (px == null) { root.style.removeProperty('--w-' + id); try { localStorage.removeItem('ccx-pane-' + id); } catch { /* private mode */ } return; }
  px = Math.round(Math.max(p.min, Math.min(p.max, px)));
  root.style.setProperty('--w-' + id, px + 'px'); store.set('ccx-pane-' + id, px);
}
for (const g of $$('.grip')) {
  const id = g.dataset.grip, side = panes[id].side;
  g.addEventListener('pointerdown', e => {
    if (e.button) return;
    e.preventDefault(); g.focus(); g.setPointerCapture(e.pointerId); hideTip();
    const from = e.clientX, width = paneOf(g).offsetWidth;
    document.body.classList.add('resizing');
    const move = ev => setPane(id, width + (ev.clientX - from) * side);
    const done = () => { g.removeEventListener('pointermove', move); document.body.classList.remove('resizing'); dispatchEvent(new Event('resize')); };
    g.addEventListener('pointermove', move);
    g.addEventListener('lostpointercapture', done, { once: true });
  });
  g.addEventListener('dblclick', () => { setPane(id, null); dispatchEvent(new Event('resize')); });
  g.addEventListener('keydown', e => {
    const d = e.key === 'ArrowRight' ? 1 : e.key === 'ArrowLeft' ? -1 : 0; if (!d) return;
    e.preventDefault(); e.stopPropagation();
    setPane(id, paneOf(g).offsetWidth + d * side * (e.shiftKey ? 64 : 16));
  });
}

/* --- Clocks: since a call began, until the cache is gone --- */
const span = s => s < 60 ? s + 's' : s < 3600 ? Math.floor(s / 60) + 'm ' + String(s % 60).padStart(2, '0') + 's' : Math.floor(s / 3600) + 'h ' + String(Math.floor(s / 60) % 60).padStart(2, '0') + 'm';
function tick() {
  const now = Math.floor(Date.now() / 1000);
  $$('[data-since]').forEach(n => { n.textContent = span(Math.max(0, now - n.dataset.since)); });
  $$('[data-until]').forEach(n => {
    const left = n.dataset.until - now;
    if (left <= 0) { n.parentElement.remove(); return; } // gone from the cache, gone from the page
    n.textContent = span(left); n.parentElement.classList.toggle('soon', left < 300);
  });
}
tick(); setInterval(tick, 1000);

/* --- Lists that narrow as you type (documents) --- */
const wsFilter = $('#ws-filter');
if (wsFilter) wsFilter.oninput = () => {
  const q = wsFilter.value.trim().toLowerCase();
  for (const li of $$('.doc-group li')) {
    const a = $('a', li);
    li.hidden = !!q && !(a.textContent + ' ' + (a.dataset.tip || a.title)).toLowerCase().includes(q); // a tip that was shown is no title any more
  }
  $$('.doc-group').forEach(g => { g.hidden = !$('li:not([hidden])', g); });
};

/* --- The session list ---
   A filter is a link, so it works in a new tab and without this script. Here
   a press fetches the parts of the page that depend on it and swaps them in:
   the accounts, the filters and the rows. The URL is the state. */
const library = $('#library');
if (library) {
  const filter = $('#filter'), parts = ['#accts', '#filters', '#rows'];
  let version = library.dataset.version, busy = 0, timer;
  const wire = left => {
    $$('.strip').forEach(n => wireStrip(n, left && left[n.id]));
    $$('select[data-go]').forEach(n => { n.onchange = () => go(n.value); });
  };
  async function reload() {
    const mine = ++busy, u = new URL(location.href); u.searchParams.set('part', 'list');
    const html = await get(u);
    if (mine !== busy) return;
    const box = el('div'), left = {}; box.innerHTML = html;
    const at = $('.row.cursor'), id = at && at.dataset.id, focus = document.activeElement, held = focus.matches('.chip, .seg a') && focus.getAttribute('href');
    $$('.strip').forEach(n => { left[n.id] = n.scrollLeft; });
    version = box.firstElementChild.dataset.version;
    for (const p of parts) $(p).replaceWith($(p, box));
    wire(left);
    if (id) { const r = $('.row[data-id="' + CSS.escape(id) + '"]'); if (r) r.classList.add('cursor'); }
    if (held) { const n = $$('.chip, .seg a').find(x => x.getAttribute('href') === held) || $('.chip[aria-current]'); if (n) n.focus({ preventScroll: true }); }
  }
  const again = () => reload().catch(() => toast(t('failed')));
  // A link was drawn before the last words were typed; the field has them.
  const withWords = u => {
    const q = filter.value.trim();
    if (q) u.searchParams.set('q', q); else u.searchParams.delete('q');
    if (q && u.pathname === '/') u.pathname = '/sessions';
    return u;
  };
  let typing = false; // one step back undoes all of what was typed in one go
  function go(href) {
    clearTimeout(timer); typing = false;
    history.pushState(null, '', withWords(new URL(href, location.href))); library.scrollTop = 0;
    return again();
  }
  addEventListener('popstate', () => { clearTimeout(timer); typing = false; filter.value = new URL(location.href).searchParams.get('q') || ''; again(); });
  filter.oninput = () => {
    clearTimeout(timer);
    timer = setTimeout(() => {
      const u = withWords(new URL(location.href));
      if (u.href === location.href) return;
      if (typing) history.replaceState(null, '', u); else history.pushState(null, '', u);
      typing = true; again();
    }, 140);
  };
  filter.addEventListener('blur', () => { typing = false; });
  const clearAll = () => { filter.value = ''; return go('/sessions'); };
  document.addEventListener('click', e => {
    const a = e.target.closest('.chip, .filters .seg a, #clear-filters, [data-more]');
    if (!a || e.metaKey || e.ctrlKey) return; // a new tab, as for any link
    e.preventDefault();
    if (a.id === 'clear-filters') return void clearAll();
    if (a.matches('[data-more]')) { a.textContent = t('loading'); history.replaceState(null, '', a.href); return void again(); }
    go(e.shiftKey && a.dataset.add || a.getAttribute('href'));
  });
  const move = d => () => {
    const all = $$('.row[data-id]'); if (!all.length) return;
    const i = all.findIndex(r => r.classList.contains('cursor'));
    const next = all[Math.max(0, Math.min(all.length - 1, i < 0 ? 0 : i + d))];
    all.forEach(r => r.classList.remove('cursor'));
    next.classList.add('cursor'); next.scrollIntoView({ block: 'nearest' });
  };
  // Through the workspaces, All first.
  const place = d => () => {
    const all = $$('#places .chip:not(.more-places)'), next = all[all.findIndex(c => c.hasAttribute('aria-current')) + d];
    if (next) go(next.getAttribute('href'));
  };
  bind('j ArrowDown', 'key_next', move(1));
  bind('k ArrowUp', 'key_prev', move(-1));
  bind('Enter', 'key_open', () => { const r = $('.row.cursor .what'); if (!r) return false; r.click(); });
  bind('s', 'key_star', () => { const b = $('.row.cursor .star'); if (b) toggleStar(b); });
  bind('/', 'key_filter', focusOn('#filter'));
  bind('[ ]', 'key_place', null);
  keys['['] = place(-1); keys[']'] = place(1);
  keys.Escape = () => { if ($('#clear-filters')) clearAll(); };

  async function watch() {
    let wait = 5000;
    if (!document.hidden) try {
      const s = await get('/api/library', 'json');
      if (!s.ready) {
        wait = 400;
        const bar = $('#scan-bar');
        if (bar && s.to_scan) { bar.max = s.to_scan; bar.value = s.scanned; $('#scan-count').textContent = t('scan_count', s.scanned.toLocaleString(), s.to_scan.toLocaleString()); }
      } else if (library.hasAttribute('data-pending')) { location.reload(); return; }
      else if (s.version !== version) await reload();
    } catch { wait = 15000; }
    setTimeout(watch, wait);
  }
  wire();
  setTimeout(watch, library.hasAttribute('data-pending') ? 200 : 5000);
}

/* --- Search across everything --- */
const search = $('#search');
if (search) {
  const q = $('#q'), out = $('#results'), state = $('#search-state');
  const num = x => x.toLocaleString();
  let stop, timer;
  const escHTML = s => { const n = el('i'); n.textContent = s; return n.innerHTML; };
  const lit = (s, words) => {
    const i = s.toLowerCase().indexOf(words);
    return i < 0 || !words ? escHTML(s) : escHTML(s.slice(0, i)) + '<mark>' + escHTML(s.slice(i, i + words.length)) + '</mark>' + escHTML(s.slice(i + words.length));
  };
  function card(r, words) {
    const n = el('article', 'result');
    let html = '<div class="result-head"><a href="' + escHTML(r.url) + '">' + lit(r.summary || t('untitled'), words) + '</a><small>' + escHTML(r.project || '') + '</small><span class="n">' + escHTML(r.time || '') + '</span></div>';
    const base = r.url.split('?')[0];
    for (const h of r.hits || []) html += '<a class="hit" href="' + escHTML(base + '?turn=' + encodeURIComponent(h.turn) + '&find=' + encodeURIComponent(words) + (h.message_id ? '#msg-' + h.message_id : '')) + '"><span class="n">' + escHTML(/^c/.test(h.turn) ? '' : h.turn) + '</span><em' + (h.kind === 'ask' ? ' class="you"' : '') + '>' + escHTML(t('hit_' + h.kind)) + '</em>' + lit(h.text, words) + '</a>';
    if (r.hits && r.hit_count > r.hits.length) html += '<a class="hit" href="' + escHTML(base + '?find=' + encodeURIComponent(words)) + '">' + escHTML(t('more_hits', r.hit_count - r.hits.length)) + '</a>';
    n.innerHTML = html;
    return n;
  }
  // Workspaces and documents whose name or text matches stand above the
  // sessions, a few of each: they answer a different question and must not
  // bury them.
  function byName(r, words) {
    const box = $(r.type === 'project' ? '#found-places' : '#found-memory'), ul = $('ul', box);
    const li = el('li'); li.title = r.snippet || '';
    li.innerHTML = '<a href="' + escHTML(r.url) + '"><span class="t">' + lit(r.summary, words) + ' <small>' + escHTML(r.project || '') + '</small></span></a>';
    ul.append(li); box.hidden = false; $('.n', box).textContent = ul.children.length;
    if (ul.children.length === 5) { const b = el('button', 'more', t('show_all')); b.type = 'button'; b.onclick = e => { e.stopPropagation(); ul.classList.add('all'); b.remove(); }; box.append(b); }
  }
  async function run() {
    if (stop) stop.abort();
    stop = null;
    const text = q.value.trim(); out.textContent = '';
    for (const id of ['#found-places', '#found-memory']) { const x = $(id); x.hidden = true; $('ul', x).textContent = ''; $('ul', x).className = 'refs'; $$('.more', x).forEach(b => b.remove()); }
    history.replaceState(null, '', text ? '/search?q=' + encodeURIComponent(text) : '/search');
    if (!text) { state.textContent = ''; return; }
    const words = text.replace(/^(cc|cx|gx|claude|claude-code|codex|grok):\s*/i, '').toLowerCase();
    stop = new AbortController();
    const mine = stop;
    const cards = new Map(); let p = null; state.textContent = t('searching');
    const stopped = () => p ? t('search_stopped', num(p.searched), num(p.total), num(cards.size)) : t('failed');
    try {
      const r = await fetch('/api/search?stream=1&q=' + encodeURIComponent(text), { signal: mine.signal });
      const reader = r.body.getReader(), dec = new TextDecoder(); let buf = '';
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        buf += dec.decode(value, { stream: true });
        const lines = buf.split('\n'); buf = lines.pop();
        for (const line of lines) {
          if (!line) continue;
          const m = JSON.parse(line);
          if (m.progress) p = m.progress;
          if (m.result && (m.result.type === 'project' || m.result.type === 'memory')) byName(m.result, words);
          else if (m.result) {
            // Newest first, whatever order the readers finished in. A session
            // found by its title comes again, with its contents, once read.
            const rank = m.order, now = card(m.result, words), had = cards.get(rank);
            now.dataset.rank = rank; cards.set(rank, now);
            if (had) { had.replaceWith(now); continue; }
            let after = out.lastElementChild;
            while (after && +after.dataset.rank > rank) after = after.previousElementSibling;
            if (after) after.after(now); else out.prepend(now);
          }
        }
        if (p) state.textContent = p.searched < p.total ? t('search_progress', num(p.searched), num(p.total), num(cards.size)) : t('search_done', num(cards.size), num(p.total));
      }
      if (!p || p.searched < p.total) state.textContent = stopped();
    } catch { if (mine === stop) state.textContent = stopped(); }
  }
  q.oninput = () => { clearTimeout(timer); timer = setTimeout(run, 300); };
  q.form.onsubmit = e => { e.preventDefault(); clearTimeout(timer); run(); };
  q.focus(); q.setSelectionRange(q.value.length, q.value.length);
  if (q.value) run();
  bind('/', 'key_search', focusOn('#q'));
  keys.Escape = () => { if (stop) stop.abort(); };
}

/* --- Documents: memory and settings files --- */
$$('[data-doc]').forEach(b => { b.onclick = () => {
  $$('[data-doc]').forEach(x => x.setAttribute('aria-pressed', String(x === b)));
  $('#doc-read').hidden = b.dataset.doc !== 'read'; $('#doc-source').hidden = b.dataset.doc === 'read';
}; });
$$('[data-file]').forEach(d => d.addEventListener('toggle', async () => {
  const body = $('.body', d); if (!d.open || body.firstChild) return;
  const pre = el('pre', 'source', t('loading')); body.append(pre);
  try { pre.textContent = (await get('/api/file?path=' + encodeURIComponent(d.dataset.file), 'json')).content; }
  catch { pre.textContent = t('failed'); }
}));

/* --- Reading one session --- */
const reading = document.body.classList.contains('reader') && $('#reading');
if (reading) {
  const data = $('#session'), page = data ? JSON.parse(data.textContent) : null;
  const here = page && '/' + encodeURIComponent(page.project) + '/' + encodeURIComponent(page.id);
  const turnsBox = $('#turns');
  const key = page && 'ccx-at:' + page.id;

  // Folded work is fetched when it is opened, once.
  const loads = new WeakMap();
  function loadBody(d) {
    if (!d.dataset.body || $(':scope > .body', d)) return Promise.resolve();
    if (loads.has(d)) return loads.get(d);
    const wait = el('p', 'waiting', t('loading')); d.append(wait);
    const p = get(d.dataset.body).then(html => {
      const b = el('div', 'body'); b.innerHTML = html; wait.replaceWith(b); light();
    }).catch(() => { wait.textContent = t('failed'); loads.delete(d); });
    loads.set(d, p);
    return p;
  }
  turnsBox.addEventListener('toggle', e => { if (e.target.open) loadBody(e.target); }, true);
  const open = d => { d.open = true; return loadBody(d); };

  /* where the reader is: one position, drawn in the outline and on the tape */
  let at = null, quiet = 0;
  function place() {
    const top = reading.getBoundingClientRect().top + Math.min(140, reading.clientHeight / 4);
    let turn = null, step = null;
    for (const s of $$('.turn', turnsBox)) { if (s.getBoundingClientRect().top <= top) turn = s; else break; }
    if (atEnd()) {
      // The end cannot scroll far enough to bring every step to the top, so
      // the step a link led to stays the place for as long as it is in view.
      let aim = $('.step.at', turnsBox);
      while (aim && aim.parentElement.closest('.step')) aim = aim.parentElement.closest('.step');
      const r = aim && aim.offsetParent && aim.getBoundingClientRect(), box = reading.getBoundingClientRect();
      if (r && r.bottom > box.top && r.top < box.bottom) return aim;
      const all = $$('.turn', turnsBox); turn = all[all.length - 1] || turn; const st = turn && $$(':scope > .step', turn).filter(s => s.offsetParent); return st && st.length ? st[st.length - 1] : turn;
    }
    turn = turn || $('.turn', turnsBox);
    if (turn) for (const s of $$(':scope > .step', turn)) { if (s.offsetParent && s.getBoundingClientRect().top <= top) step = s; }
    return step || turn;
  }
  function paint(n) {
    if (!n || n === at) return;
    at = n;
    const k = n.dataset.key, tk = k.split('.')[0];
    $$('.toc .now').forEach(x => x.classList.remove('now'));
    $$('.toc > li.open').forEach(x => { if (x.dataset.key !== tk) x.classList.remove('open'); });
    const li = $('.toc > li[data-key="' + tk + '"]');
    if (li) {
      li.classList.add('open');
      const now = (k !== tk && $('li[data-key="' + k + '"]', li)) || li;
      now.classList.add('now');
      const side = $('#outline'), a = now.firstElementChild;
      if (side.offsetParent) {
        const r = a.getBoundingClientRect(), s = side.getBoundingClientRect();
        if (r.top < s.top + 40 || r.bottom > s.bottom - 40) side.scrollTop += r.top - s.top - s.height / 3;
      }
    }
    drawTape(); drawRail();
  }
  function drawTape() {
    const tape = $('#tape'); if (!tape || !at) return;
    const k = at.dataset.key, tk = k.split('.')[0];
    $$('.tape-turn.now', tape).forEach(x => x.classList.remove('now'));
    const turn = $('.tape-turn[data-key="' + tk + '"]', tape); if (!turn) return;
    turn.classList.add('now');
    const cell = $('[data-go="step-' + k + '"]', turn) || turn;
    $('#tape-now').style.transform = 'translateX(' + (cell.getBoundingClientRect().left - tape.getBoundingClientRect().left - 1) + 'px)';
  }
  let ticking = false;
  reading.addEventListener('scroll', () => {
    if (ticking) return; ticking = true;
    requestAnimationFrame(() => {
      ticking = false;
      if (performance.now() > quiet) paint(place());
      if (page) try { sessionStorage.setItem(key, String(Math.round(reading.scrollTop))); } catch { /* full */ }
    });
  }, { passive: true });
  addEventListener('resize', drawTape);
  // Opening a step moves everything below it without a scroll.
  new ResizeObserver(() => { if (performance.now() > quiet) paint(place()); }).observe(turnsBox);

  function land(n) {
    if (!n) return;
    quiet = performance.now() + 250; // the scroll this causes must not re-aim the outline
    // Under "Answers" a step is hidden, or shows only what the human typed into it.
    if (n.classList.contains('step') && !(n.offsetParent && [...n.children].some(x => x.offsetParent && !x.classList.contains('stepped')))) setRead('all');
    n.scrollIntoView({ block: 'start' });
    const own = n.closest('.step, .turn');
    if (own && turnsBox.contains(own)) { let top = own; while (top.parentElement.closest('.step')) top = top.parentElement.closest('.step'); paint(top); }
    $$('.step.at').forEach(x => x.classList.remove('at'));
    if (n.classList.contains('step')) n.classList.add('at');
  }
  async function reveal(n) { // open every fold above n
    for (let d = n.parentElement && n.parentElement.closest('details'); d; d = d.parentElement.closest('details')) d.open = true;
  }
  async function goTo(id, atKey) {
    let n = document.getElementById(id);
    if (!n && page) {
      let k = atKey;
      if (!k) try { k = (await get('/api/locate' + here + '/' + encodeURIComponent(id.replace(/^(msg|tool|agent)-/, '')), 'json')).at; } catch { return false; }
      const holder = document.getElementById('step-' + k) || document.getElementById('turn-' + k);
      if (!holder) return false;
      await Promise.all($$(':scope > .work, :scope > .agent', holder).map(open));
      n = document.getElementById(id) || holder;
    }
    if (!n) { // a digest holds the last step of a turn, not every one
      const turn = /^step-([^.]+)\./.exec(id);
      n = turn && document.getElementById('turn-' + turn[1]);
    }
    if (!n) return false;
    await reveal(n);
    if (n.tagName === 'DETAILS') n.open = true;
    land(n);
    return true;
  }
  document.addEventListener('click', e => {
    const go = e.target.closest('[data-go]');
    if (go && go.closest('#tape')) return void goTo(go.dataset.go);
    const a = e.target.closest('a'); if (!a || e.metaKey || e.ctrlKey || e.shiftKey) return;
    if (a.classList.contains('addr')) {
      e.preventDefault();
      const k = a.textContent, u = new URL(location.href);
      if (page) { u.search = '?turn=' + k; u.hash = ''; } else u.hash = a.hash;
      history.replaceState(null, '', u); copy(u.href);
      land(document.getElementById((k.includes('.') ? 'step-' : 'turn-') + k));
      return;
    }
    const href = a.getAttribute('href') || '';
    if (href[0] === '#' && a.closest('.toc, #evidence, #hits, #turns')) {
      e.preventDefault(); document.body.classList.remove('outline-open');
      goTo(href.slice(1), a.dataset.at);
    }
  });

  /* how much to show */
  function setRead(v) {
    const keep = at;
    root.classList.toggle('answers', v === 'answers'); store.set('ccx-read', v);
    $$('[data-read]').forEach(b => b.setAttribute('aria-pressed', String(b.dataset.read === v)));
    if (keep) { const n = keep.offsetParent ? keep : keep.closest('.turn'); n.scrollIntoView({ block: 'start' }); }
  }
  $$('[data-read]').forEach(b => { b.onclick = () => setRead(b.dataset.read); b.setAttribute('aria-pressed', String((b.dataset.read === 'answers') === root.classList.contains('answers'))); });

  /* finding things: the server reads the whole session, folds included */
  const find = $('#find'), hitsBox = $('#hits'), toc = $('#toc');
  let hits = [], cur = -1, words = '', kind = '';
  function light() {
    if (!window.CSS || !CSS.highlights) return;
    CSS.highlights.delete('find'); if (!words) return;
    const ranges = [], walker = document.createTreeWalker(turnsBox, NodeFilter.SHOW_TEXT);
    while (walker.nextNode() && ranges.length < 2000) {
      const n = walker.currentNode, s = n.data.toLowerCase();
      for (let i = s.indexOf(words); i >= 0; i = s.indexOf(words, i + words.length)) { const r = new Range(); r.setStart(n, i); r.setEnd(n, i + words.length); ranges.push(r); }
    }
    CSS.highlights.set('find', new Highlight(...ranges));
  }
  function drawHits(total) {
    hitsBox.textContent = '';
    const head = el('div', 'hits-head'); head.append(el('span', '', total ? t('n_matches', total) : t('no_matches')));
    const x = el('button', 'more', t('clear')); x.type = 'button'; x.onclick = clearFind; head.append(x); hitsBox.append(head);
    const count = {}; hits.forEach(h => { count[h.kind] = (count[h.kind] || 0) + 1; });
    if (Object.keys(count).length > 1) {
      const ks = el('div', 'kinds');
      for (const k of ['ask', 'words', 'work', 'output', 'thinking']) if (count[k]) {
        const b = el('button', '', t('hit_' + k) + ' ' + count[k]); b.type = 'button'; b.setAttribute('aria-pressed', String(kind === k));
        b.onclick = () => { kind = kind === k ? '' : k; cur = -1; drawHits(total); }; ks.append(b);
      }
      hitsBox.append(ks);
    }
    shown().forEach((h, i) => {
      const a = el('a', 'hit'); a.href = '#' + (h.message_id ? 'msg-' + h.message_id : 'turn-' + h.turn);
      const p = h.text.toLowerCase().indexOf(words);
      a.append(el('span', 'n', /^c/.test(h.turn) ? '' : h.turn), el('em', h.kind === 'ask' ? 'you' : '', t('hit_' + h.kind)));
      if (p >= 0) a.append(h.text.slice(0, p), el('mark', '', h.text.slice(p, p + words.length)), h.text.slice(p + words.length)); else a.append(h.text);
      a.onclick = e => { e.preventDefault(); e.stopPropagation(); goHit(i); };
      hitsBox.append(a);
    });
  }
  const shown = () => kind ? hits.filter(h => h.kind === kind) : hits;
  async function goHit(i) {
    const list = shown(); if (!list.length) return;
    cur = (i + list.length) % list.length;
    $$('.hit', hitsBox).forEach((n, j) => { n.classList.toggle('now', j === cur); if (j === cur) n.scrollIntoView({ block: 'nearest' }); });
    const h = list[cur];
    if (root.classList.contains('answers') && h.kind !== 'ask') setRead('all');
    document.body.classList.remove('outline-open');
    const holder = document.getElementById((h.turn.includes('.') ? 'step-' : 'turn-') + h.turn);
    if (holder && (h.kind === 'work' || h.kind === 'output' || h.kind === 'thinking')) {
      await Promise.all($$(':scope > .work, :scope > .agent', holder).map(open));
      await openTo(holder);
      return;
    }
    await goTo(h.message_id ? 'msg-' + h.message_id : 'turn-' + h.turn, h.turn);
  }
  // Open the folds inside a step until the words themselves are on screen.
  async function openTo(holder) {
    const hidden = $$('details', holder).filter(d => d.textContent.toLowerCase().includes(words));
    await Promise.all(hidden.map(open));
    $$('.clamp', holder).filter(c => c.textContent.toLowerCase().includes(words)).forEach(c => c.classList.add('all'));
    light(); land(holder);
    const w = document.createTreeWalker(holder, NodeFilter.SHOW_TEXT);
    while (w.nextNode()) if (w.currentNode.data.toLowerCase().includes(words)) {
      const n = w.currentNode.parentElement;
      quiet = performance.now() + 250; n.scrollIntoView({ block: 'center' }); return;
    }
  }
  async function runFind(first) {
    words = find.value.trim().toLowerCase(); kind = ''; cur = -1;
    if (!words) return clearFind();
    try {
      const r = await get('/api/find' + here + '?q=' + encodeURIComponent(words), 'json');
      hits = r.hits; toc.hidden = true; hitsBox.hidden = false; root.classList.remove('outline-closed');
      drawHits(r.total); light(); if (first) goHit(0);
    } catch { toast(t('failed')); }
  }
  function clearFind() { if (find) find.value = ''; words = ''; hits = []; hitsBox.hidden = true; toc.hidden = false; light(); }
  if (find) {
    let timer; find.oninput = () => { clearTimeout(timer); timer = setTimeout(() => runFind(false), 220); };
    $('#find-form').onsubmit = e => { e.preventDefault(); clearTimeout(timer); if (words !== find.value.trim().toLowerCase()) runFind(true); else goHit(cur + 1); };
  }

  /* the details panel */
  const evidence = $('#evidence');
  acts.details = async () => {
    const show = evidence.hidden; evidence.hidden = !show;
    $$('.bar [data-act="details"]').forEach(b => b.setAttribute('aria-expanded', String(show)));
    drawTape();
    if (show && !evidence.firstChild) { evidence.append(el('p', 'waiting', t('loading'))); await loadDetails(); }
  };
  async function loadDetails() {
    try { evidence.innerHTML = await get('/api/details' + here); } catch { evidence.textContent = t('failed'); return; }
    for (const list of $$('.long', evidence)) if (list.children.length > 10) {
      const b = el('button', 'more', t('show_all_n', list.children.length)); b.type = 'button';
      b.onclick = e => { e.stopPropagation(); list.classList.add('all'); b.remove(); };
      list.after(b);
    }
  }
  evidence.addEventListener('click', async e => {
    const b = e.target.closest('[data-related]'); if (!b) return;
    b.disabled = true; b.textContent = t('relating');
    try {
      const r = await get(b.dataset.related, 'json'), ul = el('ul', 'refs');
      for (const s of r.related) {
        const li = el('li'), a = el('a'), tx = el('span', 't', s.summary || s.session_id), why = (s.relations || []).map(x => t("rel_" + x.kind)).filter((x, i, all) => all.indexOf(x) === i).join(', ');
        a.href = '/session/' + encodeURIComponent(page.project) + '/' + encodeURIComponent(s.session_id); a.title = why;
        tx.append(' ', el('small', '', why)); a.append(tx); li.append(a); ul.append(li);
      }
      b.replaceWith(r.related.length ? ul : el('p', 'none', t('no_related')));
    } catch { b.disabled = false; b.textContent = t('failed'); }
  });
  acts['copy-link'] = () => { closeMenu(); const u = new URL(location.href); u.hash = ''; u.search = at && !/^c/.test(at.dataset.key) ? '?turn=' + at.dataset.key : ''; copy(u.href); };

  /* a live session grows in place */
  // The column ends in empty space so that the last turn can sit at the
  // top of the window. The end is where the words end, not the space.
  const endTop = () => ($('.go-on') || turnsBox).getBoundingClientRect().bottom - reading.getBoundingClientRect().top + reading.scrollTop - reading.clientHeight + 40;
  const atEnd = () => reading.scrollTop > endTop() - 120;
  function toEnd() { reading.scrollTop = Math.max(0, endTop()); }
  const pill = $('#new-turns');
  async function grow() {
    const last = $('.turn:last-child', turnsBox), from = last ? last.dataset.key : '';
    const stick = atEnd(), had = $$('.turn > .step', turnsBox).length;
    const openNow = new Set($$('details[open][data-body]', last || turnsBox).map(d => d.dataset.body));
    const r = await get('/api/tail' + here + '?from=' + encodeURIComponent(from), 'json');
    const box = el('div'); box.innerHTML = r.body;
    if (last) last.remove();
    $$('details[data-body]', box).filter(d => openNow.has(d.dataset.body)).forEach(d => { d.open = true; });
    turnsBox.append(...box.childNodes);
    toc.innerHTML = r.outline;
    const tape = $('#tape'), fresh = el('div'); fresh.innerHTML = r.tape;
    if (tape && fresh.firstElementChild) tape.replaceWith(fresh.firstElementChild); else if (fresh.firstElementChild) $('.reading-cols').before(fresh.firstElementChild);
    $('#title').textContent = $('#crumb-title').textContent = r.title;
    $$('#facts > *').forEach((s, i, all) => { if (all.length === r.facts.length) s.textContent = r.facts[i]; });
    setStatus(r.status);
    at = null; light();
    const more = r.steps - had;
    if (stick) { toEnd(); pill.hidden = true; }
    else if (more > 0) { pill.dataset.n = +(pill.dataset.n || 0) + more; pill.textContent = t('new_steps', pill.dataset.n); pill.hidden = false; }
    paint(place());
  }
  pill.onclick = () => { toEnd(); pill.hidden = true; pill.dataset.n = 0; };
  reading.addEventListener('scroll', () => { if (!pill.hidden && atEnd()) { pill.hidden = true; pill.dataset.n = 0; } }, { passive: true });
  const late = $('#status-now');
  function setStatus(html) { const n = $('#status'); if (n && n.innerHTML !== html) { hideTip(); n.innerHTML = html; tick(); } }
  if (late) setStatus(late.innerHTML);
  let es, growing = false, again = false;
  async function grew() {
    if (growing) { again = true; return; }
    growing = true;
    try { await grow(); } catch { /* the next line tries again */ }
    setTimeout(() => { growing = false; if (again) { again = false; grew(); } }, 1200);
  }
  if (page) {
    es = new EventSource('/api/watch' + here + '?quiet=1');
    es.addEventListener('grew', grew);
    addEventListener('pagehide', () => es.close());
    setInterval(() => { if (!document.hidden && $('#status .live-word')) get('/api/status' + here).then(setStatus).catch(() => {}); }, 30000);
  }

  /* keys */
  const step = (sel, d) => () => {
    const all = $$(sel, turnsBox).filter(n => n.offsetParent); if (!all.length) return;
    const now = at && (all.includes(at) ? at : at.closest(sel)), i = all.indexOf(now);
    let next = i + d;
    if (i < 0) { const top = reading.getBoundingClientRect().top; next = d > 0 ? all.findIndex(n => n.getBoundingClientRect().top > top + 20) : all.length - 1; }
    else if (d < 0 && now.getBoundingClientRect().top < reading.getBoundingClientRect().top - 8) next = i;
    land(all[Math.max(0, Math.min(all.length - 1, next))]);
  };
  /* the rail: the same moves as the keys, with what is left of each */
  const failedSteps = () => $$('.turn > .step', turnsBox).filter(n => n.offsetParent && $(':scope > details > summary .bad', n));
  const goFailed = () => {
    const next = failedSteps().find(n => !at || at.compareDocumentPosition(n) & Node.DOCUMENT_POSITION_FOLLOWING);
    if (next) land(next); else toast(t('no_failed'));
  };
  // The answer to the ask on screen; pressed there, the next one's.
  const goAnswer = () => {
    const turns = $$('.turn', turnsBox), from = at ? turns.indexOf(at.closest('.turn')) : 0;
    const answers = turns.slice(Math.max(0, from)).map(n => $(':scope > .step.final', n)).filter(Boolean);
    const next = answers.find(n => n !== at) || answers[0];
    if (next) land(next); else toast(t('no_answer'));
  };
  const jumps = { top: () => { reading.scrollTop = 0; }, end: () => toEnd(), prev: step('.turn', -1), next: step('.turn', 1), answer: goAnswer, failed: goFailed };
  const rail = $('#jumps');
  function drawRail() {
    if (!rail) return;
    const turns = $$('.turn', turnsBox), i = at ? turns.indexOf(at.closest('.turn')) : 0, bad = failedSteps();
    const say = (act, text, off) => { const b = $('[data-jump="' + act + '"]', rail); $('.jn', b).textContent = text; b.disabled = off; };
    say('prev', '', turns.length < 2 && reading.scrollTop < 240);
    say('next', turns.length > 1 ? (i + 1) + '/' + turns.length : '', i >= turns.length - 1);
    say('answer', '', !$('.step.final', turnsBox));
    say('failed', bad.length || '', !bad.length);
  }
  if (rail) rail.onclick = e => { const b = e.target.closest('[data-jump]'); if (b) jumps[b.dataset.jump](); };
  const works = () => { const n = at && at.closest('.turn'); return n ? $$('.turn > .step > details', n) : []; };
  bind('j', 'key_next_step', step('.turn > .step', 1));
  bind('k', 'key_prev_step', step('.turn > .step', -1));
  bind('J', 'key_next_turn', step('.turn', 1));
  bind('K', 'key_prev_turn', step('.turn', -1));
  bind('Enter', 'key_open_step', () => { const w = at ? $$(':scope > .work', at) : [], on = w.some(d => !d.open); if (!w.length) return false; w.forEach(d => { d.open = on; }); });
  bind('o z', 'key_open_turn', () => { const w = works(), on = w.some(d => !d.open); w.forEach(d => { d.open = on; }); });
  bind('t', 'key_thinking', () => { const n = $$('details.think', turnsBox), on = n.some(d => !d.open); n.forEach(d => { d.open = on; }); if (!n.length) toast(t('no_thinking')); });
  bind('b', 'key_answers', () => setRead(root.classList.contains('answers') ? 'all' : 'answers'));
  bind('a', 'key_answer', goAnswer);
  bind('e', 'key_failed', goFailed);
  bind('g', 'key_top', jumps.top);
  bind('G', 'key_end', toEnd);
  if (page) {
    bind('/ f', 'key_find', focusOn('#find'));
    bind('n', 'key_next_hit', () => goHit(cur + 1));
    bind('N', 'key_prev_hit', () => goHit(cur - 1));
    bind('i', 'key_details', () => acts.details());
    bind('s', 'key_star', () => { const b = $('.menu [data-star]'); if (b) toggleStar(b); });
    bind('y', 'key_copy_link', acts['copy-link']);
    bind('r', 'key_refresh', () => { grow(); });
  }
  bind('[', 'key_outline', () => { acts.outline(); drawTape(); });
  keys.Escape = () => { if (words) { clearFind(); return; } if (!evidence.hidden) acts.details(); };

  /* Where the reader stopped, by address, so it holds when the session
     has grown. The tab keeps the exact place for a reload. */
  const places = () => { try { return JSON.parse(store.get('ccx-places')) || {}; } catch { return {}; } };
  if (page) addEventListener('pagehide', () => {
    const all = places(), n = at || place(); delete all[page.id];
    if (n && reading.scrollTop > 240) all[page.id] = n.dataset.key;
    store.set('ccx-places', JSON.stringify(Object.fromEntries(Object.entries(all).slice(-200))));
  });

  /* the first position: the link's, then the last one read, then the end of
     a live run or the beginning of a finished one */
  (async function begin() {
    if (page && page.openWork) $$('.work', turnsBox).slice(-20).forEach(open);
    const hash = decodeURIComponent(location.hash.slice(1));
    if (page && page.find) { find.value = page.find; await runFind(false); }
    if (hash && await goTo(hash, page && page.target ? page.target.replace(/^(step|turn)-/, '') : '')) { if (words) { const n = document.getElementById(hash); if (n) { const h = n.closest('.step'); if (h) openTo(h); } } return; }
    if (page && page.target) { land(document.getElementById(page.target)); if (words) { const n = document.getElementById(page.target); if (n && n.classList.contains('step')) { await Promise.all($$(':scope > .work', n).map(open)); openTo(n); } } return; }
    if (words) { goHit(0); return; }
    let saved = null; try { saved = page && sessionStorage.getItem(key); } catch { /* blocked */ }
    if (saved != null) { reading.scrollTop = +saved; paint(place()); return; }
    if (page && page.live) { toEnd(); paint(place()); return; }
    const left = page && places()[page.id];
    if (left && await goTo((left.includes('.') ? 'step-' : 'turn-') + left, left)) { toast(t('left_at', left)); return; }
    paint(place());
  })();
  addEventListener('hashchange', () => goTo(decodeURIComponent(location.hash.slice(1))));
}

bind('d', 'key_theme', () => { const dark = (root.getAttribute('data-theme') || (matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light')) === 'dark'; setTheme(dark ? 'light' : 'dark'); });
if (!keys['/'] && $('#global-search')) bind('/', 'key_search', focusOn('#global-search'));
bind('?', 'key_help', showKeys);
})();
