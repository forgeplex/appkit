package wire

import (
	"bytes"
	legacy "encoding/json"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"mime"
	"net/http"

	"github.com/forgeplex/appkit/apperr"
)

// ReadUnary decodes one published V1 or V2 unary request into a fresh DTO.
// A nil destination denotes a method with no request. Discard dst on error.
// Ordinary operations use ReadFields for their additional projection rules.
func ReadUnary(body io.Reader, dst any) error {
	return readUnary(body, dst, FieldLimit, nil)
}

// ReadInvocation decodes a generated service capability into its V2 request.
// Never pass a limit from the network. The generator fixes it per operation.
func ReadInvocation(r *http.Request, dst any, limitMiB int) error {
	if r == nil || dst == nil || limitMiB < 1 || limitMiB > 64 || r.URL == nil || r.URL.RawQuery != "" || r.URL.ForceQuery {
		return apperr.InvalidArgument("invalid capability request")
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return apperr.InvalidArgument("expected JSON body")
	}
	oversize := apperr.New("REQUEST_TOO_LARGE", http.StatusRequestEntityTooLarge, "request body too large")
	if r.ContentLength > int64(limitMiB)<<20 {
		return oversize
	}
	return readUnary(r.Body, dst, limitMiB<<20, oversize, invocationNumbers)
}

// encoding/json.Number also accepts quoted numeric strings. Invocation
// schemas declare JSON numbers, preserving the original decimal spelling.
var invocationNumbers = json.WithUnmarshalers(json.UnmarshalFromFunc(func(dec *jsontext.Decoder, dst *legacy.Number) error {
	token, err := dec.ReadToken()
	if err != nil {
		return err
	}
	if token.Kind() != jsontext.KindNumber {
		return errors.New("expected JSON number")
	}
	*dst = legacy.Number(token.String())
	return nil
}))

func readUnary(body io.Reader, dst any, limit int, oversize error, opts ...json.Options) error {
	invalid := apperr.InvalidArgument("请求体不符合 RPC 契约")
	if body == nil {
		if dst == nil {
			return nil
		}
		return invalid
	}
	if dst == nil {
		if n, err := io.CopyN(io.Discard, body, 1); n != 0 || err != io.EOF {
			return invalid
		}
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(body, int64(limit)+1))
	if len(raw) > limit && oversize != nil {
		return oversize
	}
	if err != nil || len(raw) > limit {
		return invalid
	}
	raw = bytes.Trim(raw, " \n\t\r")
	if len(raw) == 0 || raw[0] != '{' {
		return invalid
	}
	// Go otherwise silently maps null to scalar zero values. Validate
	// the envelope before allocating the DTO, including custom refs fields.
	dec := jsontext.NewDecoder(bytes.NewReader(raw))
	for {
		tok, e := dec.ReadToken()
		if e == io.EOF {
			break
		}
		if e != nil || tok.Kind() == jsontext.KindNull || dec.StackDepth() > 64 {
			return invalid
		}
	}
	// v2 matches names exactly and rejects duplicate members and invalid UTF-8.
	// Never forward decoder errors that can contain caller-controlled values.
	if err := json.Unmarshal(raw, dst, append(opts, json.RejectUnknownMembers(true))...); err != nil {
		return invalid
	}
	return nil
}
