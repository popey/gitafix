package github

import (
	"path"
	"regexp"
	"strings"
)

// Rows from before repo_language was added have the repository language in
// language. Keep that fallback so an edit can remove an earlier override.
// A transfer can leave repo_language empty. Retain the issue language
// until the task or repository supplies a replacement.
const refreshContent = `title=?, description=?, detected_language=?, language_confidence=?,
    repo_language=COALESCE(repo_language,language,''),
    language=COALESCE(NULLIF(?,''),NULLIF(repo_language,''),language,'')`

// A bare filename may just name sample input. Require a repository-relative
// source path, optionally followed by a line number or range.
var inlineFile = regexp.MustCompile("`([[:alnum:]_./@-]+\\.([[:alnum:]]+))(:[0-9]+(?:-[0-9]+)?)?`")
var nonSourcePath = regexp.MustCompile(`(^|/)(dist|node_modules|tmp|fixtures?|tests?|__tests__)/|(^|/)test_|[._](test|spec)\.`)
var reproductionHeading = regexp.MustCompile(`(?i)^#+\s+((minimal|steps to|how to)\s+)?(repro(duce|duction|ducer)?|evidence)\b`)

func isSourcePath(name string) bool {
	name = path.Clean(name)
	return strings.Contains(name, "/") && !path.IsAbs(name) &&
		!strings.HasPrefix(name, "../") && !nonSourcePath.MatchString(name)
}

var sourceExtensions = map[string]string{
	"ts": "TypeScript", "tsx": "TypeScript", "js": "JavaScript", "jsx": "JavaScript",
	"py": "Python", "rb": "Ruby", "rs": "Rust", "go": "Go", "java": "Java",
	"cs": "C#", "cpp": "C++", "c": "C", "php": "PHP", "swift": "Swift",
	"kt": "Kotlin", "dart": "Dart", "scala": "Scala", "lua": "Lua",
}

var fenceNames = map[string]string{
	"typescript": "TypeScript", "javascript": "JavaScript", "python": "Python",
	"ruby": "Ruby", "rust": "Rust", "csharp": "C#", "c++": "C++", "kotlin": "Kotlin",
}

func issueLanguage(body string) string {
	if !strings.Contains(body, "```") {
		return ""
	}
	var file, snippet string
	var hasSource, hasFilename, inFence, inRepro bool
	for line := range strings.Lines(body) {
		line = strings.TrimSpace(line)
		if info, ok := strings.CutPrefix(line, "```"); ok {
			inFence = !inFence
			if !inFence || inRepro {
				continue
			}
			key := strings.ToLower(strings.TrimSpace(info))
			lang := fenceNames[key]
			if lang == "" {
				lang = sourceExtensions[key]
			}
			if lang == "" {
				continue
			}
			if snippet != "" && snippet != lang {
				return ""
			}
			snippet = lang
			continue
		}
		if inFence {
			continue
		}
		// Reproduction examples can be written in the language a tool
		// processes, even when the tool itself uses a different language.
		if strings.HasPrefix(line, "#") {
			inRepro = reproductionHeading.MatchString(line)
		}
		if inRepro {
			continue
		}
		for _, match := range inlineFile.FindAllStringSubmatch(line, -1) {
			lang := sourceExtensions[strings.ToLower(match[2])]
			if lang == "" {
				continue
			}
			if file != "" && file != lang {
				return ""
			}
			file = lang
			// A location from a stack trace can corroborate a filename
			// but should never trigger an override by itself.
			hasFilename = hasFilename || match[3] == ""
			hasSource = hasSource || isSourcePath(match[1])
		}
	}
	if inFence || !hasSource || !hasFilename || file != snippet {
		return ""
	}
	return file
}
