// Match the public web origins in backend/sources. A tracker can have a
// different issue host (Launchpad) or no repository or owner at all.
const sources = new Map([
  ['github', { host: 'github.com', name: 'GitHub', markdown: true }],
  ['gitlab', { host: 'gitlab.com', name: 'GitLab', markdown: true, api: '/api/v4/' }],
  ['codeberg', { host: 'codeberg.org', name: 'Codeberg', markdown: true, api: '/api/v1/' }],
  ['launchpad', { host: 'launchpad.net', name: 'Launchpad', issueHost: 'bugs.launchpad.net' }],
  ['sourcehut', { host: 'todo.sr.ht', name: 'SourceHut', api: '/query' }]
]);

function issueLink(source, raw) {
  if (!source || !raw) return null;
  try {
    const url = new URL(raw);
    if (url.hostname !== source.host && url.hostname !== source.issueHost) return null;
    // Require the original HTTPS origin and path, without credentials,
    // port, query, fragment or path traversal normalised by the browser.
    if (raw !== `https://${url.hostname}${url.pathname}` || url.pathname === '/' ||
        url.pathname.includes('//') || (source.api && url.pathname.startsWith(source.api))) return null;
    if (/[\\%?#\x00-\x1f\x7f]/.test(decodeURIComponent(url.pathname)) || /%2f/i.test(raw)) return null;
    return raw;
  } catch {
    return null;
  }
}

export function projectInfo(issue) {
  const { platform, host, repo, namespace, project_id } = issue;
  const service = sources.get(platform);
  const source = service?.host === host ? service : null;
  // Only separate a namespace that is an exact prefix of the display path.
  // Slashes in package or tracker names do not imply owners.
  const prefix = namespace && repo.startsWith(`${namespace}/`) ? namespace : '';
  const label = `${host} · ${repo}`;
  return {
    host, label,
    namespace: prefix,
    name: prefix ? repo.slice(prefix.length + 1) : repo,
    key: JSON.stringify([platform, host, project_id || repo]),
    source: source?.name || host,
    markdown: source?.markdown === true,
    url: issueLink(source, issue.url)
  };
}
