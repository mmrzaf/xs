package cli

// resolveNames turns abbreviated outbound names into stored names and drops
// duplicates while preserving the order of the arguments.
func (a *app) resolveNames(queries []string) ([]string, error) {
	names := make([]string, 0, len(queries))
	seen := make(map[string]bool, len(queries))
	for _, query := range queries {
		name, err := a.store.Resolve(query)
		if err != nil {
			return nil, err
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	return names, nil
}
