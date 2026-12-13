const namespaces = new Set(['', 'artist', 'group', 'parody', 'character', 'female', 'male', 'mixed', 'language', 'reclass', 'other', 'cosplayer', 'location', 'temp', 'source', 'uploader', 'category', 'rating', 'timestamp']);
const stripExt = s => s.replace(/\.(?:cb[rz7t]|zip|rar|7z|tar|pdf)$/i, '');
const cleanTitle = s => stripExt(s).replace(/\[[^\]]*\]|\([^)]*\)|\{[^}]*\}|【[^】]*】/g, ' ').replace(/\s+/g, ' ').trim();
const words = s => s.normalize('NFKC').toLowerCase().match(/[\p{L}\p{N}]+/gu) || [];

function gallery(text, allowBare = false) {
  if (typeof text !== 'string') return;
  const match = text.match(/\b(?:exhentai|e-hentai)\.org\/g\/(\d+)\/([a-f\d]+)\b/i) ||
    (allowBare && text.trim().match(/^(?:\/g\/)?(\d+)\/([a-f\d]+)\/?$/i));
  if (match && Number.isSafeInteger(Number(match[1]))) return match.slice(1, 3);
}

// Return the first candidate on a tie (including zero overlap).
function bestCandidate(html, title) {
  const target = words(title), tokens = new Set(target);
  let best, bestScore = -1;
  for (const a of nitold.html.parse(html).select('a')) {
    const id = gallery(a.attr('href'), true);
    if (!id) continue;
    const ws = words(a.text()), unique = new Set(ws);
    let common = 0;
    for (const w of unique) if (tokens.has(w)) common++;
    const score = ws.length && ws.join(' ') === target.join(' ') ? 2 : common / (tokens.size + unique.size - common || 1);
    if (score > bestScore) { best = id; bestScore = score; }
  }
  return best;
}

async function search(c, host, title) {
  const credentials = c.useExhentai ? 'plugin-bound' : 'omit';
  async function lookup(url, options, target) {
    const r = await nitold.http.fetch(String(url), { credentials, ...options });
    const html = await r.text();
    if (/Your IP address has been temporarily banned/i.test(html)) throw Error('IP temporarily banned');
    if (c.useExhentai && (/^image\//i.test(r.headers['content-type']) || !html.trim())) throw Error('ExHentai returned Sad Panda');
    if (!r.ok) throw Error('Gallery search failed');
    return gallery(r.url) || bestCandidate(html, target);
  }
  function query() {
    const url = new URL(`https://${host}/`);
    if (c.includeExpunged) url.searchParams.set('f_sh', 'on');
    return url;
  }
  async function byTitle() {
    const queries = new Set([title]);
    if (c.stripBrackets !== false) queries.add(cleanTitle(title));
    for (const q of queries) {
      if (!q) continue;
      const url = query();
      url.searchParams.set('f_search', c.languageFilter ? `${q} language:"${c.languageFilter}"` : q);
      if (c.extraCategories > 0) url.searchParams.set('f_cats', String(c.extraCategories));
      const hit = await lookup(url, {}, q);
      if (hit) return hit;
    }
  }
  async function byCover() {
    if (c.useCoverSearch === false) return;
    let thumb;
    try { thumb = await nitold.archive.readCoverThumb(); }
    catch { nitold.log.warn('Cover thumbnail unavailable'); return; }
    const digest = new Uint8Array(await crypto.subtle.digest('SHA-1', thumb.bytes));
    const url = query();
    url.searchParams.set('f_shash', Array.from(digest, b => b.toString(16).padStart(2, '0')).join(''));
    url.searchParams.set('fs_similar', '1'); url.searchParams.set('fs_covers', '1');
    const hit = await lookup(url, {}, title);
    if (hit) return hit;
    const multipart = [
      { name: 'sfile', value: thumb.bytes, filename: thumb.mime === 'image/webp' ? 'cover.webp' : 'cover.jpg', contentType: thumb.mime },
      { name: 'f_sfile', value: 'File Search' }, { name: 'fs_similar', value: 'on' }, { name: 'fs_covers', value: 'on' },
    ];
    if (c.includeExpunged) multipart.push({ name: 'fs_exp', value: 'on' });
    return lookup(c.useExhentai ? 'https://exhentai.org/upld/image_lookup.php' : 'https://upld.e-hentai.org/image_lookup.php', { method: 'POST', multipart }, title);
  }
  return c.searchByCoverFirst ? await byCover() || await byTitle() : await byTitle() || await byCover();
}

// gdata normally returns Unicode. Only undo a whole, lossless Latin-1
// misread of a CJK handle, never a substring, a Latin word or a URL escape.
function uploaderName(s) {
  if (/[^\x00-\xff]/.test(s) || !/[\x80-\xff]/.test(s)) return s;
  const bytes = Uint8Array.from(s, c => c.charCodeAt(0));
  try {
    const name = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(bytes);
    return /^[ -~\u3000-\u303f・ー\uff01-\uffef\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Hangul}]+$/u.test(name) ? name : s;
  } catch { return s; }
}

function metadata(g, c, path) {
  const patch = { sourceUrl: `https://${path}/`, addLabels: [] };
  const title = (c.useJapaneseTitle && g.title_jpn) || g.title;
  if (c.overwriteTitle !== false && title) {
    // Escape literal markup but leave entity references for the harness parser.
    patch.title = nitold.html.parse(`<span>${title.replaceAll('<', '&lt;')}</span>`).first('span').text();
  }
  const seen = new Set();
  function add(namespace, value) {
    namespace = namespace.trim().toLowerCase();
    value = String(value);
    // U+0085 and U+00A0 may still represent UTF-8 continuation bytes.
    if (namespace === 'uploader') value = uploaderName(value.replace(/^[ \t\r\n]+|[ \t\r\n]+$/g, ''));
    value = value.trim();
    const key = `${namespace}:${value.toLowerCase()}`;
    if (value && namespaces.has(namespace) && !seen.has(key)) { seen.add(key); patch.addLabels.push({ namespace, value }); }
  }
  for (const tag of g.tags || []) {
    const i = tag.indexOf(':');
    add(i < 0 ? '' : tag.slice(0, i), tag.slice(i + 1));
  }
  if (c.includeSourceTag !== false) add('source', path);
  if (c.includeCategoryTag !== false && g.category) add('category', g.category.toLowerCase());
  if (c.includeUploaderTag !== false && g.uploader) add('uploader', g.uploader);
  if (c.includeTimestampTag !== false && /^\d+$/.test(String(g.posted))) add('timestamp', g.posted);
  if (c.includeRatingTag && g.rating) add('rating', g.rating);
  return patch;
}

export default async function run({ config: c, input }) {
  const host = c.useExhentai ? 'exhentai.org' : 'e-hentai.org';
  let id = gallery(input.url, true) || gallery(input.galleryUrl, true);
  if (!id) {
    const meta = await nitold.archive.getMeta();
    id = [meta.sourceUrl, ...(meta.labels || []).filter(l => l.namespace.toLowerCase() === 'source').map(l => l.value), meta.title, meta.displayName].map(s => gallery(s)).find(Boolean);
    if (!id) {
      try { id = await search(c, host, meta.title?.trim() || stripExt(meta.displayName || '')); }
      catch (e) { nitold.log.warn(e.message); return {}; }
    }
  }
  if (!id) return {};
  const [gid, token] = id;
  let warning = 'E-Hentai gdata metadata unavailable';
  try {
    const r = await nitold.http.fetch('https://api.e-hentai.org/api.php', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ method: 'gdata', gidlist: [[Number(gid), token]], namespace: 1 }) });
    const data = await r.json(), g = data?.gmetadata?.[0];
    if (r.ok && !data.error && g && !g.error) return metadata(g, c, `${host}/g/${gid}/${token}`);
  } catch (e) {
    // JSON parse errors can contain response text. Only log known broker messages.
    if (['broker denied request', 'broker transport failed', 'broker request timed out'].includes(e?.message)) warning += ': ' + e.message;
  }
  nitold.log.warn(warning);
  return {};
}
