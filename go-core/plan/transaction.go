package plan

// transaction runs fn against a copy of the store and restores the exact prior
// state when fn fails, so a rejected payload cannot leave a body or eviction
// behind.
func (s *Store) transaction(fn func(*Store) (bool, error)) (bool, error) {
	backup := s.clone()
	result, err := fn(s)
	if err != nil {
		*s = *backup
		return false, err
	}
	return result, nil
}

func (s *Store) clone() *Store {
	copyStore := &Store{roots: append([]string{}, s.roots...), enabled: s.enabled}
	copyStore.entries = make([]entry, len(s.entries))
	for index, item := range s.entries {
		copyItem := item
		if item.body != nil {
			body := *item.body
			copyItem.body = &body
		}
		if item.binding != nil {
			binding := *item.binding
			copyItem.binding = &binding
		}
		copyStore.entries[index] = copyItem
	}
	return copyStore
}
