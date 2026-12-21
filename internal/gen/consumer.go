package gen

// ConsumerMethod is one unary method from a pinned service interface.
// Request and Response are exported DTO names in the same package, or empty.
type ConsumerMethod struct {
	Name, Request, Response string
}
