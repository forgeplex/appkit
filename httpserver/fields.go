package httpserver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/contract/wire"
)

// JSONFields reads the generated binding exactly once. The ordinary JSON
// protocol distinguishes an omitted filter from a present empty value.
func JSONFields(r *http.Request, binding map[string]string, rules map[string]wire.Rule) (map[string]string, error) {
	if len(r.URL.RawQuery) > 8192 {
		return nil, apperr.InvalidArgument("query 过长")
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, apperr.InvalidArgument("query 无效")
	}
	result := make(map[string]string, len(binding))
	bodyFields := map[string]wire.Rule{}
	for _, field := range slices.Sorted(maps.Keys(binding)) {
		src := binding[field]
		location, name, _ := strings.Cut(src, ".")
		switch location {
		case "path":
			result[field] = r.PathValue(name)
		case "query":
			if rules[field].Optional && len(q[name]) == 0 {
				continue
			}
			if len(q[name]) == 0 && (rules[field].Default != "" || rules[field].Cursor) {
				result[field] = rules[field].Default
				continue
			}
			if len(q[name]) != 1 {
				return nil, apperr.InvalidArgument("query 字段必须恰好出现一次").WithDetail("field", field)
			}
			result[field] = q.Get(name)
			q.Del(name)
		case "body":
			bodyFields[name] = rules[field]
		default:
			return nil, fmt.Errorf("httpserver: 未知输入来源 %q", location)
		}
	}
	if len(q) > 0 {
		return nil, apperr.InvalidArgument("存在未声明的 query 字段")
	}
	var data []byte
	if r.Body != nil {
		data, err = io.ReadAll(io.LimitReader(r.Body, wire.FieldLimit+1))
		if err != nil {
			return nil, apperr.InvalidArgument("无法读取请求体")
		}
		if len(data) > wire.FieldLimit {
			return nil, apperr.New(apperr.CodeInvalidArgument, http.StatusRequestEntityTooLarge, "请求体过大")
		}
	}
	if len(bodyFields) == 0 {
		if len(data) > 0 {
			return nil, apperr.InvalidArgument("该操作不接受请求体")
		}
	} else {
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" {
			return nil, apperr.InvalidArgument("请求体需要 application/json")
		}
		body, err := wire.DecodeFields(data, bodyFields)
		if err != nil {
			if name, ok := apperr.From(err).Details()["field"].(string); ok {
				for field, src := range binding {
					key, _, _ := strings.Cut(name, ".")
					key, _, _ = strings.Cut(key, "[")
					if src == "body."+key {
						return nil, apperr.From(err).WithDetail("field", field+name[len(key):])
					}
				}
			}
			return nil, err
		}
		for field, src := range binding {
			if name, ok := strings.CutPrefix(src, "body."); ok {
				if value, present := body[name]; present {
					result[field] = value
				}
			}
		}
	}
	for _, field := range slices.Sorted(maps.Keys(result)) {
		rule := rules[field]
		val := result[field]
		if rule.Nullable && (val == wire.NullValue || (val == "null" && (rule.Composite() || rule.IsTypedScalar() || rule.IsRaw()))) && strings.HasPrefix(binding[field], "body.") {
			continue
		}
		if rule.IsRaw() || rule.Composite() {
			continue
		}
		if rule.IsTypedScalar() {
			if err := validateTypedQueryScalar(field, val, rule); err != nil {
				return nil, err
			}
			continue
		}
		if rule.AllowEmpty {
			if !wire.ValidText(val) {
				return nil, apperr.InvalidArgument("输入值包含非法字符").WithDetail("field", field)
			}
			continue
		}
		if !wire.ValidInput(val) && !(rule.Cursor && val == "") {
			return nil, apperr.InvalidArgument("输入值为空或无效").WithDetail("field", field)
		}
	}
	return result, nil
}

func validateTypedQueryScalar(field, val string, rule wire.Rule) error {
	if _, err := wire.DecodeFields([]byte(`{"v":`+val+`}`), map[string]wire.Rule{"v": {
		Type: rule.Type,
		Min:  rule.Min,
		Max:  rule.Max,
	}}); err != nil {
		return apperr.InvalidArgument("输入值类型或范围不符合契约").WithDetail("field", field)
	}
	return nil
}

// PublicScalar limits generated responses to primitive values. In particular
// a nested object, JSON marshaler or embedded struct cannot expose extra keys.
func PublicScalar[T interface {
	string | bool | int | int32 | int64 | uint | uint32 | uint64 | float64
}](v T) any {
	return v
}

// WriteFields serializes only explicitly projected scalar fields.
func WriteFields(w http.ResponseWriter, status int, values map[string]any) {
	writeEnvelope(w, status, values, nil, nil)
}

// WriteOutput serializes a validated operation output struct inside the standard data envelope.
func WriteOutput(w http.ResponseWriter, status int, out any) {
	writeEnvelope(w, status, out, nil, nil)
}

// CheckNoReplayOrQuery rejects query strings, Idempotency-Key, and optionally X-Action-Auth-ID.
func CheckNoReplayOrQuery(r *http.Request, rejectConfirm bool, msg string) error {
	if len(r.Header.Values("Idempotency-Key")) != 0 ||
		(rejectConfirm && len(r.Header.Values("X-Action-Auth-ID")) != 0) ||
		r.URL.RawQuery != "" || r.URL.ForceQuery {
		return apperr.InvalidArgument("%s", msg)
	}
	return nil
}

// CaptureBody tees r.Body into a buffer so confirmation checks can hash the original payload.
func CaptureBody(r *http.Request) (*http.Request, *bytes.Buffer) {
	var buf bytes.Buffer
	if r.Body != nil {
		r = r.WithContext(r.Context())
		r.Body = io.NopCloser(io.TeeReader(r.Body, &buf))
	}
	return r, &buf
}

// WritePage is used only by generated list and report handlers.
func WritePage(w http.ResponseWriter, items any, metadata map[string]string) {
	writeEnvelope(w, http.StatusOK, items, metadata, nil)
}

// WriteReport sends a generated report with a validated summary for the
// entire selection. The summary is independent of the current page.
func WriteReport(w http.ResponseWriter, items any, metadata map[string]string, summary any) {
	writeEnvelope(w, http.StatusOK, items, metadata, summary)
}

func writeEnvelope(w http.ResponseWriter, status int, values any, metadata map[string]string, summary any) {
	writeJSON(w, status, struct {
		Data       any               `json:"data"`
		Pagination map[string]string `json:"pagination,omitempty"`
		Summary    any               `json:"summary,omitempty"`
	}{values, metadata, summary})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	data, err := json.Marshal(body)
	if err != nil {
		apperr.WriteProblem(w, apperr.From(err))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}
