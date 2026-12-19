import { marked } from 'marked';
import DOMPurify from 'dompurify';

// Issue bodies come from third parties. Keep formatting and HTTPS links,
// but never fetch embedded resources or allow forms or inline styles.
export function renderMarkdown(text, fallback) {
  return DOMPurify.sanitize(marked.parse(text || fallback || '', { breaks: true, gfm: true }), {
    ALLOWED_TAGS: ['p', 'br', 'strong', 'em', 'del', 'code', 'pre', 'blockquote', 'hr',
      'ol', 'ul', 'li', 'a', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'table', 'thead',
      'tbody', 'th', 'tr', 'td', 'details', 'summary', 'kbd'],
    ALLOWED_ATTR: ['href', 'title'],
    ALLOW_DATA_ATTR: false,
    ALLOW_ARIA_ATTR: false,
    ALLOWED_URI_REGEXP: /^https:\/\//i
  });
}
