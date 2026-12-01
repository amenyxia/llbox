package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// Edit sets one value in config.yaml: Path is the key path (for example
// {"ui", "mode"}) and Value anything yaml can encode.
type Edit struct {
	Path  []string
	Value any
}

// Set changes one value in the config file at path. See SetMany.
func Set(path string, keyPath []string, value any) error {
	return SetMany(path, Edit{Path: keyPath, Value: value})
}

// SetMany applies edits to config.yaml by editing the parsed YAML tree, so
// comments, key order and unknown keys survive. The result must still load
// and validate; otherwise nothing is written. The file is replaced
// atomically (temp file + rename) with mode 0600. A missing file is created.
func SetMany(path string, edits ...Edit) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var doc yaml.Node
	if len(bytes.TrimSpace(data)) > 0 {
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	if doc.Kind == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
		doc.HeadComment = "llbox node configuration. Everything else lives in llbox.db."
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return fmt.Errorf("%s: top level is not a mapping", path)
	}
	for _, e := range edits {
		if err := setPath(root, e.Path, e.Value); err != nil {
			return fmt.Errorf("%s: %s: %w", path, joinPath(e.Path), err)
		}
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	enc.Close()

	// Refuse to write something llbox could not start with.
	c := &Config{}
	dec := yaml.NewDecoder(bytes.NewReader(out.Bytes()))
	dec.KnownFields(true)
	if err := dec.Decode(c); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("the change would make %s invalid: %w", path, err)
	}
	c.applyDefaults()
	if err := c.Validate(); err != nil {
		return fmt.Errorf("the change would make %s invalid: %w", path, err)
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name) // no-op after a successful rename
	if err := tmp.Chmod(0o600); err != nil && !errors.Is(err, os.ErrPermission) {
		// Chmod is a no-op on Windows; the data dir's ACL protects the file.
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(out.Bytes()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func joinPath(p []string) string {
	s := ""
	for i, k := range p {
		if i > 0 {
			s += "."
		}
		s += k
	}
	return s
}

// setPath walks (creating) nested mappings and sets the final key.
func setPath(m *yaml.Node, keys []string, value any) error {
	if len(keys) == 0 {
		return errors.New("empty key path")
	}
	k := keys[0]
	var val *yaml.Node
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == k {
			val = m.Content[i+1]
			break
		}
	}
	if len(keys) == 1 {
		nv := &yaml.Node{}
		if err := nv.Encode(value); err != nil {
			return err
		}
		if val == nil {
			m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k}, nv)
			return nil
		}
		// Keep the old value's comments and flow style.
		nv.HeadComment, nv.LineComment, nv.FootComment = val.HeadComment, val.LineComment, val.FootComment
		*val = *nv
		return nil
	}
	if val == nil {
		val = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k}, val)
	}
	if val.Kind == yaml.ScalarNode && val.Tag == "!!null" {
		*val = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"} // "ui:" with nothing under it
	}
	if val.Kind != yaml.MappingNode {
		return fmt.Errorf("%q is not a section", k)
	}
	return setPath(val, keys[1:], value)
}
