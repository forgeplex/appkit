package scaffold

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"github.com/forgeplex/appkit/internal/assembly"
)

const schemaToolHeader = assembly.SchemaToolHeader

func SchemaToolFiles() (map[string][]byte, error) { return assembly.SchemaToolFiles() }

// InstallSchemaTool only replaces its own generated files. It does not modify
// migrations, sqlc configuration, dependencies or any database.
func InstallSchemaTool(dir string) error {
	var err error
	dir, err = filepath.Abs(dir)
	if err != nil {
		return err
	}
	files, err := SchemaToolFiles()
	if err != nil {
		return err
	}
	for path := range files {
		abs := filepath.Join(dir, filepath.FromSlash(path))
		for ancestor := abs; ancestor != filepath.Clean(dir); ancestor = filepath.Dir(ancestor) {
			info, err := os.Lstat(ancestor)
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			if err == nil && info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("refuse schema tool symlink: %s", ancestor)
			}
			if filepath.Dir(ancestor) == ancestor {
				return fmt.Errorf("invalid schema tool repository path: %s", dir)
			}
		}
		body, err := os.ReadFile(abs)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil && !bytes.HasPrefix(body, []byte(schemaToolHeader)) {
			return fmt.Errorf("refuse to overwrite handwritten schema tool: %s", path)
		}
	}
	return writeRenderedFiles(dir, files)
}
