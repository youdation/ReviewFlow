package skills

import (
	"path/filepath"
	"sort"
	"strings"
)

// DetectLanguages 从变更文件路径推断语言，用于选择对应的审查技能。
func DetectLanguages(paths []string) []string {
	found := make(map[string]bool)
	for _, p := range paths {
		ext := strings.ToLower(filepath.Ext(p))
		switch ext {
		case ".go":
			found["go"] = true
		case ".ts", ".tsx", ".vue":
			found["typescript"] = true
		case ".js", ".jsx", ".mjs", ".cjs":
			found["javascript"] = true
		case ".py":
			found["python"] = true
		case ".java":
			found["java"] = true
		case ".rs":
			found["rust"] = true
		}
	}
	out := make([]string, 0, len(found))
	for k := range found {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
