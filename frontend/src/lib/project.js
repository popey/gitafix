// Match the public web origins in backend/sources. A tracker can have a
// different issue host (Launchpad) or no repository or owner at all.
const sources = new Map([
  ['github', { host: 'github.com', name: 'GitHub', markdown: true }],
  ['gitlab', { host: 'gitlab.com', name: 'GitLab', markdown: true, api: /^\/api\/v4(?:\/|$)/ }],
  ['codeberg', { host: 'codeberg.org', name: 'Codeberg', markdown: true, api: /^\/api\/v1(?:\/|$)/ }],
  ['launchpad', { host: 'launchpad.net', name: 'Launchpad', issueHost: 'bugs.launchpad.net' }],
  ['sourcehut', { host: 'todo.sr.ht', name: 'SourceHut', api: /^\/query/ }]
]);

function issueLink(source, raw) {
  if (!source || !raw) return null;
  try {
    const url = new URL(raw);
    if (url.hostname !== source.host && url.hostname !== source.issueHost) return null;
    const path = decodeURIComponent(url.pathname);
    if (path.endsWith('/') || path.includes('//') || /[\\%?#\p{Cc}]/u.test(path) || source.api?.test(path)) {
      return null;
    }

    // Match Go's net/url path escaping, including punctuation that encodeURI
    // leaves literal. Comparing the original rejects credentials, ports,
    // query strings, fragments and noncanonical or normalised paths.
    const escaped = encodeURI(path).replace(/[!'()*]/g, c => '%' + c.charCodeAt(0).toString(16).toUpperCase());
    return raw === `https://${url.hostname}${escaped}` ? raw : null;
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
