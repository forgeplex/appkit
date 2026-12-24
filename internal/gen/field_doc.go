package gen

import (
	"strings"
)

// Documentation travels alongside the wire rules. It is not a validator,
// is never generated as executable code, and does not affect DTO equality.
type fieldDoc struct {
	text   string
	fields fieldDocs
}

type fieldDocs map[string]fieldDoc

// Keep Go-style immediately adjacent // comments with their field even
// when formatting sorts the members. Other comments stay file comments.
func (p *syntaxParser) fieldComment(trailing bool) string {
	lines := p.commentLines
	if len(lines) == 0 {
		return ""
	}
	comments := p.file.comments
	start := len(comments) - len(lines)
	lo, hi := len(lines), len(lines)
	if trailing {
		if lines[0] != p.previousLine || !strings.HasPrefix(comments[start], "//") {
			return ""
		}
		lo, hi = 0, 1
	} else {
		for lo > 0 && lines[lo-1] == p.s.Position.Line-(hi-lo)-1 && strings.HasPrefix(comments[start+lo-1], "//") {
			lo--
		}
	}
	text := strings.Join(comments[start+lo:start+hi], "\n")
	p.file.comments = append(comments[:start+lo], comments[start+hi:]...)
	p.commentLines = append(lines[:lo], lines[hi:]...)
	return text
}

func (d fieldDoc) description() string {
	lines := strings.Split(d.text, "\n")
	for i, s := range lines {
		lines[i] = strings.TrimSpace(strings.TrimPrefix(s, "//"))
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
func (d fieldDoc) format(indent string) string {
	if d.text == "" {
		return ""
	}
	return indent + strings.ReplaceAll(d.text, "\n", "\n"+indent) + "\n"
}
