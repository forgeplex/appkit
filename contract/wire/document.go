package wire

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// UnmarshalDocument reads one complete dynamic JSON document. Numbers in
// interface values retain their original text as json.Number. This is for
// protocol adapters, not ordinary operations (which require ReadFields).
// Syntax and trailing data are checked before writing dst. Discard dst on
// type conversion errors, as with json.Unmarshal.
func UnmarshalDocument(data []byte, dst any) error {
	if !json.Valid(data) {
		var raw json.RawMessage
		return json.Unmarshal(data, &raw)
	}
	return DecodeDocument(bytes.NewReader(data), dst)
}

// DecodeDocument reads a single dynamic document from a bounded protocol
// reader. The caller owns the size limit and must report overflow rather
// than silently truncating the stream. Discard dst on any error.
func DecodeDocument(r io.Reader, dst any) error {
	dec := json.NewDecoder(r)
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	_, err := dec.Token()
	switch err {
	case io.EOF:
		return nil
	case nil:
		return errors.New("wire: multiple JSON documents")
	default:
		return err
	}
}
