package wire

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"

	"github.com/forgeplex/appkit/apperr"
)

// ReadUnary decodes one published V1 or V2 unary request into a fresh DTO.
// A nil destination denotes a method with no request. Discard dst on error.
// Ordinary operations use ReadFields for their additional projection rules.
func ReadUnary(body io.Reader, dst any) error {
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
	raw, err := io.ReadAll(io.LimitReader(body, FieldLimit+1))
	if err != nil || len(raw) > FieldLimit {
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
	if err := json.Unmarshal(raw, dst, json.RejectUnknownMembers(true)); err != nil {
		return invalid
	}
	return nil
}
