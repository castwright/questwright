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

const EVENTS = ['feed', 'level', 'online', 'boss', 'raid', 'moves', 'fight', 'delve', 'town', 'hero', 'reset'];

// stream opens the event stream from lastID. The browser reconnects by itself
// after a drop, but gives up on an error status (429, a restarting proxy), so
// that case is retried here from the last event seen.
export function stream(lastID, on) {
  let last = lastID, wait = 2000, es;
  const open = () => {
    es = new EventSource(`api/stream?last_id=${last}`);
    es.onopen = () => { wait = 2000; on.up?.(); };
    es.onerror = () => {
      on.down?.();
      if (es.readyState !== EventSource.CLOSED) return;
      setTimeout(open, wait);
      wait = Math.min(wait * 2, 60000);
    };
    for (const name of EVENTS) {
      es.addEventListener(name, (e) => {
        if (e.lastEventId) last = e.lastEventId;
        on[name]?.(JSON.parse(e.data || 'null'));
      });
    }
  };
  open();
}
