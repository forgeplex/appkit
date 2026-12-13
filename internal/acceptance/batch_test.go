package acceptance

import (
	"github.com/forgeplex/appkit/internal/assembly"
	"path/filepath"
	"testing"
)

func TestGeneratedBatch(t *testing.T) {
	w := newWorkspace(t)
	dir := w.project(t, "t", false, true)
	write(t, filepath.Join(dir, assembly.APIFile), []byte(`version: 1
operations:
  - name: CreateBatch
    kind: command
    method: POST
    path: /t/v1/batches
    input: {batch: body.order}
    output: [batch]
    rules:
      batch:
        fields:
          lines:
            min_items: 1
            max_items: 3
            items:
              fields:
                cost: {format: decimal, precision: 8, scale: 2}
    permission: t:create
    success: 201
    inbox: t.batch.create.v1
`))
	for _, suffix := range []string{"", "_test"} {
		write(t, filepath.Join(dir, "internal/t/usecase_createbatch"+suffix+".go"), render(t, "batch"+suffix+".go.tmpl", nil))
	}
	if err := assembly.Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	w.validate(t, dir)
}
