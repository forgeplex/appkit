package archcheck

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const migrationReviewDir = "db/migration-reviews"

// Only a single, fully qualified DROP TABLE with PostgreSQL's default RESTRICT
// behavior can be reviewed out of line. No CASCADE or multi-table operations.
const ddlReviewIdent = `(?:"[a-z_][a-z0-9_]*"|[a-z_][a-z0-9_]*)`
const ddlReviewDrop = `DROP[ \t]+TABLE[ \t]+` + ddlReviewIdent + `[ \t]*\.[ \t]*` + ddlReviewIdent

var (
	detachedDropRe     = regexp.MustCompile(`(?i)^` + ddlReviewDrop + `$`)
	detachedDropLineRe = regexp.MustCompile(`(?i)^[ \t]*` + ddlReviewDrop + `[ \t]*;[ \t]*\r?$`)
)

type ddlReview struct {
	SHA256     string          `json:"sha256"`
	DropTables []ddlDropReview `json:"drop_tables"`
}

type ddlDropReview struct {
	Line   int    `json:"line"`
	Reason string `json:"reason"`
}

// validateDDLReview accepts an explicit review of individual statements, not a
// waiver for an entire file. A bad record grants no approvals at all.
func validateDDLReview(raw, migration []byte, stmts []sqlStmt) (map[int]bool, error) {
	var review ddlReview
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&review); err != nil {
		return nil, fmt.Errorf("审查记录 JSON 无效: %w", err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, errors.New("审查记录 JSON 必须只有一个对象")
	}
	sum := sha256.Sum256(migration)
	if hex.EncodeToString(sum[:]) != review.SHA256 {
		return nil, errors.New("SHA-256 与当前迁移原始字节不符，审查记录无效")
	}
	if len(review.DropTables) == 0 {
		return nil, errors.New("drop_tables 至少需要一条审查记录")
	}

	byLine := make(map[int][]sqlStmt, len(stmts))
	for _, stmt := range stmts {
		byLine[stmt.line] = append(byLine[stmt.line], stmt)
	}
	lines := bytes.Split(migration, []byte("\n"))
	approved := make(map[int]bool, len(review.DropTables))
	for _, entry := range review.DropTables {
		if strings.TrimSpace(entry.Reason) == "" {
			return nil, fmt.Errorf("第 %d 行的审查 reason 不能为空", entry.Line)
		}
		if approved[entry.Line] {
			return nil, fmt.Errorf("第 %d 行的审查记录重复", entry.Line)
		}
		ss := byLine[entry.Line]
		// Match the original line too: a review must not rely on a comment,
		// quoting edge case, or statement fragment produced by the tokenizer.
		if len(ss) != 1 || !detachedDropRe.MatchString(ss[0].cleaned) ||
			entry.Line < 1 || entry.Line > len(lines) || !detachedDropLineRe.Match(lines[entry.Line-1]) {
			return nil, fmt.Errorf("第 %d 行必须唯一对应一条带 schema 且不含 CASCADE 的单表 DROP TABLE", entry.Line)
		}
		if ss[0].allowUnsafe {
			return nil, fmt.Errorf("第 %d 行已使用行内确认，不应另加审查记录", entry.Line)
		}
		approved[entry.Line] = true
	}
	return approved, nil
}

func readDDLReviewEntries(dir string) ([]fs.DirEntry, error) {
	path := filepath.Join(dir, migrationReviewDir)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("检查 %s: %w", migrationReviewDir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s 必须是目录且不得为符号链接", migrationReviewDir)
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, fmt.Errorf("读取 %s: %w", migrationReviewDir, err)
	}
	return entries, nil
}
