package models

import "context"

// FileRefs maps every file path used by a model to the ids of the models
// using it. Paths are returned exactly as stored.
func (s *Store) FileRefs(ctx context.Context) (map[string][]string, error) {
	list, err := listModels(ctx, s.db, "")
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, m := range list {
		for _, f := range m.Files {
			if ids := out[f.Path]; len(ids) == 0 || ids[len(ids)-1] != m.ID {
				out[f.Path] = append(ids, m.ID)
			}
		}
	}
	return out, nil
}

// RewriteFiles applies fn to every model file path, in one transaction, and
// saves the models whose paths changed (fn returns the new path and true to
// change one). It returns the ids of the changed models.
func (s *Store) RewriteFiles(ctx context.Context, fn func(path string) (string, bool)) ([]string, error) {
	changed := []string{}
	err := s.inTx(ctx, func(q execer) error {
		list, err := listModels(ctx, q, "")
		if err != nil {
			return err
		}
		for i := range list {
			m := &list[i]
			dirty := false
			for j, f := range m.Files {
				if np, ok := fn(f.Path); ok && np != f.Path {
					m.Files[j].Path, dirty = np, true
					if f.Source != "" {
						if src, err := ParseHFSource(f.Source); err != nil || src.LocalPath() != np {
							m.Files[j].Source = ""
						}
					}
				}
			}
			if !dirty {
				continue
			}
			if err := m.normalize(); err != nil {
				return err
			}
			if err := saveModel(ctx, q, m); err != nil {
				return err
			}
			changed = append(changed, m.ID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return changed, nil
}
