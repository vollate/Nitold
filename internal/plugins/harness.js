// Trusted entry point: plugin source arrives over stdin, never in the static
// local module graph. Stdout is reserved for framed protocol messages.
const enc = new TextEncoder(), dec = new TextDecoder();
async function readN(n) {
  const b = new Uint8Array(n);
  for (let off = 0; off < n;) {
    const k = await Deno.stdin.read(b.subarray(off));
    if (!k) throw Error("EOF");
    off += k;
  }
  return b;
}
async function receive() {
  const n = new DataView((await readN(4)).buffer).getUint32(0);
  if (n > 16 * 1024 * 1024) throw Error("frame limit");
  return JSON.parse(dec.decode(await readN(n)));
}
async function send(msg) {
  const data = enc.encode(JSON.stringify(msg)), head = new Uint8Array(4);
  new DataView(head.buffer).setUint32(0, data.length);
  for (const buf of [head, data]) {
    for (let off = 0; off < buf.length;) {
      off += await Deno.stdout.write(buf.subarray(off));
    }
  }
}
let tail = Promise.resolve(), id = 0;
function rpc(method, params = {}, signal) {
  const call = tail.then(async () => {
    signal?.throwIfAborted();
    const seq = ++id;
    await send({ jsonrpc: "2.0", id: seq, method, params });
    const r = await receive();
    if (r.id !== seq) throw Error("broker denied request");
    if (r.error) throw Error(r.error.message);
    return r.result;
  });
  tail = call.catch(() => {});
  if (!signal) return call;
  // Keep draining a dispatched frame to preserve protocol synchronization,
  // even if the plugin has stopped waiting for this response.
  return new Promise((resolve, reject) => {
    const abort = () => reject(signal.reason);
    signal.addEventListener("abort", abort, { once: true });
    call.then(resolve, reject).finally(() =>
      signal.removeEventListener("abort", abort)
    );
  });
}
const b64 = (b) => {
  let s = "";
  for (let i = 0; i < b.length; i += 8192) {
    s += String.fromCharCode(...b.subarray(i, i + 8192));
  }
  return btoa(s);
};
const bytes = (s) => Uint8Array.from(atob(s), (c) => c.charCodeAt(0));
async function fetchHTTP(url, options = {}) {
  const { signal, ...o } = options;
  signal?.throwIfAborted();
  if (o.body instanceof Uint8Array) {
    o.body = b64(o.body);
    o.binary = true;
  }
  if (o.multipart) {
    o.multipart = o.multipart.map((p) =>
      p.value instanceof Uint8Array
        ? { ...p, binary: true, value: b64(p.value) }
        : p
    );
  }
  const r = await rpc("http.fetch", { url, options: o }, signal);
  signal?.throwIfAborted();
  const data = bytes(r.body);
  return Object.freeze({
    ...r,
    body: undefined,
    bodyBytes: data.byteLength,
    headers: Object.freeze(r.headers),
    ok: r.status >= 200 && r.status < 300,
    text: async () => dec.decode(data),
    json: async () => JSON.parse(dec.decode(data)),
    bytes: async () => data.slice(),
  });
}
const entities = (s) =>
  s.replace(
    /&(amp|lt|gt|quot|apos|nbsp|#\d+|#x[\da-f]+);/gi,
    (_, key) => {
      const k = key.toLowerCase();
      if (k[0] !== "#") {
        return { amp: "&", lt: "<", gt: ">", quot: '"', apos: "'", nbsp: "\u00a0" }[k];
      }
      const cp = k[1] === "x" ? parseInt(k.slice(2), 16) : Number(k.slice(1));
      return cp > 0 && cp <= 0x10ffff && !(cp >= 0xd800 && cp <= 0xdfff)
        ? String.fromCodePoint(cp) : "\ufffd";
    },
  );
function parseHTML(html) {
  const root = { children: [] };
  let cur = root;
  for (
    const [tok] of String(html).matchAll(
      // Resynchronize at the next tag after a truncated attribute or quote.
      /<!--[\s\S]*?(?:-->|$)|<\/?[\w!:-]+(?=[\s/>])(?:[^<>"']|"(?:[^"<]|<(?![a-z!/]))*"|'(?:[^'<]|<(?![a-z!/]))*')*>|[^<]+|</gi,
    )
  ) {
    if (tok.startsWith("<!")) continue;
    if (tok.startsWith("</")) {
      const tag = tok.slice(2, -1).trim().toLowerCase();
      let n = cur;
      while (n.parent && n.tag !== tag) n = n.parent;
      if (n.parent) cur = n.parent;
      continue;
    }
    const start = tok.match(/^<([\w:-]+)/);
    if (!start) {
      cur.children.push(entities(tok));
      continue;
    }
    const tag = start[1].toLowerCase(), attrs = Object.create(null);
    for (
      const a of tok.slice(start[0].length, -1).matchAll(
        /([^\s=/>"']+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>"']+)))?/g,
      )
    ) attrs[a[1].toLowerCase()] = entities(a[2] ?? a[3] ?? a[4] ?? "");
    // A new anchor implicitly closes an unclosed one, including its children.
    if (tag === "a") {
      let n = cur;
      while (n.parent && n.tag !== "a") n = n.parent;
      if (n.parent) cur = n.parent;
    }
    const node = { parent: cur, tag, attrs, children: [] };
    cur.children.push(node);
    if (
      // In <a href=/g/1/a/> the final slash belongs to the unquoted URL.
      !(tok.endsWith("/>") && (tok.length === start[0].length + 2 || /[\s"']\/>$/.test(tok))) &&
      ![
        "area",
        "base",
        "br",
        "col",
        "embed",
        "hr",
        "img",
        "input",
        "link",
        "meta",
        "param",
        "source",
        "track",
        "wbr",
      ].includes(tag)
    ) cur = node;
  }
  function matches(n, s) {
    const tag = s.match(/^[\w-]+/);
    if (tag && tag[0].toLowerCase() !== n.tag) return false;
    s = s.slice(tag?.[0].length ?? 0);
    while (s) {
      const m = s.match(
        /^(?:#([\w-]+)|\.([\w-]+)|\[([\w:-]+)(?:="([^"]*)")?\])/,
      );
      if (!m) return false;
      if (
        m[1] && m[1] !== n.attrs.id ||
        m[2] && !n.attrs.class?.split(/\s+/).includes(m[2]) ||
        m[3] &&
          (!(m[3] in n.attrs) || m[4] !== undefined && m[4] !== n.attrs[m[3]])
      ) return false;
      s = s.slice(m[0].length);
    }
    return true;
  }
  // Malformed pages can nest thousands of unclosed elements. Walk in
  // document order without recursion or spreading unbounded child arrays.
  function* descendants(node, direct = false) {
    const stack = [node.children.values()];
    while (stack.length) {
      const { value, done } = stack.at(-1).next();
      if (done) { stack.pop(); continue; }
      yield value;
      if (!direct && value.children?.length) stack.push(value.children.values());
    }
  }
  function view(n) {
    function select(selector) {
      let current = [n], direct = false;
      for (const token of selector.match(/(?:\[[^\]]+\]|[^\s>\[])+|>/g) ?? []) {
        if (token === ">") {
          direct = true;
          continue;
        }
        const result = new Set();
        for (const p of current) {
          for (const c of descendants(p, direct)) {
            if (typeof c !== "string" && matches(c, token)) result.add(c);
          }
        }
        current = [...result];
        direct = false;
      }
      return current.map(view);
    }
    function text(separator = "") {
      const parts = [];
      for (const c of descendants(n)) if (typeof c === "string") parts.push(c);
      return parts.join(separator);
    }
    return Object.freeze({
      select,
      first: (s) => select(s)[0],
      text,
      attr: (name) => n.attrs?.[name.toLowerCase()] ?? null,
    });
  }
  return view(root);
}
const archive = Object.freeze({
  getMeta: () => rpc("archive.getMeta"),
  readCoverSha1: () => rpc("archive.readCoverSha1"),
  readCoverThumb: async (options) => {
    const r = await rpc("archive.readCoverThumb", options);
    return { ...r, bytes: bytes(r.bytes) };
  },
  readImageHash: (pageNo = 1) => rpc("archive.readImageHash", { pageNo }),
});
let logs = 0, logClosed = false;
const log = Object.fromEntries(
  ["info", "warn", "error"].map((level) => [level, (message, fields = {}) => {
    if (logClosed || logs >= 64 || typeof message !== "string") return;
    logs++;
    rpc("log", { level, message: message.slice(0, 1000), fields }).catch(() => {});
  }]),
);
// Stdout carries frames exclusively; ordinary console logging must not mix
// bytes into the protocol. Use the same bounded sink as the plugin SDK.
const consoleText = (value) => {
  if (typeof value === "string") return value;
  if (value == null || ["number", "bigint", "boolean"].includes(typeof value)) return String(value);
  return "[object]"; // don't serialize arbitrary objects/responses
};
for (const [method, level] of Object.entries({
  log: "info", info: "info", debug: "info", dir: "info", dirxml: "info", table: "info",
  group: "info", groupCollapsed: "info", count: "info", timeLog: "info", timeEnd: "info",
  trace: "warn", warn: "warn", error: "error",
})) {
  console[method] = (...args) => {
    if (!logClosed && logs < 64) log[level](args.slice(0, 16).map(consoleText).join(" "));
  };
}
console.assert = (ok, ...args) => { if (!ok) console.error("Assertion failed", ...args); };
// These methods have no terminal or console state to operate on here.
for (const method of ["clear", "countReset", "groupEnd", "time"]) console[method] = () => {};
Object.defineProperty(globalThis, "nitold", {
  value: Object.freeze({
    archive,
    http: Object.freeze({ fetch: fetchHTTP }),
    html: Object.freeze({ parse: parseHTML }),
    log: Object.freeze(log),
  }),
});
const failureCodes = new Set(["network_error", "auth_failed", "parse_error", "upstream_error", "timeout", "permission_denied"]);
try {
  const { source, context } = await receive();
  const { default: run } = await import(
    "data:text/javascript;base64," + b64(enc.encode(source))
  );
  const patch = await run(Object.freeze(context));
  logClosed = true;
  await tail;
  await send({ jsonrpc: "2.0", method: "result", params: patch });
} catch (error) {
  logClosed = true;
  await tail;
  let code = "execution_failed";
  try {
    const candidate = error?.code;
    if (failureCodes.has(candidate)) code = candidate;
    else if (error instanceof SyntaxError) code = "parse_error";
    else if (error?.name === "TimeoutError") code = "timeout";
  } catch { /* never publish arbitrary exception properties */ }
  await send({ jsonrpc: "2.0", method: "failed", params: code });
}
