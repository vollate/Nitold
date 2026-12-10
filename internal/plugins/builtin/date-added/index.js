function seconds(raw) {
  const text = String(raw);
  if (/^\d+$/.test(text)) {
    const n = Number(text);
    if (Number.isSafeInteger(n) && n > 0) return text.length === 13 ? Math.floor(n / 1000) : n;
  } else if (typeof raw === 'string' && /^\d{4}-\d\d-\d\d/.test(raw)) {
    const n = Math.floor(Date.parse(raw) / 1000);
    if (n > 0) return n;
  }
}

export default async function run({ config, input }) {
  const namespace = config.namespace === 'timestamp' ? 'timestamp' : 'date_added';
  const overwrite = Boolean(config.overwrite);
  const { labels } = await nitold.archive.getMeta();
  const existing = labels.filter(l => l.namespace.toLowerCase() === namespace);
  if (!overwrite && existing.some(l => /^\d+$/.test(l.value) && seconds(l.value))) return {};
  const value = String(seconds(input.timestamp) || Math.floor(Date.now() / 1000));
  const patch = { addLabels: [{ namespace, value }] };
  // Use the canonical granted namespace even when the stored display case differs.
  const old = existing.filter(l => l.value !== value).map(l => ({ namespace, value: l.value }));
  if (overwrite && old.length) patch.removeLabels = old;
  return patch;
}
