package httpserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/internal/httpbinding"
)

// ResponseContract describes one status in a generated HTTP binding.
// Header values are either fixed literals or required dynamic strings ("").
// The same description drives generated writers and replay checks. Native
// handlers keep their original writer, including Flush and Hijack.
type ResponseContract struct {
	Status  int                  `json:"status"`
	Kind    string               `json:"kind"`
	Media   string               `json:"media,omitempty"` // Optional expected media type for "binary" responses.
	Headers map[string]string    `json:"headers,omitempty"`
	Open    bool                 `json:"open,omitempty"`
	Array   bool                 `json:"array,omitempty"` // JSON array of objects described by Fields.
	Fields  map[string]wire.Rule `json:"-"`
}

func (c ResponseContract) headers(h http.Header, writing bool) (http.Header, error) {
	out := make(http.Header, len(c.Headers))
	for name, values := range h {
		key := http.CanonicalHeaderKey(name)
		fixed, declared := c.Headers[key]
		if !writing && !declared {
			continue
		}
		if !declared || len(values) != 1 || out[key] != nil || fixed != "" && (writing || fixed != values[0]) {
			return nil, errors.New("response headers do not match declaration")
		}
		if _, err := httpbinding.ResponseHeader(name, values[0], false); err != nil {
			return nil, err
		}
		out.Set(key, values[0])
	}
	for name, value := range c.Headers {
		if writing && value != "" {
			if _, err := httpbinding.ResponseHeader(name, value, false); err != nil {
				return nil, err
			}
			out.Set(name, value)
		}
		if out[name] == nil {
			return nil, errors.New("missing required response header")
		}
	}
	return out, nil
}

// WriteArray is called by generated typed array handlers (returns (json []T) or
// returns ([]T)). No header, status or body is committed until every item validates.
func (c ResponseContract) WriteArray(w http.ResponseWriter, dynamic http.Header, items []map[string]any) {
	invalid := func() { WriteError(nil, w, apperr.New("INVALID_OUTPUT", 500, "操作输出不符合契约")) }
	headers, err := c.headers(dynamic, true)
	if err != nil || c.Status < 200 || c.Status > 599 || !c.Array || c.Status == 204 || c.Status == 205 || c.Status == 304 {
		invalid()
		return
	}
	if c.Kind != "json" && c.Kind != "data" {
		invalid()
		return
	}
	if items == nil {
		items = []map[string]any{}
	}
	for _, fields := range items {
		if !c.validFields(fields) {
			invalid()
			return
		}
	}
	for key, values := range headers {
		w.Header().Set(key, values[0])
	}
	if c.Kind == "json" {
		writeJSON(w, c.Status, items)
	} else {
		writeEnvelope(w, c.Status, items, nil, nil)
	}
}

func (c ResponseContract) validFields(fields map[string]any) bool {
	if fields == nil {
		return false
	}
	count := 0
	for key, rule := range c.Fields {
		v, ok := fields[key]
		if !ok && rule.Optional {
			continue
		}
		if !ok || rule.Sensitive || rule.Validate("", v) != nil {
			return false
		}
		count++
	}
	return count == len(fields)
}

// Write is called by generated handlers only after selecting one response.
// No header, status or body is committed until validation succeeds.
func (c ResponseContract) Write(w http.ResponseWriter, dynamic http.Header, fields map[string]any) {
	invalid := func() { WriteError(nil, w, apperr.New("INVALID_OUTPUT", 500, "操作输出不符合契约")) }
	headers, err := c.headers(dynamic, true)
	if err != nil || c.Status < 200 || c.Status > 599 || c.Array {
		invalid()
		return
	}
	switch c.Kind {
	case "empty":
		if len(c.Fields) > 0 || len(fields) > 0 {
			invalid()
			return
		}
	case "json", "data":
		if c.Status == 204 || c.Status == 205 || c.Status == 304 || !c.validFields(fields) {
			invalid()
			return
		}
	default:
		invalid()
		return
	}
	for key, values := range headers {
		w.Header().Set(key, values[0])
	}
	switch c.Kind {
	case "empty":
		w.WriteHeader(c.Status)
	case "json":
		writeJSON(w, c.Status, fields)
	case "data":
		WriteFields(w, c.Status, fields)
	}
}

// CheckResponse checks a captured response against a generated returns
// declaration. The caller owns Body. JSON and empty bodies are consumed;
// streams, binary files, redirects, passthrough and upgraded connections are
// never read, buffered or closed. Diagnostics do not include field values,
// response bodies or headers.
func CheckResponse(res *http.Response, cases ...ResponseContract) error {
	if res == nil {
		return errors.New("missing HTTP response")
	}
	var matched []ResponseContract
	for _, c := range cases {
		if c.Status == res.StatusCode {
			matched = append(matched, c)
		}
	}
	if len(matched) == 0 {
		return fmt.Errorf("undeclared HTTP status %d", res.StatusCode)
	}
	// Buffer the body at most once if any candidate for this status inspects body bytes.
	var bodyRead bool
	var bodyBytes []byte
	var bodyOversized bool
	readBody := func(limit int64) ([]byte, bool, error) {
		if bodyRead {
			return bodyBytes, bodyOversized || int64(len(bodyBytes)) > limit, nil
		}
		bodyRead = true
		if res.Body == nil {
			return nil, false, nil
		}
		const maxLimit = 4 << 20
		capLimit := max(limit, maxLimit)
		raw, err := io.ReadAll(io.LimitReader(res.Body, capLimit+1))
		if err != nil {
			return nil, false, err
		}
		bodyOversized = int64(len(raw)) > capLimit
		bodyBytes = raw
		return bodyBytes, bodyOversized || int64(len(bodyBytes)) > limit, nil
	}
	var lastErr error
	for _, c := range matched {
		if err := c.checkOne(res, readBody); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	return lastErr
}

func (c ResponseContract) checkOne(res *http.Response, readBody func(limit int64) ([]byte, bool, error)) error {
	if c.Array && (c.Kind != "native" && c.Kind != "json" && c.Kind != "data" || c.Fields == nil) {
		return errors.New("array response requires an item type")
	}
	if _, err := c.headers(res.Header, false); err != nil {
		return err
	}
	switch c.Kind {
	case "websocket":
		if c.Status != 101 || len(res.Header.Values("Upgrade")) != 1 || !strings.EqualFold(res.Header.Get("Upgrade"), "websocket") || !hasToken(res.Header.Values("Connection"), "upgrade") || len(res.Header.Values("Sec-WebSocket-Accept")) != 1 || strings.TrimSpace(res.Header.Get("Sec-WebSocket-Accept")) == "" {
			return errors.New("expected WebSocket upgrade")
		}
		return nil
	case "redirect":
		if c.Status < 300 || c.Status > 399 || strings.TrimSpace(res.Header.Get("Location")) == "" {
			return errors.New("expected HTTP redirect with Location header")
		}
		return nil
	case "passthrough":
		return nil
	case "binary":
		if c.Media != "" {
			media, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
			if err != nil || len(res.Header.Values("Content-Type")) != 1 || !strings.EqualFold(media, c.Media) {
				return errors.New("unexpected media content type")
			}
		}
		return nil
	case "empty":
		data, oversized, err := readBody(1)
		if err != nil || oversized || len(data) > 0 {
			return errors.New("expected empty response")
		}
		return nil
	case "native":
		if c.Fields == nil {
			data, oversized, err := readBody(1)
			if err != nil || oversized || len(data) > 0 {
				return errors.New("expected empty response")
			}
			return nil
		}
	}
	media, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || len(res.Header.Values("Content-Type")) != 1 {
		return errors.New("invalid response content type")
	}
	if c.Kind == "sse" {
		if media != "text/event-stream" {
			return errors.New("expected SSE response")
		}
		return nil
	}
	if media != "application/json" || res.Body == nil {
		return errors.New("expected JSON response")
	}
	const limit = 4 << 20
	raw, oversized, err := readBody(limit)
	if err != nil || oversized {
		return errors.New("invalid or oversized response body")
	}
	if !c.Array {
		return c.checkObject(raw)
	}
	if c.Kind == "data" {
		var env map[string]json.RawMessage
		if json.Unmarshal(raw, &env) != nil || len(env) != 1 || env["data"] == nil {
			return errors.New("expected data array envelope")
		}
		raw = env["data"]
	}
	// Keep the same body budget and object validation for every item.
	// Decode one raw object at a time so repeated keys remain visible.
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
		return errors.New("expected JSON array")
	}
	var item json.RawMessage
	for dec.More() {
		if err := dec.Decode(&item); err != nil {
			return errors.New("invalid JSON array")
		}
		if err := c.checkObject(item); err != nil {
			return err
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim(']') {
		return errors.New("invalid JSON array")
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("unexpected data after JSON array")
	}
	return nil
}

func (c ResponseContract) checkObject(raw []byte) error {
	fields := c.Fields
	switch c.Kind {
	case "data":
		if !c.Array {
			fields = map[string]wire.Rule{"data": {Fields: fields}}
		}
	case "native":
		if c.Open {
			var err error
			raw, err = projectResponse(raw, fields)
			if err != nil {
				return err
			}
		}
	case "json":
	default:
		return errors.New("unknown HTTP response kind")
	}
	if _, err := wire.DecodeReply(raw, fields); err != nil {
		return errors.New("response body does not match declaration")
	}
	return nil
}

func hasToken(values []string, token string) bool {
	for _, value := range values {
		for field := range strings.SplitSeq(value, ",") {
			if strings.EqualFold(strings.TrimSpace(field), token) {
				return true
			}
		}
	}
	return false
}

// An explicit ellipsis allows additional top-level native JSON properties.
// Check the whole document before removing extensions. Preserve wire values
// verbatim for DecodeReply, including the spelling of decimal numbers.
func projectResponse(data []byte, fields map[string]wire.Rule) ([]byte, error) {
	var values map[string]json.RawMessage
	if !utf8.Valid(data) || !validResponseKeys(data, wire.Rule{Fields: fields}) || json.Unmarshal(data, &values) != nil || values == nil {
		return nil, errors.New("invalid native JSON response")
	}
	for name := range values {
		if _, ok := fields[name]; !ok {
			delete(values, name)
		}
	}
	return json.Marshal(values)
}

// Reject duplicate keys, including alternate casing of field names. Only
// explicitly declared string maps use exact keys, as in wire.DecodeReply.
func validResponseKeys(raw []byte, root wire.Rule) bool {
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
				if rule.StringMapBytes == 0 && !rule.IsRaw() {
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
