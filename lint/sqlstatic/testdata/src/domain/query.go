package domain

import (
	"context"
	"fmt"
	pg "github.com/jackc/pgx/v5"
)

func queries(ctx context.Context, tx pg.Tx, table string, batch *pg.Batch) {
	tx.Exec(ctx, "select id from "+table)                 // want "不要内联拼接动态 SQL"
	tx.Exec(ctx, fmt.Sprintf("select id from %s", table)) // want "不要内联拼接动态 SQL"
	(*pg.Batch).Queue(batch, "select id from "+table)     // want "不要内联拼接动态 SQL"
	tx.Exec(ctx, "select id from "+pg.Identifier{table}.Sanitize()+" where id=$1", 1)
	tx.Exec(ctx, "select id "+"from items")
	tx.Exec(ctx, "select id from items where id=$1", table)
	//appkit:ignore sqlstatic -- argument is checked by external validator
	tx.Exec(ctx, "select id from "+table)
}
