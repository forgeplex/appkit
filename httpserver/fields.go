package httpserver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/forgeplex/appkit/apperr"
)

const fieldLimit = 1 << 20

// JSONFields reads the generated binding exactly once. The ordinary JSON
// protocol accepts required string fields. Everything else needs an explicit
// protocol extension, never a fallback to decoding an arbitrary Go object.
func JSONFields(r *http.Request, binding map[string]string) (map[string]string, error) {
	if len(r.URL.RawQuery) > 8192 {
		return nil, apperr.InvalidArgument("query 过长")
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, apperr.InvalidArgument("query 无效")
	}
	result := make(map[string]string, len(binding))
	var bodyFields []string
	for field, src := range binding {
		location, name, _ := strings.Cut(src, ".")
		switch location {
		case "path":
			result[field] = r.PathValue(name)
		case "query":
			if len(q[name]) != 1 {
				return nil, apperr.InvalidArgument("query 字段必须恰好出现一次")
			}
			result[field] = q.Get(name)
			q.Del(name)
		case "body":
			bodyFields = append(bodyFields, name)
		default:
			return nil, fmt.Errorf("httpserver: 未知输入来源 %q", location)
		}
	}
	if len(q) > 0 {
		return nil, apperr.InvalidArgument("存在未声明的 query 字段")
	}
	var data []byte
	if r.Body != nil {
		data, err = io.ReadAll(io.LimitReader(r.Body, fieldLimit+1))
		if err != nil {
			return nil, apperr.InvalidArgument("无法读取请求体")
		}
		if len(data) > fieldLimit {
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
		body, err := DecodeFields(data, bodyFields)
		if err != nil {
			return nil, err
		}
		for field, src := range binding {
			if name, ok := strings.CutPrefix(src, "body."); ok {
				result[field] = body[name]
			}
		}
	}
	for _, v := range result {
		if !validInput(v) {
			return nil, apperr.InvalidArgument("输入值为空或无效")
		}
	}
	return result, nil
}

func validInput(v string) bool {
	return strings.TrimSpace(v) != "" && utf8.ValidString(v) && !strings.ContainsRune(v, 0)
}

// DecodeFields is also used by the generated Inbox adapter. The token stream
// keeps duplicate keys observable, including differently escaped spellings.
func DecodeFields(data []byte, fields []string) (map[string]string, error) {
	invalid := apperr.InvalidArgument("需要完整、字段唯一且无额外内容的 JSON 字符串对象")
	if len(data) > fieldLimit || !utf8.Valid(data) {
		return nil, invalid
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, invalid
	}
	out := make(map[string]string, len(fields))
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok || len(out) >= len(fields) {
			return nil, invalid
		}
		if _, exists := out[key]; exists {
			return nil, invalid
		}
		var val string
		if err := dec.Decode(&val); err != nil || !validInput(val) {
			return nil, invalid
		}
		out[key] = val
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') || len(out) != len(fields) {
		return nil, invalid
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, invalid
	}
	for _, key := range fields {
		if _, ok := out[key]; !ok {
			return nil, invalid
		}
	}
	return out, nil
}

// PublicScalar limits generated responses to primitive values. In particular
// a nested object, JSON marshaler or embedded struct cannot expose extra keys.
func PublicScalar[T interface {
	string | bool | int | int32 | int64 | uint | uint32 | uint64
}](v T) any {
	return v
}

// WriteFields serializes only explicitly projected scalar fields.
func WriteFields(w http.ResponseWriter, status int, values map[string]any) {
	data, err := json.Marshal(values)
	if err != nil {
		apperr.WriteProblem(w, apperr.From(err))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}
