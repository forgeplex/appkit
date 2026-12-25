package gen

import (
	"bytes"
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
		// Operation.validate already checked optionality at the declaration
		// boundary. Check the generated envelope's depth and width without
		// treating the top-level object as a nested optional declaration.
		field := o.Rules[key]
		if field.Fields != nil {
			field.Optional = false
			field.Nullable = false
		}
		row.Fields[key] = field
	}
	items := wire.Rule{Items: &row, MaxItems: page.MaxLimit}
	if err := items.Check(); err != nil {
		return err
	}
	for _, key := range o.Output {
		row.Fields[key] = o.Rules[key]
		delete(o.Rules, key)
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
		if o.Summary != nil {
			if _, exists := o.Input["summary"]; exists {
				return fmt.Errorf("summary 与报表输入重名")
			}
			summary := wire.Rule{Fields: o.Summary}
			if err := summary.Check(); err != nil {
				return fmt.Errorf("summary: %w", err)
			}
			if err := validateNames(summary); err != nil {
				return fmt.Errorf("summary: %w", err)
			}
			o.Rules["summary"] = summary
			o.Output = append(o.Output, "summary")
		}
	}
	return nil
}

func (o Operation) RowType() string {
	name, _ := goRule(*o.Rules["items"].Items, "", fieldDoc{})
	return name
}

// renderPageDecoder reuses the contract row and the request's page bounds.
// RPC keeps its flat reply. Only an HTTP caller sees data and pagination.
func renderPageDecoder(b *bytes.Buffer, o Operation) {
	metadata := pageMetadata(o)
	summary := ""
	if o.Summary != nil {
		summary = `,"summary":` + ruleSource(o.Rules["summary"])
	}
	fmt.Fprintf(b, `
// Decode%[1]sPage validates a successful HTTP response against the sent page request.
func Decode%[1]sPage(data []byte, req %[1]sRequest)(%[1]sReply,error){
    var zero, out %[1]sReply
    if err:=req.validateInput();err!=nil{return zero,err}
    invalid:=apperr.New("INVALID_OUTPUT",500,"分页响应不符合契约")
    fields,err:=wire.DecodeReply(data,map[string]wire.Rule{"data":%[2]s,"pagination":%[3]s%[4]s})
    if err!=nil{return zero,invalid}
    var meta map[string]string
    if wire.Bind(fields["pagination"],&meta)!=nil||meta["limit"]!=req.Limit{return zero,invalid}
    n,err:=strconv.Atoi(req.Limit)
    if err!=nil||wire.Bind(fields["data"],&out.Items)!=nil||len(out.Items)>n{return zero,invalid}
`, o.Name, ruleSource(o.Rules["items"]), ruleSource(wire.Rule{Fields: metadata}), summary)
	if o.Summary != nil {
		b.WriteString("if wire.Bind(fields[\"summary\"],&out.Summary)!=nil{return zero,invalid}\n")
	}
	if o.Action == "list" {
		b.WriteString("out.NextCursor=meta[\"next_cursor\"]\n")
	} else {
		b.WriteString(`
    if meta["page"]!=req.Page{return zero,invalid}
    out.Total=meta["total"]
    total,err:=strconv.ParseInt(out.Total,10,64)
    if err!=nil||total<int64(len(out.Items)){return zero,invalid}
`)
	}
	b.WriteString("return out,nil\n}\n")
}
func pageMetadata(o Operation) map[string]wire.Rule {
	metadata := map[string]wire.Rule{"limit": o.Rules["limit"]}
	if o.Action == "list" {
		metadata["next_cursor"] = o.Rules["next_cursor"]
	} else {
		metadata["page"] = o.Rules["page"]
		metadata["total"] = o.Rules["total"]
	}
	return metadata
}
