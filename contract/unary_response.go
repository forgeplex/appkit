package contract

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/forgeplex/appkit/apperr"
)

// CodeResponseTooLarge indicates that a unary response exceeded the decoding
// budget. Retrying the same call cannot make it safe to decode.
const CodeResponseTooLarge = "CONTRACT_RESPONSE_TOO_LARGE"

const maxUnaryResponseBytes = 4 << 20

// DecodeUnaryResponse decodes one response for generated JSON RPC clients.
// It owns and closes the body. The 4 MiB limit applies to the bytes delivered
// by the transport, including transparently decompressed and error responses.
func DecodeUnaryResponse[T any](resp *http.Response) (T, error) {
	var zero T
	if resp == nil || resp.Body == nil {
		return zero, apperr.Unavailable(errors.New("missing contract response body"))
	}
	// An extra byte distinguishes a complete response from a valid JSON prefix.
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxUnaryResponseBytes+1))
	err := errors.Join(readErr, resp.Body.Close())
	if len(raw) > maxUnaryResponseBytes {
		return zero, apperr.New(CodeResponseTooLarge, http.StatusBadGateway, "contract response body exceeds the 4 MiB limit").WithCause(err)
	}
	if err != nil {
		return zero, apperr.Unavailable(err)
	}
	if resp.StatusCode != http.StatusOK {
		return zero, apperr.FromProblem(resp.StatusCode, raw)
	}
	var value T
	if err := json.Unmarshal(raw, &value); err != nil {
		return zero, apperr.Internal(err)
	}
	return value, nil
}
