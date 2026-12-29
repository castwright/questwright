// The optional embedded player. Nothing loads from Twitch or YouTube until the
// viewer asks for it.
import { el } from './dom.js';

const NAMES = { twitch: 'Twitch', youtube: 'YouTube', kick: 'Kick' };
const CROWD = 12; // the most streams to link to
const URLS = {
  twitch: (c) => `https://www.twitch.tv/${encodeURIComponent(c)}`,
  youtube: (c) => `https://www.youtube.com/channel/${encodeURIComponent(c)}/live`,
  kick: (c) => `https://kick.com/${encodeURIComponent(c)}`,
};

const script = (src) => new Promise((resolve, reject) => {
  const s = document.createElement('script');
  s.src = src;
  s.onload = resolve;
  s.onerror = () => reject(new Error(`couldn't load ${src}`));
  document.head.append(s);
});

const open = {
  async twitch(box, channel) {
    if (!window.Twitch?.Player) await script('https://player.twitch.tv/js/embed/v1.js');
    box.id = 'player';
    const p = new window.Twitch.Player('player', { channel, width: '100%', height: '100%', parent: [location.hostname] });
    return () => ({ playing: !p.isPaused(), muted: p.getMuted() });
  },
  async youtube(box, channel) {
    if (!window.YT?.Player) {
      const ready = new Promise((resolve) => { window.onYouTubeIframeAPIReady = resolve; });
      await script('https://www.youtube.com/iframe_api');
      await ready;
    }
    const q = new URLSearchParams({ channel, enablejsapi: '1', origin: location.origin });
    const frame = el('iframe', { src: `https://www.youtube.com/embed/live_stream?${q}`, title: 'YouTube player', allow: 'autoplay; encrypted-media; picture-in-picture; fullscreen' });
    box.append(frame);
    const p = new window.YT.Player(frame);
    return () => ({ playing: p.getPlayerState() === 1, muted: p.isMuted() });
  },
};

export class Watch {
  constructor(root) {
    this.root = root;
    this.read = null;
  }

  // state is what the heartbeat reports, or null with no player open.
  state() {
    try {
      return this.read ? this.read() : null;
    } catch {
      return null; // the player isn't ready yet
    }
  }

  // render links to the world's streams. When several streamers share it, that's the
  // ones who are live, by name.
  render(all) {
    const crowd = new Set(all.map((c) => c.platform)).size < all.length;
    const channels = crowd ? all.filter((c) => c.live).slice(0, CROWD) : all;
    const key = JSON.stringify(channels.map((c) => [c.platform, c.channel]));
    if (key === this.key) return; // don't tear down a playing video
    this.key = key;
    this.root.hidden = !channels.length;
    const links = el('div', { class: 'links' });
    const box = el('div');
    for (const c of channels) {
      links.append(el('a', { class: 'btn', href: URLS[c.platform](c.channel), target: '_blank', rel: 'noopener' }, `Watch ${crowd ? `${c.title || c.channel} ` : ''}on ${NAMES[c.platform]}`));
      if (open[c.platform] && !crowd) {
        const b = el('button', { type: 'button', class: 'here' }, channels.length > 1 ? `Play ${NAMES[c.platform]} here` : 'Play it here');
        b.onclick = () => this.show(c, box);
        links.append(b);
      }
    }
    this.root.replaceChildren(links, box);
  }

  async show(c, box) {
    this.read = null;
    const frame = el('div', { class: 'frame' });
    const inner = el('div');
    frame.append(inner);
    box.replaceChildren(frame);
    try {
      const read = await open[c.platform](inner, c.channel);
      if (frame.isConnected) this.read = read;
    } catch {
      if (frame.isConnected) box.replaceChildren(el('p', { class: 'sub' }, `The ${NAMES[c.platform]} player didn't load. An ad blocker can do that. The link above still works.`));
    }
  }
}
