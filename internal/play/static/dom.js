// el builds an element. Text always goes in as text, never as markup: hero
// names and feed lines come from strangers.
export function el(tag, attrs = {}, ...kids) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (v === false || v == null) continue;
    e.setAttribute(k, v === true ? '' : v);
  }
  e.append(...kids.flat().filter((k) => k != null && k !== false && k !== ''));
  return e;
}

export const $ = (id) => document.getElementById(id);

export const num = (n) => Number(n || 0).toLocaleString();

export function dur(secs) {
  let s = Math.max(0, Math.round(secs));
  const d = Math.floor(s / 86400), h = Math.floor(s / 3600) % 24, m = Math.floor(s / 60) % 60;
  s %= 60;
  if (d) return `${d}d ${h}h`;
  if (h) return `${h}h ${m}m`;
  if (m) return `${m}m ${String(s).padStart(2, '0')}s`;
  return `${s}s`;
}

export function ago(ts) {
  const s = Date.now() / 1000 - ts;
  if (s < 10) return 'just now';
  if (s < 60) return `${Math.floor(s)}s ago`;
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  return `${Math.floor(s / 86400)}d ago`;
}

export function bar(kind, now, max) {
  const fill = el('i');
  const pct = max > 0 ? Math.max(0, Math.min(100, (now / max) * 100)) : 0;
  fill.style.width = `${pct}%`;
  return el('div', { class: `bar ${kind}${kind === 'hp' && pct < 30 ? ' low' : ''}`, 'aria-hidden': 'true' }, fill);
}
