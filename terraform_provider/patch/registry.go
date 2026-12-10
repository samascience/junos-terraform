package patch

import (
	"fmt"
	"math/bits"
	"regexp"
)

// FamilyRegistry is a source artifact. No published field is removed, even
// when none of the currently modeled releases can write it.
type FamilyRegistry struct {
	Version int               `json:"version"`
	Family  string            `json:"family"`
	Fields  []RegisteredField `json:"fields"`
}

type RegisteredField struct {
	XML      string            `json:"xml"`
	Name     string            `json:"name"`
	Kind     NodeKind          `json:"kind"`
	Forms    uint8             `json:"forms"`
	Children []RegisteredField `json:"children,omitempty"`

	node SchemaNodeID
	mask uint64
}

const (
	formLeaf uint8 = 1 << iota
	formEmpty
	formLeafList
	formContainer
	formPresence
	formList
)

func (s familyShape) form() uint8 {
	switch s.Kind {
	case KindLeaf:
		if s.Flags&flagEmptyLeaf != 0 {
			return formEmpty
		}
		return formLeaf
	case KindContainer:
		if s.Flags&flagPresence != 0 {
			return formPresence
		}
		return formContainer
	case KindList:
		return formList
	default:
		return formLeafList
	}
}

func tfKind(forms uint8) NodeKind {
	switch {
	case forms&(formContainer|formPresence) != 0:
		return KindContainer
	case forms&formList != 0:
		return KindList
	case forms&formLeafList != 0:
		return KindLeafList
	default:
		return KindLeaf
	}
}

func (k NodeKind) String() string {
	switch k {
	case KindLeaf:
		return "leaf"
	case KindLeafList:
		return "leaf-list"
	case KindList:
		return "list"
	default:
		return "container"
	}
}

func compatibleForms(form, remaining uint8, initial bool) uint8 {
	var group uint8
	switch form {
	case formEmpty, formLeaf:
		group = formEmpty | formLeaf
	case formPresence, formContainer:
		group = formPresence | formContainer
	default:
		group = form
	}
	if initial {
		if remaining&formPresence != 0 && remaining&formEmpty != 0 {
			if form == formEmpty || form == formPresence || form == formContainer {
				return remaining & (formEmpty | formPresence | formContainer)
			}
			group &^= formEmpty
		}
		if remaining&formLeafList != 0 && form&(formLeaf|formLeafList|formEmpty) != 0 {
			group |= formLeafList | formLeaf
			if remaining&formPresence == 0 {
				group |= formEmpty
			}
		}
	}
	return remaining & group
}

var validAttribute = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

func (c *FamilyCatalog) buildBindings(reg *FamilyRegistry) error {
	if reg.Version == 0 && reg.Family == "" && len(reg.Fields) == 0 {
		reg.Version, reg.Family = 1, c.Family
	}
	if reg.Family != c.Family || reg.Version != 1 {
		return fmt.Errorf("incompatible registry %q version %d for %s", reg.Family, reg.Version, c.Family)
	}
	root := RegisteredField{Name: "configuration", Kind: KindContainer, Children: reg.Fields, mask: c.masks[0]}
	if err := c.registerChildren(&root, ""); err != nil {
		return err
	}
	reg.Fields = root.Children
	b := schemaBuilder{nameIDs: map[string]uint32{"": 0}, s: &Schema{names: []string{""}}}
	c.fields = make([]SchemaNodeID, c.base.Len())
	fields := []*RegisteredField{&root}
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		b.s.nodes = append(b.s.nodes, schemaRecord{name: b.name(f.Name), kind: f.Kind, firstChild: uint32(len(fields)), numChildren: uint32(len(f.Children))})
		for j := range f.Children {
			fields = append(fields, &f.Children[j])
		}
		if f.mask != 0 && i != 0 {
			if c.fields[f.node] == 0 {
				c.fields[f.node] = SchemaNodeID(i)
			} else {
				c.bindings[f.node] = append(c.bindings[f.node], masked[SchemaNodeID]{f.mask, SchemaNodeID(i)})
			}
		}
		// Do not carry private compilation state into a subsequent build.
		f.node, f.mask = 0, 0
	}
	c.union = b.s
	return nil
}

func (c *FamilyCatalog) registerChildren(parent *RegisteredField, path string) error {
	names := make(map[string]bool, len(parent.Children))
	if path == "" {
		names["resource_name"] = true
		names["jtaf_device_binding"] = true
	}
	byXML := make(map[string][]int, len(parent.Children))
	for i, f := range parent.Children {
		if f.XML == "" || !validAttribute.MatchString(f.Name) || names[f.Name] || f.Forms == 0 || f.Forms >= 64 ||
			tfKind(f.Forms) != f.Kind || f.Kind != KindContainer && f.Kind != KindList && len(f.Children) != 0 {
			return fmt.Errorf("invalid registered field %s/%s", path, f.Name)
		}
		for _, j := range byXML[f.XML] {
			if parent.Children[j].Forms&f.Forms != 0 {
				return fmt.Errorf("overlapping registered forms for %s/%s", path, f.XML)
			}
		}
		names[f.Name] = true
		byXML[f.XML] = append(byXML[f.XML], i)
	}
	if parent.mask != 0 && (parent.Kind == KindContainer || parent.Kind == KindList) {
		for i := range c.base.NumChildren(parent.node) {
			id := c.base.Child(parent.node, i)
			mask := c.masks[id] & parent.mask
			if mask == 0 {
				continue
			}
			var masks [6]uint64
			r := c.base.nodes[id]
			baseMask := mask
			for _, o := range c.shapes[id] {
				masks[bits.TrailingZeros8(o.Value.form())] |= o.Mask & mask
				baseMask &^= o.Mask
			}
			base := familyShape{r.key, r.kind, r.flags}
			masks[bits.TrailingZeros8(base.form())] |= baseMask
			xmlName := c.base.Name(id)
			initial := len(byXML[xmlName]) == 0
			var forms uint8
			for j, m := range masks {
				if m != 0 {
					forms |= 1 << j
				}
			}
			for forms != 0 {
				first := 64
				var form uint8
				for j, m := range masks {
					if forms&(1<<j) != 0 && bits.TrailingZeros64(m) < first {
						form, first = 1<<j, bits.TrailingZeros64(m)
					}
				}
				var field *RegisteredField
				for _, j := range byXML[xmlName] {
					f := &parent.Children[j]
					if f.Forms&form != 0 {
						field = f
						break
					}
				}
				if field == nil {
					group := compatibleForms(form, forms, initial)
					for _, j := range byXML[xmlName] {
						group &^= parent.Children[j].Forms
					}
					// Same-kind changes that do not alter the wire type (e.g.
					// a container gained presence) can retain their binding.
					for _, j := range byXML[xmlName] {
						f := &parent.Children[j]
						if f.Kind == tfKind(group) && (group&^(formEmpty|formLeaf) == 0 ||
							group&^(formContainer|formPresence) == 0) {
							f.Forms |= group
							field = f
							break
						}
					}
					if field == nil {
						name := attributeName(xmlName)
						kind := tfKind(group)
						if len(byXML[xmlName]) != 0 || names[name] {
							name += "_" + attributeName(kind.String())
						}
						if names[name] || !validAttribute.MatchString(name) {
							return fmt.Errorf("unresolved attribute collision or invalid name at %s/%s: %s", path, xmlName, name)
						}
						names[name] = true
						byXML[xmlName] = append(byXML[xmlName], len(parent.Children))
						parent.Children = append(parent.Children, RegisteredField{XML: xmlName, Name: name, Kind: kind, Forms: group})
						field = &parent.Children[len(parent.Children)-1]
					}
				}
				field.node = id
				for j, m := range masks {
					if field.Forms&(1<<j) != 0 {
						field.mask |= m
					}
				}
				forms &^= field.Forms
			}
		}
	}
	for i := range parent.Children {
		f := &parent.Children[i]
		if len(f.Children) != 0 || f.mask != 0 && c.base.NumChildren(f.node) != 0 {
			if err := c.registerChildren(f, path+"/"+f.Name); err != nil {
				return err
			}
		}
	}
	return nil
}
