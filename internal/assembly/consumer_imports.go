package assembly

// Ordinary services mention the full interface for unfiltered fields. Typed
// services only need contract imports for the DTOs of selected methods.
func (m model) ConsumerImport(i int, typed bool) bool {
	for _, use := range m.Packages[i].Consumes {
		if !typed && len(use.Methods) == 0 {
			return true
		}
		for _, method := range m.ConsumerMethods[use.Field] {
			if method.Request != "" || method.Response != "" {
				return true
			}
		}
	}
	return false
}
