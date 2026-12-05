package domain

import (
	e "errors"
	"fmt"
)

func check(cause error) error {
	_ = e.New("bad")                 // want "禁止直接调用 errors.New"
	_ = fmt.Errorf("bad: %w", cause) // want "禁止直接调用 errors.New"
	_ = e.Is(cause, nil)
	//appkit:ignore apperronly -- stdlib sentinel required by adapter
	return e.New("adapter sentinel")
}
