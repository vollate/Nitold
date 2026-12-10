export default async function login({ config }) {
  const ex = config.verifyExhentai !== false;
  const url = ex ? 'https://exhentai.org/' : 'https://e-hentai.org/uconfig.php';
  let r;
  try {
    r = await nitold.http.fetch(url, { credentials: 'plugin-bound', headers: { Accept: 'text/html' } });
  } catch {
    // A login redirect outside the approved hosts is not followed by the broker.
    return { ok: false, message: 'Could not verify login (check cookies, HTTP grants, and connectivity)' };
  }
  const html = await r.text();
  if (ex && (/^image\//i.test(r.headers['content-type']) || !html.trim())) {
    return { ok: false, message: 'ExHentai returned Sad Panda (check ipb_member_id, ipb_pass_hash, and igneous cookies)' };
  }
  if (/Your IP address has been temporarily banned/i.test(html)) {
    return { ok: false, message: 'IP temporarily banned by E-Hentai/ExHentai' };
  }
  if (ex) {
    const ok = r.ok && /ExHentai\.org|\bitg\b|\bsearchbox\b/i.test(html);
    return { ok, message: ok ? 'ExHentai login verified (cookies refreshed if updated)' : 'ExHentai gallery listing not found' };
  }
  const ok = r.ok && r.url.split('?')[0] === url && !/need to be logged in|must be logged in|please log in/i.test(html) && /settings|configuration|uconfig/i.test(html);
  return { ok, message: ok ? 'E-Hentai login verified' : 'E-Hentai settings unavailable (check login cookies)' };
}
