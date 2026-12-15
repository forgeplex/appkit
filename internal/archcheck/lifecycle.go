package archcheck

import "strings"

// lifecycleAssignment examines SET targets at every nesting depth. Ignore
// filters, RETURNING, quoted values and reads of the current version.
func lifecycleAssignment(sql string) bool {
	var tokens []string
	for i := 0; i < len(sql); {
		c := sql[i]
		switch {
		case c == '\'' || c == '"':
			start := i
			i++
			for i < len(sql) {
				if sql[i] != c {
					i++
					continue
				}
				i++
				if i >= len(sql) || sql[i] != c {
					break
				}
				i++
			}
			if c == '"' && i > start+1 {
				tokens = append(tokens, strings.ToUpper(sql[start+1:i-1]))
			}
		case c == '$':
			if tag, ok := matchDollarTag(sql[i:]); ok {
				end := strings.Index(sql[i+len(tag):], tag)
				if end < 0 {
					return false
				}
				i += len(tag)*2 + end
			} else {
				i++
			}
		case isIdentStart(c):
			start := i
			i++
			for i < len(sql) && isIdentPart(sql[i]) {
				i++
			}
			tokens = append(tokens, strings.ToUpper(sql[start:i]))
		default:
			if strings.ContainsRune("(),=", rune(c)) {
				tokens = append(tokens, string(c))
			}
			i++
		}
	}
	depth := 0
	active := map[int]bool{}
	for _, word := range tokens {
		a, ok := active[depth]
		switch word {
		case "SET":
			active[depth] = true
		case "(":
			if ok && a {
				active[depth+1] = true
			}
			depth++
		case ")":
			delete(active, depth)
			depth--
		case "=":
			if ok {
				active[depth] = false
			}
		case ",":
			if ok {
				active[depth] = true
			}
		case "WHERE", "RETURNING", "FROM", "WHEN":
			delete(active, depth)
		case "LIFECYCLE_STATE", "LIFECYCLE_VERSION":
			if ok && a {
				return true
			}
		}
	}
	return false
}
