package issues

import "testing"

const webTask = "Change `frontend/pages/account.tsx` to match `frontend/pages/home.tsx`.\n\n```tsx\nconst busy = loading\n```"

func TestIssueLanguage(t *testing.T) {
	for _, test := range []struct{ body, want string }{
		{webTask, "TypeScript"},
		{"Change `src/app.py`\r\n```Python\r\nprint(42)\r\n```", "Python"},
		{"See `src/main.ts` only", ""},
		{"```tsx\nconst filename = `file.tsx`\n```", ""},
		{webTask + "\nAlso modify `service.py`", ""},
		{webTask + "\n```python\nprint(42)\n```", ""},
		{"Update `src/app.py`\n```ts\nexample\n```", ""},
		{"Try `test.js` as input.\n```js\ninvalid input\n```", ""},
		{"Save `/tmp/repro.py`.\n```python\nprint(1)\n```", ""},
		{"See `packages/sdk/dist/client.js`.\n```js\nrun()\n```", ""},
		{"Check `src/view.ts`.\n## Steps to reproduce\n```ts\nrun()\n```", ""},
		{"### Minimal repro\n" + webTask, ""},
		{"## How to reproduce?\n" + webTask, ""},
		{"### Evidence\n" + webTask, ""},
		{"Update `../outside/page.tsx`.\n```tsx\nrender()\n```", ""},
		{"Update `src/page.test.tsx`.\n```tsx\nrender()\n```", ""},
		{"## Reproduction\n```python\nrun()\n```\n## Fix\n" + webTask, "TypeScript"},
		{"Add this regression in `tests/basic/test_input.cpp`.\n```cpp\nrun();\n```", ""},
		{"Trace: `src/cli.py:50-54`.\n```py\nrun()\n```", ""},
		{"Edit `cli.py` at `src/cli.py:50-54`.\n```py\nrun()\n```", "Python"},
		{webTask + "\nAlso edit `api/service.py:30`", ""},
	} {
		if got := issueLanguage(test.body); got != test.want {
			t.Errorf("issueLanguage(%q) = %q, want %q", test.body, got, test.want)
		}
	}
}
