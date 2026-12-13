// Package wire enforces the ordinary operation string wire format.
package wire

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/forgeplex/appkit/apperr"
)

const FieldLimit = 1 << 20

// ReadFields accepts exactly the required operation fields in one bounded object.
// An operation without a request requires a completely empty body.
func ReadFields(r io.Reader, fields []string) (map[string]string, error) {
	if r == nil {
		r = strings.NewReader("")
	}
	data, err := io.ReadAll(io.LimitReader(r, FieldLimit+1))
	if err != nil {
		return nil, apperr.InvalidArgument("无法读取请求体")
	}
	if len(fields) == 0 && len(data) == 0 {
		return nil, nil
	}
	if len(fields) == 0 {
		return nil, apperr.InvalidArgument("该操作不接受请求体")
	}
	return DecodeFields(data, fields)
}

// ValidInput rejects empty, invalid UTF-8 and NUL-containing strings.
func ValidInput(v string) bool {
	return strings.TrimSpace(v) != "" && utf8.ValidString(v) && !strings.ContainsRune(v, 0)
}

// DecodeFields is also used by the generated Inbox adapter. The token stream
// keeps duplicate keys observable, including differently escaped spellings.
func DecodeFields(data []byte, fields []string) (map[string]string, error) {
	return decode(data, fields, FieldLimit)
}

// DecodeReply uses the unary RPC response budget rather than the request limit.
func DecodeReply(data []byte, fields []string) (map[string]string, error) {
	return decode(data, fields, 4<<20)
}

func decode(data []byte, fields []string, limit int) (map[string]string, error) {
	invalid := apperr.InvalidArgument("需要完整、字段唯一且无额外内容的 JSON 字符串对象")
	if len(data) > limit || !utf8.Valid(data) || !pairedEscapes(data) {
		return nil, invalid
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, invalid
	}
	declared := make(map[string]bool, len(fields))
	for _, name := range fields {
		declared[name] = true
	}
	out := make(map[string]string, len(fields))
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok || !declared[key] {
			return nil, invalid
		}
		if _, exists := out[key]; exists {
			return nil, invalid.WithDetail("field", key)
		}
		var val string
		if err := dec.Decode(&val); err != nil || !ValidInput(val) {
			return nil, invalid.WithDetail("field", key)
		}
		out[key] = val
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, invalid
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, invalid
	}
	if len(declared) != len(fields) {
		return nil, invalid
	}
	if len(out) != len(fields) {
		fields = slices.Clone(fields)
		slices.Sort(fields)
	}
	for _, key := range fields {
		if _, ok := out[key]; !ok {
			return nil, invalid.WithDetail("field", key)
		}
	}
	return out, nil
}

// encoding/json substitutes U+FFFD for unpaired UTF-16 escapes. Check those
// before decoding so two different payloads cannot collapse to the same value.
func pairedEscapes(data []byte) bool {
	for len(data) > 0 {
		i := bytes.IndexByte(data, '\\')
		if i < 0 {
			return true
		}
		data = data[i+1:]
		if len(data) == 0 {
			return false
		}
		if data[0] != 'u' {
			data = data[1:]
			continue
		}
		if len(data) < 5 {
			return false
		}
		n, err := strconv.ParseUint(string(data[1:5]), 16, 16)
		if err != nil {
			return false
		}
		data = data[5:]
		if n < 0xd800 || n > 0xdfff {
			continue
		}
		if n > 0xdbff || len(data) < 6 || data[0] != '\\' || data[1] != 'u' {
			return false
		}
		low, err := strconv.ParseUint(string(data[2:6]), 16, 16)
		if err != nil || low < 0xdc00 || low > 0xdfff {
			return false
		}
		data = data[6:]
	}
	return true
}
