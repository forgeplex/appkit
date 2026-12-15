package apperr

import (
	"context"
	"errors"
	"io"
	"net"
)

// CallInterrupted reports interruption signals in a local call error chain.
// Use it where a response was expected. A normal end of a stream is also EOF.
// A true result cannot establish whether a side effect committed or whether a
// retry is safe. A false result is not proof of rejection. Remote errors may
// carry only a code and no underlying cause.
func CallInterrupted(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	_, ok := errors.AsType[net.Error](err)
	return ok
}
