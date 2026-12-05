package pgx

import "context"

type Identifier []string

func (Identifier) Sanitize() string { return "" }

type Tx interface {
	Exec(context.Context, string, ...any)
}

type Batch struct{}

func (*Batch) Queue(string, ...any) {}
