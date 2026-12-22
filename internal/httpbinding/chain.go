package httpbinding

import "net/http"

// Chain keeps the continuation inside the framework. Only framework packages
// can construct a non-empty value, from already checked admission functions.
type Chain struct {
	steps []func(http.Handler) http.Handler
}

func NewChain(steps []func(http.Handler) http.Handler) Chain { return Chain{steps: steps} }
func Wrap(c Chain, next http.Handler) http.Handler {
	for i := len(c.steps) - 1; i >= 0; i-- {
		next = c.steps[i](next)
	}
	return next
}
