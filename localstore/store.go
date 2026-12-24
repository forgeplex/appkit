// Package localstore manages one embedded database owned by a host.
// The target links only its selected database/sql driver.
package localstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
)

type Engine string

const (
	SQLite Engine = "sqlite"
	DuckDB Engine = "duckdb"
)

type Store struct{ db *sql.DB }
type migration struct{ name, body, sum string }

var filename = regexp.MustCompile(`^[0-9]{6}_[a-z][a-z0-9_]*\.sql$`)

func plan(src fs.FS, engine Engine) ([]migration, error) {
	if engine != SQLite && engine != DuckDB || src == nil {
		return nil, errors.New("localstore: select engine and migrations")
	}
	entries, err := fs.ReadDir(src, string(engine))
	if err != nil {
		return nil, err
	}
	var files []migration
	for _, entry := range entries {
		name := entry.Name()
		if !filename.MatchString(name) || !entry.Type().IsRegular() || !strings.HasPrefix(name, fmt.Sprintf("%06d_", len(files)+1)) {
			return nil, fmt.Errorf("localstore: unexpected migration %q", name)
		}
		data, err := fs.ReadFile(src, string(engine)+"/"+name)
		if err != nil {
			return nil, err
		}
		if len(strings.TrimSpace(string(data))) == 0 {
			return nil, fmt.Errorf("localstore: empty migration %q", name)
		}
		files = append(files, migration{name, string(data), fmt.Sprintf("%x", sha256.Sum256(data))})
	}
	if len(files) == 0 {
		return nil, errors.New("localstore: empty migration set")
	}
	return files, nil
}

// Open checks the full applied prefix before executing any new migration.
// Migrations are trusted, embedded, transaction-safe SQL for this engine.
func Open(ctx context.Context, engine Engine, dsn string, src fs.FS) (*Store, error) {
	files, err := plan(src, engine)
	if err != nil {
		return nil, err
	}
	return open(ctx, engine, dsn, func(tx Executor) error { return migrate(ctx, tx, files) })
}

// OpenSQLiteReadOnly opens an existing SQLite file without running migrations.
// It checks the applied migration prefix if a ledger exists. For a legacy file
// without a ledger, the caller must check which application tables are present.
// Pass a filesystem path, not a DSN. SQLite still observes uncheckpointed WAL data.
func OpenSQLiteReadOnly(ctx context.Context, path string, src fs.FS) (*Store, error) {
	if strings.TrimSpace(path) == "" || strings.ContainsRune(path, 0) {
		return nil, errors.New("localstore: invalid SQLite path")
	}
	files, err := plan(src, SQLite)
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// A Windows drive letter belongs in the path (file:///C:/...), never the host.
	uriPath := "/" + strings.TrimPrefix(filepath.ToSlash(abs), "/")
	// Apply both restrictions on every connection, including pool replacements.
	u := url.URL{Scheme: "file", Path: uriPath, RawQuery: "mode=ro&_pragma=query_only(ON)&_pragma=busy_timeout(5000)"}
	return open(ctx, SQLite, u.String(), func(tx Executor) error {
		var kind string
		err := tx.QueryRowContext(ctx, "SELECT type FROM main.sqlite_schema WHERE name='appkit_local_migrations' COLLATE NOCASE").Scan(&kind)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if kind != "table" {
			return errors.New("localstore: invalid SQLite migration ledger")
		}
		_, err = appliedPrefix(ctx, tx, files)
		return err
	})
}

func open(ctx context.Context, engine Engine, dsn string, initialize func(Executor) error) (*Store, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("localstore: missing database location")
	}
	db, err := sql.Open(string(engine), dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	store := &Store{db}
	if err := store.Atomic(ctx, initialize); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return store, nil
}

func migrate(ctx context.Context, tx Executor, files []migration) error {
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS appkit_local_migrations(version INTEGER PRIMARY KEY, filename VARCHAR NOT NULL, checksum VARCHAR NOT NULL)`); err != nil {
		return err
	}
	applied, err := appliedPrefix(ctx, tx, files)
	if err != nil {
		return err
	}
	for i := applied; i < len(files); i++ {
		f := files[i]
		if _, err := tx.ExecContext(ctx, f.body); err != nil {
			return fmt.Errorf("localstore: migration %s: %w", f.name, err)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO appkit_local_migrations (version,filename,checksum) VALUES (?,?,?)", i+1, f.name, f.sum); err != nil {
			return err
		}
	}
	return nil
}

func appliedPrefix(ctx context.Context, tx Executor, files []migration) (int, error) {
	rows, err := tx.QueryContext(ctx, "SELECT version,filename,checksum FROM appkit_local_migrations ORDER BY version")
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	applied := 0
	for rows.Next() {
		var version int
		var name, sum string
		if err := rows.Scan(&version, &name, &sum); err != nil {
			return 0, err
		}
		if version != applied+1 || applied >= len(files) || files[applied].name != name || files[applied].sum != sum {
			return 0, fmt.Errorf("localstore: migration history mismatch at %d", version)
		}
		applied++
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	return applied, rows.Close()
}

func (s *Store) Close() error { return s.db.Close() }

// Atomic serializes operations on this handle. It does not coordinate other stores.
func (s *Store) Atomic(ctx context.Context, fn func(Executor) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(bound{tx}); err != nil {
		return err
	}
	return tx.Commit()
}

// Executor exposes statements but not transaction or pool ownership.
type Executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	// Scan the returned row inside the Atomic callback. Missing rows yield sql.ErrNoRows.
	QueryRowContext(context.Context, string, ...any) *sql.Row
}
type bound struct{ tx *sql.Tx }

func (b bound) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return b.tx.ExecContext(ctx, q, args...)
}
func (b bound) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return b.tx.QueryContext(ctx, q, args...)
}

func (b bound) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	return b.tx.QueryRowContext(ctx, q, args...)
}
