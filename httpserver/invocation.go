package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/contract/wire"
)

// Invocation is the bounded JSON transport used by generated V2 capability
// operations. Authorization precedes body reads. The generated Service checks
// the same scope again before calling the capability.
func Invocation[I, O any](log *slog.Logger, limitMiB int, check func(context.Context) error, call func(context.Context, I) (O, error)) http.Handler {
	if limitMiB < 1 || limitMiB > 64 || check == nil || call == nil {
		panic("invalid invocation binding")
	}
	limit := int64(limitMiB) << 20
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := check(r.Context()); err != nil {
			WriteError(log, w, err)
			return
		}
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" || r.URL.RawQuery != "" || r.Body == nil {
			WriteError(log, w, apperr.InvalidArgument("expected JSON body without query parameters"))
			return
		}
		tooLarge := func() {
			WriteError(log, w, apperr.New("REQUEST_TOO_LARGE", http.StatusRequestEntityTooLarge, "request body too large"))
		}
		if r.ContentLength > limit {
			tooLarge()
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
		if int64(len(raw)) > limit {
			tooLarge()
			return
		}
		raw = bytes.Trim(raw, " \t\r\n")
		if err != nil || len(raw) == 0 || raw[0] != '{' || !utf8.Valid(raw) || !uniqueDocument(raw, wire.Rule{}) {
			WriteError(log, w, apperr.InvalidArgument("invalid JSON object"))
			return
		}
		var input I
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		decoder.UseNumber()
		if err := decoder.Decode(&input); err != nil {
			WriteError(log, w, apperr.InvalidArgument("invalid capability request"))
			return
		}
		out, err := call(r.Context(), input)
		if err != nil {
			WriteError(log, w, err)
			return
		}
		writeEnvelope(w, http.StatusOK, out, nil, nil)
	})
}

// Reject duplicate keys (including alternate casing accepted by encoding/json)
// before binding any fields. Limit nesting independently of the byte limit.
// Only explicitly declared string maps use exact keys. Invocation and
// undeclared native extensions continue to reject case-insensitive duplicates.
func uniqueDocument(raw []byte, root wire.Rule) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value func(int, wire.Rule) bool
	value = func(depth int, rule wire.Rule) bool {
		if depth > 64 {
			return false
		}
		tok, err := d.Token()
		if err != nil {
			return false
		}
		delim, ok := tok.(json.Delim)
		if !ok {
			return true
		}
		keys := map[string]bool{}
		for d.More() {
			var child wire.Rule
			if delim == '{' {
				k, err := d.Token()
				key, ok := k.(string)
				if err != nil || !ok {
					return false
				}
				child = rule.Fields[key]
				if rule.StringMapBytes == 0 {
					key = strings.Map(foldKeyRune, key)
				}
				if keys[key] {
					return false
				}
				keys[key] = true
			} else if rule.Items != nil {
				child = *rule.Items
			}
			if !value(depth+1, child) {
				return false
			}
		}
		_, err = d.Token()
		return err == nil
	}
	if !value(0, root) {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}

// Use the smallest rune in each EqualFold class, including K/k/K.
func foldKeyRune(r rune) rune {
	for {
		next := unicode.SimpleFold(r)
		if next <= r {
			return next
		}
		r = next
	}
}
