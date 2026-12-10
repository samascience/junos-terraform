package patch

import (
	"bytes"
	"cmp"
	"encoding/gob"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var releaseRE = regexp.MustCompile(`^([0-9]+)\.([0-9]+)R([0-9]+)(?:\.[0-9]+)*(?:-S[0-9]+(?:\.[0-9]+)*)?(?:-EVO)?$`)

type releaseNumber [3]int

func parseRelease(s string) (releaseNumber, error) {
	var n releaseNumber
	m := releaseRE.FindStringSubmatch(s)
	if m == nil {
		return n, fmt.Errorf("unrecognized Junos release %q", s)
	}
	for i := range n {
		v, err := strconv.Atoi(m[i+1])
		if err != nil {
			return n, fmt.Errorf("invalid release %q: %w", s, err)
		}
		n[i] = v
	}
	return n, nil
}

func (n releaseNumber) String() string { return fmt.Sprintf("%d.%dR%d", n[0], n[1], n[2]) }

// BaseRelease strips build, service and Evolved suffixes, not the R number.
func BaseRelease(reported string) (string, error) {
	n, err := parseRelease(reported)
	if err != nil {
		return "", err
	}
	return n.String(), nil
}

type familyShape struct {
	Key   uint32
	Kind  NodeKind
	Flags uint8
}

type masked[T any] struct {
	Mask  uint64
	Value T
}

type variant[T any] struct {
	Node  SchemaNodeID
	Mask  uint64
	Value T
}

type familyNode struct {
	name     string
	mask     uint64
	base     familyShape
	children []*familyNode
	shapes   []masked[familyShape]
	orders   []masked[[]*familyNode]
	id       SchemaNodeID
}

func addVariant[T any](items *[]masked[T], mask uint64, v T, equal func(T, T) bool) {
	for i, item := range *items {
		if equal(item.Value, v) {
			(*items)[i].Mask |= mask
			return
		}
	}
	*items = append(*items, masked[T]{mask, v})
}

func mergeRelease(dst *familyNode, s *Schema, id SchemaNodeID, bit uint64, b *schemaBuilder) {
	r := s.nodes[id]
	shape := familyShape{b.name(s.Key(id)), r.kind, r.flags}
	if dst.mask == 0 {
		dst.base = shape
	} else if dst.base != shape {
		addVariant(&dst.shapes, bit, shape, func(a, b familyShape) bool { return a == b })
	}
	dst.mask |= bit
	if r.numChildren == 0 {
		return
	}
	// Most nodes have few children. Index wide parents once, not once per child.
	var byName map[string]*familyNode
	if len(dst.children) > 12 || r.numChildren > 12 {
		byName = make(map[string]*familyNode, len(dst.children))
		for _, c := range dst.children {
			byName[c.name] = c
		}
	}
	order := make([]*familyNode, 0, r.numChildren)
	for i := range int(r.numChildren) {
		child := s.Child(id, i)
		name := s.Name(child)
		c := byName[name]
		if byName == nil {
			for _, candidate := range dst.children {
				if candidate.name == name {
					c = candidate
					break
				}
			}
		}
		if c == nil {
			c = &familyNode{name: name}
			dst.children = append(dst.children, c)
			if byName != nil {
				byName[name] = c
			}
		}
		order = append(order, c)
		mergeRelease(c, s, child, bit, b)
	}
	at := 0
	for _, c := range dst.children {
		if c.mask&bit == 0 {
			continue
		}
		if order[at] != c {
			addVariant(&dst.orders, bit, order, slices.Equal[[]*familyNode])
			return
		}
		at++
	}
}

const familyMagic = "JTAFFAM1"

// FamilyCatalog shares immutable records across all modeled releases of one family.
type FamilyCatalog struct {
	Family   string
	Releases []string // newest first; index is the release bit
	base     *Schema
	union    *Schema
	masks    []uint64
	fields   []SchemaNodeID
	shapes   map[SchemaNodeID][]masked[familyShape]
	orders   map[SchemaNodeID][]masked[[]SchemaNodeID]
	bindings map[SchemaNodeID][]masked[SchemaNodeID]
}

func validFamily(name string) bool {
	return slices.Contains([]string{"mx", "es", "ex", "nfx", "qfx", "evo"}, name)
}

// CompileFamily loads one single-release model at a time. On success registry
// contains the public bindings to retain for the next build.
func CompileFamily(family string, sources []string, load func(string) (*Schema, error), registry *FamilyRegistry) (*FamilyCatalog, error) {
	if !validFamily(family) || len(sources) == 0 || len(sources) > 64 {
		return nil, fmt.Errorf("family %q: expected a supported family and 1 to 64 models, got %d", family, len(sources))
	}
	if registry == nil {
		return nil, fmt.Errorf("missing binding registry")
	}
	type source struct {
		name string
		base releaseNumber
	}
	ordered := make([]source, len(sources))
	seen := map[releaseNumber]bool{}
	for i, name := range sources {
		n, err := parseRelease(name)
		if err != nil {
			return nil, err
		}
		if seen[n] {
			return nil, fmt.Errorf("multiple inputs for base release %s", n)
		}
		seen[n] = true
		ordered[i] = source{name, n}
	}
	slices.SortFunc(ordered, func(a, b source) int { return slices.Compare(b.base[:], a.base[:]) })
	root := &familyNode{name: "configuration"}
	b := schemaBuilder{nameIDs: map[string]uint32{"": 0}, s: &Schema{names: []string{""}}}
	c := &FamilyCatalog{Family: family, base: b.s, shapes: map[SchemaNodeID][]masked[familyShape]{},
		orders: map[SchemaNodeID][]masked[[]SchemaNodeID]{}, bindings: map[SchemaNodeID][]masked[SchemaNodeID]{}}
	for i, src := range ordered {
		s, err := load(src.name)
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w", family, src.name, err)
		}
		if s == nil || s.Len() < 2 {
			return nil, fmt.Errorf("%s %s: empty model", family, src.name)
		}
		c.Releases = append(c.Releases, src.base.String())
		mergeRelease(root, s, 0, uint64(1)<<i, &b)
	}
	nodes := []*familyNode{root}
	for i := 0; i < len(nodes); i++ {
		n := nodes[i]
		first := len(nodes)
		nodes = append(nodes, n.children...)
		for j, child := range n.children {
			child.id = SchemaNodeID(first + j)
		}
		c.base.nodes = append(c.base.nodes, schemaRecord{b.name(n.name), n.base.Key, uint32(first), uint32(len(n.children)), n.base.Kind, n.base.Flags})
		c.masks = append(c.masks, n.mask)
		if len(n.shapes) > 0 {
			c.shapes[n.id] = n.shapes
		}
		for _, o := range n.orders {
			ids := make([]SchemaNodeID, len(o.Value))
			for j, child := range o.Value {
				ids[j] = child.id
			}
			c.orders[n.id] = append(c.orders[n.id], masked[[]SchemaNodeID]{o.Mask, ids})
		}
	}
	if err := c.buildBindings(registry); err != nil {
		return nil, err
	}
	return c, nil
}

// Select never borrows a newer model for an older device.
func (c *FamilyCatalog) Select(reported string) (string, bool, error) {
	n, err := parseRelease(reported)
	if err != nil {
		return "", false, err
	}
	for _, release := range c.Releases {
		b, err := parseRelease(release)
		if err != nil {
			return "", false, err
		}
		if slices.Compare(b[:], n[:]) <= 0 {
			return release, b != n, nil
		}
	}
	return "", false, fmt.Errorf("%s %s predates the oldest modeled release %s", c.Family, reported, c.Releases[len(c.Releases)-1])
}

func choose[T any](bit uint64, base T, overrides []masked[T]) T {
	for _, o := range overrides {
		if o.Mask&bit != 0 {
			return o.Value
		}
	}
	return base
}

func (c *FamilyCatalog) Project(release string) (*Schema, error) {
	i := slices.Index(c.Releases, release)
	if i < 0 {
		return nil, fmt.Errorf("no exact %s model for %q", c.Family, release)
	}
	bit := uint64(1) << i
	s := &Schema{names: c.base.names, bindingSchema: c.union}
	ids := []SchemaNodeID{0}
	for j := 0; j < len(ids); j++ {
		id := ids[j]
		r := c.base.nodes[id]
		shape := choose(bit, familyShape{r.key, r.kind, r.flags}, c.shapes[id])
		first := len(ids)
		if order := choose(bit, nil, c.orders[id]); order != nil {
			ids = append(ids, order...)
		} else {
			for k := range int(r.numChildren) {
				child := c.base.Child(id, k)
				if c.masks[child]&bit != 0 {
					ids = append(ids, child)
				}
			}
		}
		s.nodes = append(s.nodes, schemaRecord{r.name, shape.Key, uint32(first), uint32(len(ids) - first), shape.Kind, shape.Flags})
		s.bindingNodes = append(s.bindingNodes, choose(bit, c.fields[id], c.bindings[id]))
	}
	return s, nil
}

func (c *FamilyCatalog) UnionSchema() *Schema { return c.union }

// Binding gives the stable Terraform name and kind for this release's XML node.
func (s *Schema) Binding(id SchemaNodeID) (string, NodeKind) {
	if s.bindingSchema == nil {
		return attributeName(s.Name(id)), s.Kind(id)
	}
	n := s.bindingNodes[id]
	return s.bindingSchema.Name(n), s.bindingSchema.Kind(n)
}

var nameReplacer = strings.NewReplacer("-", "_", ".", "_")

func attributeName(name string) string { return strings.ToLower(nameReplacer.Replace(name)) }

type catalogWire struct {
	Family      string
	Releases    []string
	Base, Union []byte
	Masks       []uint64
	Fields      []SchemaNodeID
	Shapes      []variant[familyShape]
	Orders      []variant[[]SchemaNodeID]
	Bindings    []variant[SchemaNodeID]
}

func variants[T any](m map[SchemaNodeID][]masked[T]) []variant[T] {
	var out []variant[T]
	for id, items := range m {
		for _, v := range items {
			out = append(out, variant[T]{id, v.Mask, v.Value})
		}
	}
	slices.SortFunc(out, func(a, b variant[T]) int {
		if a.Node == b.Node {
			return cmp.Compare(a.Mask, b.Mask)
		}
		return cmp.Compare(a.Node, b.Node)
	})
	return out
}

func (c *FamilyCatalog) MarshalBinary() ([]byte, error) {
	base, err := c.base.MarshalBinary()
	if err != nil {
		return nil, err
	}
	union, err := c.union.MarshalBinary()
	if err != nil {
		return nil, err
	}
	w := catalogWire{c.Family, c.Releases, base, union, c.masks, c.fields,
		variants(c.shapes), variants(c.orders), variants(c.bindings)}
	var buf bytes.Buffer
	buf.WriteString(familyMagic)
	if err := gob.NewEncoder(&buf).Encode(w); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func IsFamilyCatalog(raw []byte) bool { return bytes.HasPrefix(raw, []byte(familyMagic)) }

func checkedVariants[T any](items []variant[T], masks []uint64, valid func(variant[T]) bool) (map[SchemaNodeID][]masked[T], error) {
	out := map[SchemaNodeID][]masked[T]{}
	for _, v := range items {
		if int(v.Node) >= len(masks) || v.Mask == 0 || v.Mask & ^masks[v.Node] != 0 || !valid(v) {
			return nil, fmt.Errorf("invalid family override at node %d", v.Node)
		}
		for _, prev := range out[v.Node] {
			if prev.Mask&v.Mask != 0 {
				return nil, fmt.Errorf("overlapping release masks at node %d", v.Node)
			}
		}
		out[v.Node] = append(out[v.Node], masked[T]{v.Mask, v.Value})
	}
	return out, nil
}

func wireSchema(raw []byte) (*Schema, error) {
	s, err := UnmarshalSchema(raw)
	if err != nil {
		return nil, err
	}
	next := uint32(1)
	for i, r := range s.nodes {
		if uint32(i) >= next || r.firstChild != next || r.kind > KindLeafList {
			return nil, fmt.Errorf("invalid family schema record %d", i)
		}
		next += r.numChildren
	}
	if int(next) != s.Len() || s.Name(0) != "configuration" || s.Kind(0) != KindContainer {
		return nil, fmt.Errorf("invalid family schema tree")
	}
	return s, nil
}

func UnmarshalFamilyCatalog(raw []byte) (*FamilyCatalog, error) {
	if !IsFamilyCatalog(raw) {
		return nil, fmt.Errorf("unrecognized family catalog")
	}
	var w catalogWire
	reader := bytes.NewReader(raw[len(familyMagic):])
	if err := gob.NewDecoder(reader).Decode(&w); err != nil {
		return nil, fmt.Errorf("reading family catalog: %w", err)
	}
	if reader.Len() != 0 || !validFamily(w.Family) || len(w.Releases) == 0 || len(w.Releases) > 64 {
		return nil, fmt.Errorf("invalid family catalog directory")
	}
	c := &FamilyCatalog{Family: w.Family, Releases: w.Releases, masks: w.Masks, fields: w.Fields}
	var prior releaseNumber
	for i, rel := range w.Releases {
		n, err := parseRelease(rel)
		if err != nil || n.String() != rel || i > 0 && slices.Compare(n[:], prior[:]) >= 0 {
			return nil, fmt.Errorf("invalid modeled release %q", rel)
		}
		prior = n
	}
	var err error
	if c.base, err = wireSchema(w.Base); err != nil {
		return nil, err
	}
	if c.union, err = wireSchema(w.Union); err != nil {
		return nil, err
	}
	all := uint64(1)<<len(w.Releases) - 1
	if len(w.Masks) != c.base.Len() || len(w.Fields) != c.base.Len() || w.Masks[0] != all || w.Fields[0] != 0 {
		return nil, fmt.Errorf("inconsistent family catalog sizes")
	}
	for i, r := range c.base.nodes {
		if w.Masks[i] == 0 || int(w.Fields[i]) >= c.union.Len() || i != 0 && w.Fields[i] == 0 {
			return nil, fmt.Errorf("invalid family record %d", i)
		}
		for j := range int(r.numChildren) {
			if w.Masks[c.base.Child(SchemaNodeID(i), j)] & ^w.Masks[i] != 0 {
				return nil, fmt.Errorf("invalid child release mask at %d", i)
			}
		}
	}
	c.shapes, err = checkedVariants(w.Shapes, c.masks, func(v variant[familyShape]) bool {
		return int(v.Value.Key) < len(c.base.names) && v.Value.Kind <= KindLeafList
	})
	if err != nil {
		return nil, err
	}
	c.bindings, err = checkedVariants(w.Bindings, c.masks, func(v variant[SchemaNodeID]) bool {
		return v.Node != 0 && v.Value != 0 && int(v.Value) < c.union.Len()
	})
	if err != nil {
		return nil, err
	}
	c.orders, err = checkedVariants(w.Orders, c.masks, func(v variant[[]SchemaNodeID]) bool {
		r := c.base.nodes[v.Node]
		seen := make(map[SchemaNodeID]bool, len(v.Value))
		for _, id := range v.Value {
			if uint32(id) < r.firstChild || uint32(id)-r.firstChild >= r.numChildren || seen[id] || c.masks[id]&v.Mask != v.Mask {
				return false
			}
			seen[id] = true
		}
		for j := range int(r.numChildren) {
			id := c.base.Child(v.Node, j)
			if !seen[id] && c.masks[id]&v.Mask != 0 {
				return false
			}
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	if err := c.validateBindings(); err != nil {
		return nil, err
	}
	return c, nil
}

// Validate the relation between the two trees without projecting 64 copies
// at provider startup. Even an in-range field ID can belong to another parent.
func (c *FamilyCatalog) validateBindings() error {
	parent := make([]SchemaNodeID, c.union.Len())
	for i, r := range c.union.nodes {
		for j := range int(r.numChildren) {
			parent[c.union.Child(SchemaNodeID(i), j)] = SchemaNodeID(i)
		}
	}
	for i, r := range c.base.nodes {
		for j := range int(r.numChildren) {
			child := c.base.Child(SchemaNodeID(i), j)
			check := func(mask uint64, field SchemaNodeID) bool {
				for _, override := range c.bindings[SchemaNodeID(i)] {
					if mask&override.Mask != 0 && override.Value != parent[field] {
						return false
					}
					mask &^= override.Mask
				}
				return mask == 0 || c.fields[i] == parent[field]
			}
			mask := c.masks[child]
			for _, b := range c.bindings[child] {
				if !check(b.Mask, b.Value) {
					return fmt.Errorf("invalid release binding for node %d", child)
				}
				mask &^= b.Mask
			}
			if !check(mask, c.fields[child]) {
				return fmt.Errorf("invalid default binding for node %d", child)
			}
		}
	}
	return nil
}
