package gen

import (
	"fmt"
	"strconv"

	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/page"
)

// Paginated operations declare the fields of one row. Only the generator
// supplies transport metadata, so list and report cannot mix protocols.
func (o Operation) Paginated() bool { return o.Action == "list" || o.Action == "report" }

func (o *Operation) paginate() error {
	for _, key := range []string{"items", "limit", "cursor", "next_cursor", "page", "total"} {
		if _, exists := o.Input[key]; exists {
			return fmt.Errorf("分页字段 %s 由框架生成", key)
		}
		for _, src := range o.Input {
			if src == "query."+key {
				return fmt.Errorf("分页参数 %s 由框架生成", key)
			}
		}
	}
	if o.Rules == nil {
		o.Rules = map[string]wire.Rule{}
	}
	row := wire.Rule{Fields: map[string]wire.Rule{}}
	for _, key := range o.Output {
		if _, alsoInput := o.Input[key]; alsoInput {
			return fmt.Errorf("分页筛选字段与行字段重名 %s", key)
		}
		row.Fields[key] = o.Rules[key]
		delete(o.Rules, key)
	}
	items := wire.Rule{Items: &row, MaxItems: page.MaxLimit}
	if err := items.Check(); err != nil {
		return err
	}
	o.Rules["items"] = items
	o.Input["limit"] = "query.limit"
	o.Rules["limit"] = wire.Rule{Format: "integer", Min: "1", Max: strconv.Itoa(page.MaxLimit), Default: strconv.Itoa(page.DefaultLimit)}
	if o.Action == "list" {
		o.Input["cursor"] = "query.cursor"
		o.Rules["cursor"] = wire.Rule{Cursor: true, MaxLength: 2048}
		o.Rules["next_cursor"] = o.Rules["cursor"]
		o.Output = []string{"items", "next_cursor"}
	} else {
		o.Input["page"] = "query.page"
		o.Rules["page"] = wire.Rule{Format: "integer", Min: "1", Max: "2147483647", Default: "1"}
		o.Rules["total"] = wire.Rule{Format: "integer", Min: "0", Max: "9223372036854775807"}
		o.Output = []string{"items", "total"}
	}
	return nil
}

func (o Operation) RowType() string { return goShape(*o.Rules["items"].Items) }
