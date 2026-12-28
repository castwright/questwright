// The world's live API: snapshots, POSTs, and one event stream that survives
// drops. URLs are relative to /w/<id>/.

export class HTTPError extends Error {
  constructor(status, message) { super(message); this.status = status; }
}

async function call(url, opts) {
  const res = await fetch(url, { credentials: 'same-origin', ...opts });
  if (!res.ok) throw new HTTPError(res.status, `${url}: ${res.status}`);
  return res.json();
}

export const get = (path) => call(`api/${path}`);

// login is null when the server has no sign-in configured.
export async function login() {
  try {
    return await call('/login/me');
  } catch (e) {
    if (e.status === 404) return null;
    throw e;
  }
}

export const post = (url, csrf, body) => call(url, {
  method: 'POST',
  headers: { 'X-CSRF-Token': csrf, 'Content-Type': 'application/json', Accept: 'application/json' },
  body: body === undefined ? undefined : JSON.stringify(body),
});

const EVENTS = ['feed', 'level', 'online', 'boss', 'raid', 'moves', 'fight', 'delve', 'town', 'duel', 'hero', 'reset'];

// The server says something every 15s, if only a ping. A connection this quiet is
// dead, even if nobody's told the browser: a router forgot it, or we were asleep.
const QUIET = 45000;

// stream opens the event stream from lastID. The browser reconnects by itself
// after a drop, but gives up on an error status (429, a restarting proxy), so
// that case is retried here from the last event seen. It returns what gives the
// ID of the last event.
export function stream(lastID, on) {
  let last = lastID, wait = 2000, es, quiet, again;
  const alive = () => {
    clearTimeout(quiet);
    quiet = setTimeout(() => {
      if (es.readyState !== EventSource.OPEN) on.down?.(); // it never got through
      es.close();
      open();
    }, QUIET);
  };
  const open = () => {
    alive();
    es = new EventSource(`api/stream?last_id=${last}`);
    es.onopen = () => { alive(); wait = 2000; on.up?.(); };
    es.addEventListener('ping', alive);
    es.onerror = () => {
      on.down?.();
      if (es.readyState !== EventSource.CLOSED) return;
      clearTimeout(quiet);
      again = setTimeout(open, wait);
      wait = Math.min(wait * 2, 60000);
    };
    for (const name of EVENTS) {
      es.addEventListener(name, (e) => {
        alive();
        if (e.lastEventId) last = e.lastEventId;
        on[name]?.(JSON.parse(e.data || 'null'));
      });
    }
  };
  // Browsers keep a page you've left, for the Back button, and its stream with it.
  // A few of those use up every connection it will make to one site.
  addEventListener('pagehide', () => { clearTimeout(quiet); clearTimeout(again); es.close(); });
  addEventListener('pageshow', (e) => { if (e.persisted) open(); });
  open();
  return () => Number(last);
}
