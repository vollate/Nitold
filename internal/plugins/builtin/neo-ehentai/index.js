const namespaces = new Set(['', 'artist', 'group', 'parody', 'character', 'female', 'male', 'mixed', 'language', 'reclass', 'other', 'cosplayer', 'location', 'temp', 'source', 'uploader', 'category', 'rating', 'timestamp']);
const publicHost = 'e-hentai.org', privateHost = 'exhentai.org', uploadHost = 'upld.e-hentai.org';
const stripExt = s => s.trim().replace(/\.(?:cb[rz7t]|zip|rar|7z|tar|pdf)$/i, '').trim();
const squashSpace = s => s.replace(/\s+/g, ' ').trim();
const words = s => s.normalize('NFKC').toLowerCase().match(/[\p{L}\p{N}]+/gu) || [];
// ANeo-EHentai 2.8 get_tags: remove a translation badge even when the
// marker is in the middle. Leave all other qualifiers in the search term.
function cleanTitle(s) {
  return squashSpace(s
    .replace(/[\[【(][^\]】)]*(?:汉化|漢化|翻译|翻訳|中国語|Chinese)[^\]】)]*[\]】)]/gi, '')
    .replace(/[\[【(]DL版[\]】)]/gi, '')
    .replace(/[❤♥★☆♡]/g, ''));
}

// URI::Escape::uri_escape_utf8 encodes spaces inside each term as %20.
// Only the separators between the title and additional filters are '+'.
function escapeTerm(s) {
  return encodeURIComponent(s).replace(/[!'()*]/g, ch => `%${ch.charCodeAt(0).toString(16).toUpperCase()}`);
}

function safeGid(s) {
  return (typeof s === 'string' || typeof s === 'number') && /^\d{1,16}$/.test(s) && Number.isSafeInteger(Number(s)) && Number(s) > 0 ? Number(s) : undefined;
}
function galleryPath(path, host) {
  const m = path.match(/^\/g\/(\d+)\/([a-f\d]{1,64})\/?$/i);
  const gid = m && safeGid(m[1]);
  if (gid) return { gid, token: m[2].toLowerCase(), host };
}
function parseURL(value, base) {
  try { return new URL(value, base); } catch { return undefined; }
}
function galleryURL(value, base, allowShort = false) {
  if (typeof value !== 'string' || !value.trim()) return;
  value = value.trim();
  if (allowShort) {
    const m = value.match(/^(?:\/g\/)?(\d+\/[a-f\d]+\/?)$/i);
    if (m) return galleryPath(`/g/${m[1]}`, new URL(base).hostname);
  }
  if (/^(?:e-hentai|exhentai)\.org\//i.test(value)) value = `https://${value}`;
  const url = parseURL(value, base);
  if (!url || !['http:', 'https:'].includes(url.protocol) || url.username || url.password || url.port || ![publicHost, privateHost].includes(url.hostname)) return;
  return galleryPath(url.pathname, url.hostname);
}
function embeddedGallery(title) {
  const m = stripExt(title).match(/(?:^|[\s[(【])((?:https?:\/\/)?(?:e-hentai|exhentai)\.org\/g\/\d+\/[a-f\d]+\/?)(?=$|[\s\])】,])/i);
  return m && galleryURL(m[1]);
}

function trace(stage, event, fields = {}) {
  nitold.log.info('NeoEHentai lookup', { stage, event, ...fields });
}
const failureKind = {
  network_error: 'network_error', network_timeout: 'timeout',
  authentication_required: 'auth_failed', access_denied: 'auth_failed',
  request_denied: 'permission_denied', bound_request_denied: 'permission_denied',
  rate_limited: 'upstream_error', http_error: 'upstream_error', api_error: 'upstream_error', gallery_error: 'upstream_error',
  invalid_search_response: 'parse_error', invalid_search_results: 'parse_error', invalid_json: 'parse_error',
  invalid_payload: 'parse_error', invalid_metadata: 'parse_error', identity_mismatch: 'parse_error',
};
function fail(stage, code, fields = {}) {
  // Never emit exception messages, titles, queries, URLs, hashes or response bodies.
  nitold.log.error('NeoEHentai lookup failed', { stage, event: 'error', code, ...fields });
  throw Object.assign(Error(`NeoEHentai ${stage}: ${code}`), { code: failureKind[code] || 'execution_failed' });
}
async function request(stage, url, options, fields = {}) {
  let r;
  try { r = await nitold.http.fetch(String(url), { timeoutMs: 6500, ...options }); }
  catch (e) {
    const code = e?.message === 'broker request timed out' ? 'network_timeout' :
      e?.message === 'broker authentication failed' ? 'authentication_required' :
      e?.message === 'broker denied request' ? (options.credentials === 'plugin-bound' ? 'bound_request_denied' : 'request_denied') : 'network_error';
    return fail(stage, code, fields);
  }
  if (!r.ok) {
    const status = Number.isInteger(r.status) && r.status >= 100 && r.status <= 599 ? r.status : 0;
    const code = status === 429 ? 'rate_limited' : status === 401 || status === 403 ? 'access_denied' : 'http_error';
    return fail(stage, code, { ...fields, status });
  }
  return r;
}

// The SDK has no parent() or CSS :has(). Walk result anchors, not arbitrary links.
// A visible title lives in .glink (on or inside the anchor), not in the cover link.
function parseResults(html, base, host) {
  const dom = nitold.html.parse(html.replace(/<(script|style)\b[^>]*>[\s\S]*?<\/\1\s*>/gi, ''));
  const rows = dom.select('.glink');
  if (!rows.length) {
    const empty = /^no (?:hits|results|matches|(?:unexpunged |matching )?galleries)(?: (?:were )?found)?[.!]?$/i;
    if ([dom, ...dom.select('p'), ...dom.select('.itg')].some(n => empty.test(squashSpace(n.text())))) return [];
    return null;
  }
  const results = new Map();
  for (const a of dom.select('a[href]')) {
    const name = a.attr('class')?.split(/\s+/).includes('glink') ? a.text() : a.first('.glink')?.text();
    if (name == null) continue;
    const id = galleryURL(a.attr('href'), base);
    if (!id || id.host !== host) continue;
    const key = `${id.gid}/${id.token}`;
    if (!results.has(key)) results.set(key, { ...id, name });
  }
  return results.size ? [...results.values()] : null;
}

// A series can share most of its words with the wrong chapter. Match entire
// normalized titles, or a distinctive full alternate title / one-sided author
// badge. Never break a tie by result order.
function titleKey(s) { return words(s).join(' '); }
function titleCore(s) {
  // Numeric prefixes and chapter/volume badges can distinguish actual works.
  return s.replace(/^(?:(?:\[[^\[\]\p{N}]+\]|【[^【】\p{N}]+】)\s*)+/u, prefix =>
    /\b(?:chapter|episode|part|vol(?:ume)?)\b|[巻卷話话]/iu.test(prefix) ? prefix : '',
  );
}
function distinctive(s) {
  const w = words(s);
  return (w.length >= 2 && w.join('').length >= 6) ||
    (/[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Hangul}]/u.test(s) && w.join('').length >= 4);
}
const aliases = s => s.split(/\s+\|\s+/).map(titleKey);
function chooseTitle(results, target, tidy) {
  const original = titleKey(stripExt(target)), name = tidy(target), key = titleKey(name), core = titleKey(titleCore(name));
  const titles = aliases(name);
  let hit, best = 0, tied = false;
  for (const result of results) {
    const otherName = tidy(result.name), otherKey = titleKey(otherName), otherCore = titleKey(titleCore(otherName));
    const otherTitles = aliases(otherName);
    const aliasMatch = (titles.length === 1 && otherTitles.includes(key) && distinctive(key)) ||
      (otherTitles.length === 1 && titles.includes(otherKey) && distinctive(otherKey));
    const authorMatch = tidy !== stripExt && core === otherCore && distinctive(core) && (key === core || otherKey === otherCore);
    const score = !key || !otherKey ? 0 : original === titleKey(stripExt(result.name)) ? 4 : key === otherKey ? 3 :
      aliasMatch ? 2 : authorMatch ? 1 : 0;
    if (score > best) { hit = result; best = score; tied = false; }
    else if (score && score === best) tied = true;
  }
  return { hit: tied ? undefined : hit, reason: tied ? 'ambiguous' : 'title_mismatch' };
}

function artistTag(labels) {
  // The greedy prefix in the Perl tag-list match selects the last artist.
  const artist = labels.filter(l => l.namespace?.toLowerCase() === 'artist').at(-1)?.value;
  if (typeof artist !== 'string') return;
  const name = artist.split(',')[0].trim();
  if (/^[\x20-\x7e]+$/.test(name)) return name;
}

async function search(c, host, meta, labels, loginLinked) {
  const base = `https://${host}/`;
  const credentials = c.useExhentai || loginLinked ? 'plugin-bound' : 'omit';
  const title = stripExt(meta.title || '') || stripExt(meta.displayName || '');
  const tidy = c.stripBrackets === false ? stripExt : cleanTitle;
  const cleaned = tidy(title);
  const gid = c.searchByGid && cleaned.match(/\[(\d+)\]/)?.[1];
  const first = results => ({ hit: results[0] });
  // Keep [gid] in the actual query as in Perl, not in the optional title comparison.
  const matchTitle = gid ? title.replace(`[${gid}]`, ' ') : title;
  const selectTitle = c.strictMatch ? results => chooseTitle(results, matchTitle, tidy) : first;
  async function lookup(stage, url, select, fields = {}, options = {}) {
    trace(stage, 'start', fields);
    if (String(url).length > 8192) return fail(stage, 'query_too_long', fields);
    const r = await request(stage, url, { credentials, ...options }, fields);
    const type = r.headers['content-type'] || '';
    let html;
    try { html = await r.text(); }
    catch { return fail(stage, 'invalid_search_response', fields); }
    if (/Your IP address has been(?: temporarily)? banned|excessive pageloads|You are opening (?:too many|pages too fast)/i.test(html)) return fail(stage, 'rate_limited', fields);
    const expectedUpload = stage === 'cover_upload' && host === publicHost && uploadHost;
    const final = parseURL(r.url);
    if (/(?:^|\/)(?:login|signin)\.php$/i.test(final?.pathname || '') ||
        (host === privateHost && (final?.hostname !== host || /^image\//i.test(type) || !html.trim()))) {
      return fail(stage, 'authentication_required', fields);
    }
    if (!final || final.protocol !== 'https:' || (final.hostname !== host && final.hostname !== expectedUpload) ||
        !html.trim() || (type && !/^(?:text\/html|application\/xhtml\+xml)(?:\s*;|$)/i.test(type))) {
      return fail(stage, 'invalid_search_response', fields);
    }
    const direct = galleryURL(r.url);
    let results;
    try {
      if (direct) {
        const dom = nitold.html.parse(html);
        const name = dom.first('#gn')?.text().trim() || dom.first('#gj')?.text().trim();
        if (name) results = [{ ...direct, name }];
      } else results = parseResults(html, base, host);
    } catch { return fail(stage, 'invalid_search_results', fields); }
    if (!results?.length && /you (?:(?:need|have) to|must) (?:be logged in|log in)|please (?:log|sign) in|sad panda/i.test(html)) {
      return fail(stage, 'authentication_required', fields);
    }
    if (!results) return fail(stage, 'invalid_search_results', fields);
    const { hit, reason } = results.length ? select(results) : { reason: 'empty' };
    trace(stage, hit ? 'hit' : 'miss', { ...fields, candidates: results.length, ...(hit ? {} : { reason }) });
    return hit;
  }
  async function byGid() {
    const url = `${base}?f_search=${escapeTerm(`gid:${gid}`)}`;
    return lookup('gid', url, c.strictMatch ? results => ({
      hit: results.find(r => r.gid === safeGid(gid)), reason: 'gid_mismatch',
    }) : first);
  }
  async function byTitle() {
    if (!words(cleaned).length) { trace('title', 'skip', { reason: 'missing_title' }); return; }
    const language = squashSpace(typeof c.languageFilter === 'string' ? c.languageFilter : '');
    if (language && !/^[\p{L}\p{N}][\p{L}\p{N} -]{0,63}$/u.test(language)) return fail('title', 'invalid_language_filter');
    const artist = artistTag(labels);
    const categories = Number(c.extraCategories);
    for (const lang of language ? [language, ''] : ['']) {
      if (language && !lang) trace('title', 'fallback', { reason: 'without_language' });
      let url = `${base}?advsearch=1&f_sfu=on&f_sft=on&f_sfl=on&f_search=${escapeTerm(cleaned)}`;
      if (artist) url += `+${escapeTerm(`artist:${artist}`)}`;
      if (lang) url += `+${escapeTerm(`language:${lang}`)}`;
      if (c.includeExpunged) url += '&f_sh=on';
      if (Number.isInteger(categories) && categories > 0 && categories <= 1023) url += `&f_cats=${categories}`;
      const hit = await lookup('title', url, selectTitle, {
        languageFiltered: Boolean(lang), artistFiltered: Boolean(artist), expunged: Boolean(c.includeExpunged),
      });
      if (hit) return hit;
    }
  }
  async function byCover() {
    trace('cover', 'start');
    // LANraragi hashes the extracted cover file, NOT its resized thumbnail.
    // The broker reads the original; the sandbox receives only the digest.
    if (typeof nitold.archive.readCoverSha1 !== 'function') {
      trace('cover', 'skip', { code: 'cover_sdk_unavailable' });
      return;
    }
    let digest;
    try {
      digest = await nitold.archive.readCoverSha1();
      if (!/^[a-f0-9]{40}$/.test(digest)) throw Error();
    } catch (e) {
      trace('cover', 'skip', { code: e?.message === 'broker denied request' ? 'cover_permission_denied' : 'cover_unavailable' });
      return;
    }
    const url = new URL(base);
    url.searchParams.set('f_shash', digest);
    url.searchParams.set('fs_similar', 'on'); url.searchParams.set('fs_covers', 'on');
    const select = results => results.length === 1 ? first(results) : selectTitle(results);
    const hit = await lookup('cover_hash', url, select);
    if (hit) return hit;
    if (c.allowCoverUpload !== true) {
      trace('cover_upload', 'skip', { reason: 'not_enabled' });
      return;
    }
    let thumb;
    try {
      thumb = await nitold.archive.readCoverThumb();
      if (!thumb.bytes?.length || !['image/jpeg', 'image/webp'].includes(thumb.mime)) throw Error();
    } catch {
      trace('cover_upload', 'skip', { code: 'thumbnail_unavailable' });
      return;
    }
    trace('cover_upload', 'fallback', { reason: 'cover_hash_miss' });
    const multipart = [
      { name: 'sfile', value: thumb.bytes, filename: thumb.mime === 'image/webp' ? 'cover.webp' : 'cover.jpg', contentType: thumb.mime },
      { name: 'f_sfile', value: 'File Search' }, { name: 'fs_similar', value: 'on' }, { name: 'fs_covers', value: 'on' },
    ];
    if (c.includeExpunged) multipart.push({ name: 'fs_exp', value: 'on' });
    return lookup('cover_upload', c.useExhentai ? `${base}upld/image_lookup.php` : `https://${uploadHost}/image_lookup.php`, select, {}, {
      method: 'POST', multipart, credentials: c.useExhentai ? 'plugin-bound' : 'omit',
    });
  }
  // Worst case: 2 cover lookups + 1 gid + 2 title + 1 gdata. Redirects
  // also consume the broker budget; there are no retries of failed requests.
  const useCover = c.useCoverSearch ?? c.searchByCoverFirst ?? false;
  const coverFirst = c.searchByCoverFirst !== false;
  if (coverFirst && useCover) {
    const hit = await byCover();
    if (hit) return hit;
    trace('search', 'fallback', { reason: 'cover_no_match' });
  }
  if (gid) {
    const hit = await byGid();
    if (hit) return hit;
  }
  const titleHit = await byTitle();
  if (titleHit || coverFirst || !useCover) return titleHit;
  trace('search', 'fallback', { reason: 'title_no_match' });
  return byCover();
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

function metadata(g, c, path, hasSourceTag) {
  const patch = { sourceUrl: `https://${path}/`, addLabels: [] };
  const title = (c.useJapaneseTitle && g.title_jpn?.trim()) || g.title;
  if (c.overwriteTitle !== false && title) {
    // Escape literal markup but leave entity references for the harness parser.
    const decoded = nitold.html.parse(`<span>${title.replaceAll('<', '&lt;')}</span>`).first('span').text();
    if (decoded.trim()) patch.title = decoded;
  }
  const seen = new Set();
  function add(namespace, value) {
    namespace = namespace.trim().toLowerCase();
    value = String(value);
    // U+0085 and U+00A0 may still represent UTF-8 continuation bytes.
    if (namespace === 'uploader') value = uploaderName(value.replace(/^[ \t\r\n]+|[ \t\r\n]+$/g, ''));
    value = value.trim();
    const key = `${namespace}:${value.normalize('NFKC').toLowerCase()}`;
    if (key === ':untag') return;
    if (value && namespaces.has(namespace) && !seen.has(key)) { seen.add(key); patch.addLabels.push({ namespace, value }); }
  }
  for (const tag of g.tags || []) {
    const i = tag.indexOf(':');
    add(i < 0 ? '' : tag.slice(0, i), tag.slice(i + 1));
  }
  if (c.includeSourceTag !== false && !hasSourceTag) add('source', path);
  if (c.includeCategoryTag !== false && g.category) add('category', g.category.toLowerCase());
  if (c.includeUploaderTag !== false && g.uploader) add('uploader', g.uploader);
  if (c.includeTimestampTag !== false && /^\d+$/.test(String(g.posted))) add('timestamp', g.posted);
  if (c.includeRatingTag && g.rating) add('rating', g.rating);
  return patch;
}

async function getMetadata(id) {
  const stage = 'gdata';
  trace(stage, 'start');
  const r = await request(stage, `https://${publicHost}/api.php`, {
    method: 'POST', credentials: 'omit', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ method: 'gdata', gidlist: [[id.gid, id.token]], namespace: 1 }),
  });
  let data;
  try { data = await r.json(); } catch { return fail(stage, 'invalid_json'); }
  if (!data || typeof data !== 'object' || Array.isArray(data)) return fail(stage, 'invalid_payload');
  if ('error' in data) return fail(stage, 'api_error');
  const g = data.gmetadata?.[0];
  if (!Array.isArray(data.gmetadata) || data.gmetadata.length !== 1 || !g || typeof g !== 'object' || Array.isArray(g)) return fail(stage, 'invalid_metadata');
  if ('error' in g) return fail(stage, 'gallery_error');
  if (('gid' in g && safeGid(g.gid) !== id.gid) || ('token' in g && g.token !== id.token)) return fail(stage, 'identity_mismatch');
  if (!Array.isArray(g.tags) || g.tags.some(tag => typeof tag !== 'string') ||
      ['title', 'title_jpn', 'category', 'uploader'].some(k => k in g && typeof g[k] !== 'string')) return fail(stage, 'invalid_metadata');
  return g;
}

export default async function run({ config: c = {}, input = {}, loginLinked = false }) {
  const host = c.useExhentai ? privateHost : publicHost;
  const base = `https://${host}/`;
  const explicit = [input.url, input.galleryUrl].find(x => typeof x === 'string' && x.trim());
  let id, labels = [];
  if (explicit) {
    id = galleryURL(explicit, base, true);
    if (!id) return fail('input', 'invalid_gallery_reference');
    trace('input', 'hit');
  } else {
    let meta;
    try { meta = await nitold.archive.getMeta(); }
    catch { return fail('archive', 'metadata_unavailable'); }
    labels = meta.labels || [];
    id = galleryURL(meta.sourceUrl);
    if (!id) {
      const sources = new Map();
      for (const l of labels) {
        const ref = l.namespace?.toLowerCase() === 'source' && galleryURL(l.value);
        if (ref) sources.set(`${ref.gid}/${ref.token}`, ref);
      }
      if (sources.size === 1) [id] = sources.values();
      if (sources.size > 1) trace('source', 'skip', { reason: 'conflicting_sources' });
    }
    if (id) trace('source', 'hit');
    else {
      id = embeddedGallery(meta.title || '') || embeddedGallery(meta.displayName || '');
      trace('source', id ? 'hit' : 'miss', id ? { reference: 'title_or_filename' } : {});
    }
    if (!id) id = await search(c, host, meta, labels, loginLinked);
  }
  if (!id) { trace('lookup', 'no_match'); return {}; }
  const g = await getMetadata(id);
  const path = `${id.host}/g/${id.gid}/${id.token}`;
  const hasSourceTag = labels.some(l => {
    if (l.namespace?.toLowerCase() !== 'source') return false;
    const other = galleryURL(l.value);
    return other?.host === id.host && other.gid === id.gid && other.token === id.token;
  });
  let patch;
  try { patch = metadata(g, c, path, hasSourceTag); }
  catch { return fail('gdata', 'invalid_metadata'); }
  if (patch.addLabels.length > 256 || patch.addLabels.some(l => l.value.includes('\0') || [...l.value.normalize('NFKC')].length > 500) ||
      patch.title && (patch.title.includes('\0') || [...patch.title].length > 2000 || [...patch.title.normalize('NFKC')].length > 2000)) {
    return fail('gdata', 'invalid_metadata');
  }
  trace('gdata', 'hit');
  return patch;
}
