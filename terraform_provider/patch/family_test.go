package patch

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

func familyFixture(t *testing.T, release string) *Schema {
	t.Helper()
	raw, err := os.ReadFile("testdata/releases/es-" + release + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var w TrimmedSchemaWrapper
	if err := json.Unmarshal(raw, &w); err != nil {
		t.Fatal(err)
	}
	return CompileSchema(w.Root.Children)
}

func buildCatalog(t *testing.T, models map[string]*Schema, reg *FamilyRegistry) *FamilyCatalog {
	t.Helper()
	var sources []string
	for r := range models {
		sources = append(sources, r)
	}
	c, err := CompileFamily("es", sources, func(r string) (*Schema, error) { return models[r], nil }, reg)
	if err != nil {
		t.Fatal(err)
	}
	data, err := c.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	c, err = UnmarshalFamilyCatalog(data)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range models {
		s := project(t, c, name)
		if s.Len() != want.Len() {
			t.Fatalf("%s: projected %d of %d nodes", name, s.Len(), want.Len())
		}
		for i := range s.Len() {
			id := SchemaNodeID(i)
			if s.Info(id) != want.Info(id) || s.NumChildren(id) != want.NumChildren(id) {
				t.Fatalf("%s: projected node %d differs: %+v != %+v", name, i, s.Info(id), want.Info(id))
			}
		}
	}
	return c
}

func project(t *testing.T, c *FamilyCatalog, source string) *Schema {
	t.Helper()
	base, err := BaseRelease(source)
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.Project(base)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestFamilyRoundTripAndDeterminism(t *testing.T) {
	models := map[string]*Schema{"25.2R1": familyFixture(t, "25.2R1"), "25.4R1.12": familyFixture(t, "25.4R1")}
	var registry FamilyRegistry
	c := buildCatalog(t, models, &registry)
	first, _ := c.MarshalBinary()
	old, _ := json.Marshal(registry)
	again, _ := buildCatalog(t, models, &registry).MarshalBinary()
	current, _ := json.Marshal(registry)
	if !bytes.Equal(first, again) || !bytes.Equal(old, current) {
		t.Fatal("regeneration changed existing catalog or registry")
	}
	for _, raw := range [][]byte{first[:len(first)/2], append(bytes.Clone(first), 0), []byte("JTAFSCH1")} {
		if _, err := UnmarshalFamilyCatalog(raw); err == nil {
			t.Fatal("accepted invalid catalog")
		}
	}
}

func TestFamilyOrderShapeAndRemoval(t *testing.T) {
	a := SchemaNode{Name: "a", Type: "leaf"}
	b := SchemaNode{Name: "b", Type: "leaf-list", OrderedBy: "user"}
	c := SchemaNode{Name: "c", Type: "leaf"}
	d := SchemaNode{Name: "entry", Type: "list", Key: "c a", Children: []SchemaNode{a, b, c}}
	oldD := d
	oldD.Key = "a c"
	oldB := b
	oldB.Type, oldB.OrderedBy, oldB.Status = "leaf", "", "deprecated"
	oldD.Children = []SchemaNode{oldB, c, a}
	models := map[string]*Schema{
		"24.2R1": CompileSchema([]SchemaNode{oldD, a}),
		"24.2R2": CompileSchema([]SchemaNode{a}),
		"24.2R3": CompileSchema([]SchemaNode{a, d}),
		"24.2R4": CompileSchema([]SchemaNode{oldD, a}),
		"24.2R5": CompileSchema([]SchemaNode{a, d}),
	}
	catalog := buildCatalog(t, models, &FamilyRegistry{})
	if len(catalog.orders[0]) != 1 || catalog.orders[0][0].Mask != 0b10010 {
		t.Fatalf("shared root order override: %+v", catalog.orders[0])
	}
	s := project(t, catalog, "24.2R1")
	diff := map[string]Change{
		"configuration/a":                     {Op: Create, NewVal: "x"},
		"configuration/entry[a=one][c=two]/b": {Op: Create, NewVal: "val"},
	}
	out, err := CreateDiffPatchWithSchema(diff, nil, "", s)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.IsSorted([]int{bytes.Index(out, []byte("<entry")), bytes.Index(out, []byte("<a>one")), bytes.Index(out, []byte("<c>two")), bytes.Index(out, []byte("<b ")), bytes.LastIndex(out, []byte("<a "))}) ||
		!bytes.Contains(out, []byte("<a>one")) {
		t.Fatalf("patch doesn't use release order with keys first:\n%s", out)
	}
}

func checkBinding(t *testing.T, s *Schema, path, wantName string, wantKind NodeKind) {
	t.Helper()
	id, ok := s.find(path)
	if !ok {
		t.Fatalf("missing node %s", path)
	}
	if name, kind := s.Binding(id); name != wantName || kind != wantKind {
		t.Errorf("%s binding = %s/%s; want %s/%s", path, name, kind, wantName, wantKind)
	}
}

func TestFamilyBindingHistory(t *testing.T) {
	leaf := SchemaNode{Name: "tag", Type: "leaf"}
	flag := SchemaNode{Name: "flag", Type: "leaf", LeafType: "empty"}
	latest := SchemaNode{Name: "flag", Type: "container", Presence: "make it present", Children: []SchemaNode{leaf}}
	names := SchemaNode{Name: "tag", Type: "leaf-list"}
	models := map[string]*Schema{
		"24.2R1": CompileSchema([]SchemaNode{leaf, flag}),
		"24.2R2": CompileSchema([]SchemaNode{names, latest}),
	}

	var reg FamilyRegistry
	c := buildCatalog(t, models, &reg)
	old := project(t, c, "24.2R1")
	checkBinding(t, old, "tag", "tag", KindLeafList)
	checkBinding(t, old, "flag", "flag", KindContainer)
	checkBinding(t, project(t, c, "24.2R2"), "flag/tag", "tag", KindLeaf)
	delete(models, "24.2R2")
	models["24.2R3"] = CompileSchema([]SchemaNode{
		{Name: "tag", Type: "list", Key: "k", Children: []SchemaNode{{Name: "k", Type: "leaf"}}},
		{Name: "CRC16", Type: "leaf"}, {Name: "crc16", Type: "container"},
	})
	c = buildCatalog(t, models, &reg)
	newer := project(t, c, "24.2R3")
	checkBinding(t, newer, "tag", "tag_list", KindList)
	checkBinding(t, newer, "CRC16", "crc16", KindLeaf)
	checkBinding(t, newer, "crc16", "crc16_container", KindContainer)
	if _, ok := c.union.Lookup("flag/tag"); !ok {
		t.Fatal("removed published path not present in union")
	}
	// If initially published as a scalar, a later leaf-list may not widen it.
	reg = FamilyRegistry{}
	delete(models, "24.2R3")
	buildCatalog(t, models, &reg)
	models["24.2R2"] = CompileSchema([]SchemaNode{names, latest})
	c = buildCatalog(t, models, &reg)
	checkBinding(t, project(t, c, "24.2R1"), "tag", "tag", KindLeaf)
	checkBinding(t, project(t, c, "24.2R2"), "tag", "tag_leaf_list", KindLeafList)
	checkBinding(t, project(t, c, "24.2R2"), "flag", "flag_container", KindContainer)
}

func TestFamilyRejectsCorruptRelations(t *testing.T) {
	for _, mutate := range []func(*FamilyCatalog){
		func(c *FamilyCatalog) { c.fields[2] = c.fields[1] }, // valid ID, wrong parent
		func(c *FamilyCatalog) { c.masks[1] = 4 },            // bit outside parent
		func(c *FamilyCatalog) { c.orders[0] = []masked[[]SchemaNodeID]{{1, []SchemaNodeID{1, 1}}} },
		func(c *FamilyCatalog) {
			c.shapes[1] = []masked[familyShape]{{1, familyShape{}}, {1, familyShape{Kind: KindList}}}
		},
	} {
		c := buildCatalog(t, map[string]*Schema{"25.2R1": familyFixture(t, "25.2R1"), "25.4R1": familyFixture(t, "25.4R1")}, &FamilyRegistry{})
		mutate(c)
		raw, err := c.MarshalBinary()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := UnmarshalFamilyCatalog(raw); err == nil {
			t.Fatal("invalid catalog accepted")
		}
	}
}

func TestFamilySelectionBounds(t *testing.T) {
	s := CompileSchema([]SchemaNode{{Name: "x", Type: "leaf"}})
	loader := func(string) (*Schema, error) { return s, nil }
	models := map[string]*Schema{"24.2R2": s, "24.2R10": s}
	c := buildCatalog(t, models, &FamilyRegistry{})
	for _, tc := range []struct {
		report, want string
		fallback     bool
	}{{"24.2R10.7", "24.2R10", false}, {"24.2R2-S4.5-EVO", "24.2R2", false}, {"24.2R9", "24.2R2", true}, {"25.2R1", "24.2R10", true}} {
		got, fallback, err := c.Select(tc.report)
		if err != nil || got != tc.want || fallback != tc.fallback {
			t.Errorf("Select(%s) = %s, %v, %v", tc.report, got, fallback, err)
		}
	}
	for _, bad := range []string{"24.1R1", "24.2", "24.2R2garbage", "24.2R2-S1-S2", "24.2R2-EVO-EVO", ""} {
		if _, _, err := c.Select(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for i := 1; i <= 64; i++ {
		models[fmt.Sprintf("24.2R%d", i)] = s
	}
	c = buildCatalog(t, models, &FamilyRegistry{})
	if c.masks[1] != ^uint64(0) {
		t.Fatal("bit 63 lost")
	}
	if _, err := CompileFamily("es", append(c.Releases, "24.2R65"), loader, &FamilyRegistry{}); err == nil {
		t.Fatal("accepted 65 releases")
	}
	if _, err := CompileFamily("es", []string{"24.2R1", "24.2R1.4"}, loader, &FamilyRegistry{}); err == nil || !strings.Contains(err.Error(), "multiple inputs") {
		t.Fatal("ambiguous base inputs accepted", err)
	}
}
