package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"terraform_provider/patch"
)

func atomicWrite(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".compileschema-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(0o644); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

type modelInput struct {
	Release string `json:"release"`
	Schema  string `json:"schema"`
}

func familyCommand(args []string) error {
	if len(args) != 4 {
		return fmt.Errorf("usage: compileschema family FAMILY INPUTS.json REGISTRY.json[.gz] OUT.bin.gz")
	}
	family, manifest, registryPath, out := args[0], args[1], args[2], args[3]
	raw, err := os.ReadFile(manifest)
	if err != nil {
		return err
	}
	var inputs []modelInput
	if err := json.Unmarshal(raw, &inputs); err != nil {
		return fmt.Errorf("%s: %w", manifest, err)
	}
	var reg patch.FamilyRegistry
	previous, err := readArtifact(registryPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return err
	default:
		if err := json.Unmarshal(previous, &reg); err != nil {
			return fmt.Errorf("%s: %w", registryPath, err)
		}
		if reg.Version != 1 || reg.Family != family {
			return fmt.Errorf("%s: incompatible registry for %s", registryPath, family)
		}
	}
	var releases []string
	paths := map[string]string{}
	for _, input := range inputs {
		if input.Schema == "" {
			return fmt.Errorf("missing schema path for %s", input.Release)
		}
		path := input.Schema
		if !filepath.IsAbs(path) {
			path = filepath.Join(filepath.Dir(manifest), path)
		}
		paths[input.Release] = path
		releases = append(releases, input.Release)
	}
	catalog, err := patch.CompileFamily(family, releases, func(r string) (*patch.Schema, error) { return readModel(paths[r]) }, &reg)
	if err != nil {
		return err
	}
	data, err := catalog.MarshalBinary()
	if err != nil {
		return err
	}
	catalog, err = patch.UnmarshalFamilyCatalog(data)
	if err != nil {
		return err
	}
	for _, input := range inputs {
		base, err := patch.BaseRelease(input.Release)
		if err != nil {
			return err
		}
		got, err := catalog.Project(base)
		if err != nil {
			return err
		}
		want, err := readModel(paths[input.Release])
		if err != nil {
			return err
		}
		if err := compareProjection(got, want); err != nil {
			return fmt.Errorf("%s %s: %w", family, base, err)
		}
	}
	registry, err := json.Marshal(&reg)
	if err != nil {
		return err
	}
	// Reserve bindings before making the candidate available. If writing the
	// binary fails, regeneration must reuse the exact same names.
	if err := writeArtifact(registryPath, registry, strings.HasSuffix(registryPath, ".gz")); err != nil {
		return err
	}
	return writeArtifact(out, data, true)
}

func compareProjection(got, want *patch.Schema) error {
	if got.Len() != want.Len() {
		return fmt.Errorf("projection has %d nodes, expected %d", got.Len(), want.Len())
	}
	// Both are breadth-first trees. Matching ordered records and their
	// child counts proves path identity as well as sibling order.
	for i := range want.Len() {
		id := patch.SchemaNodeID(i)
		if got.Info(id) != want.Info(id) || got.NumChildren(id) != want.NumChildren(id) {
			return fmt.Errorf("projection differs at node %d (%s)", i, want.Name(id))
		}
	}
	return nil
}

type exportNode struct {
	Name     string        `json:"name"`
	Kind     string        `json:"type"`
	Field    string        `json:"terraform-name,omitempty"`
	TFKind   string        `json:"terraform-kind,omitempty"`
	Key      string        `json:"key,omitempty"`
	Status   string        `json:"status,omitempty"`
	Order    string        `json:"ordered-by,omitempty"`
	Presence string        `json:"presence,omitempty"`
	LeafType string        `json:"leaf-type,omitempty"`
	Children []*exportNode `json:"children,omitempty"`
}

func exportCommand(args []string) error {
	if len(args) != 3 {
		return fmt.Errorf("usage: compileschema export CATALOG.bin.gz EXACT-RELEASE OUT.json.gz")
	}
	raw, err := readArtifact(args[0])
	if err != nil {
		return err
	}
	c, err := patch.UnmarshalFamilyCatalog(raw)
	if err != nil {
		return err
	}
	release, err := patch.BaseRelease(args[1])
	if err != nil {
		return err
	}
	s, err := c.Project(release)
	if err != nil {
		return err
	}
	var visit func(id patch.SchemaNodeID) *exportNode
	visit = func(id patch.SchemaNodeID) *exportNode {
		n := s.Info(id)
		field, kind := s.Binding(id)
		e := &exportNode{Name: n.Name, Kind: n.Kind.String(), Key: n.ListKey, Status: n.Status, Field: field, TFKind: kind.String()}
		if n.EmptyLeaf {
			e.LeafType = "empty"
		}
		if n.OrderedByUser {
			e.Order = "user"
		}
		if n.Presence {
			e.Presence = "present"
		}
		for i := range s.NumChildren(id) {
			e.Children = append(e.Children, visit(s.Child(id, i)))
		}
		return e
	}
	sum := sha256.Sum256(raw)
	data, err := json.Marshal(struct {
		Root        *exportNode `json:"root"`
		Fingerprint string      `json:"fingerprint"`
	}{&exportNode{Name: "root", Kind: "container", Children: []*exportNode{visit(0)}}, fmt.Sprintf("family-%s-%x", c.Family, sum[:8])})
	if err != nil {
		return err
	}
	return writeArtifact(args[2], data, strings.HasSuffix(args[2], ".gz"))
}
