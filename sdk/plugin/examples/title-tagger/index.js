// @ts-check
export default async function run() {
  const { title } = await nitold.archive.getMeta();
  const match = /^\[([^\]()]+?)\s*\(([^)]+)\)\]\s*(.+?)\s*\[([^\]]+)\]$/.exec(
    title.trim(),
  );
  if (!match) return {};
  const [, group, artist, cleanTitle, language] = match;
  return {
    title: cleanTitle.trim(),
    addLabels: Object.entries({ group, artist, language }).map((
      [namespace, value],
    ) => ({ namespace, value: value.trim() })),
  };
}
