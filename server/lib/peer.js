// A configured public origin also pins the deployment to that hostname.
const vercel = /^https:\/\/[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.vercel\.app$/;
const label = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/;
export function allowsRelay(origin, env) {
  const configured = env.SHADOW_RELAY_URL;
  if (configured === undefined) return vercel.test(origin);
  if (typeof configured !== 'string' || /[^\x20-\x7e]/.test(configured)) return false;
  const target = configured.trim().toLowerCase().replace(/\/$/, '');
  if (origin !== target || !target.startsWith('https://')) return false;
  const domain = target.slice(8);
  const parts = domain.split('.');
  const top = parts.at(-1);
  return domain.length <= 253 && parts.length > 1 && parts.every(x => label.test(x))
    && /^[a-z]{2,63}$/.test(top) && !['local', 'localhost', 'internal'].includes(top);
}

// Static peers are opt-in for the legacy diagnostic and pre-pairing APIs only.
export function legacyPeer(env) {
  const value = env.WORK_PUBLIC_KEY;
  return typeof value === 'string' && /^[a-f0-9]{64}$/.test(value) && !/^0+$/.test(value) ? value : null;
}
