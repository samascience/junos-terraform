package generic

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"terraform_provider/patch"
)

func (d *device) diffPatch(diff map[string]patch.Change, name string, raw *patch.Node) ([]byte, error) {
	if d.release == nil {
		return patch.CreateDiffPatch(diff, name)
	}
	// With no planMap, the builder does not coalesce leaf deletes into
	// container deletes. Entry and presence deletes can still be destructive.
	b, err := patch.CreateDiffPatchWithSchema(diff, nil, name, d.schema)
	if err != nil {
		return nil, err
	}
	edits, err := patch.BuildTree(b)
	if err != nil {
		return nil, err
	}
	if err := guardEdits(edits, raw, d.schema, 0, "configuration", false); err != nil {
		return nil, fmt.Errorf("%s: %w", d.release.description(), err)
	}
	return b, nil
}

func xmlChild(s *patch.Schema, parent patch.SchemaNodeID, tag string) (patch.SchemaNodeID, bool) {
	for i := range s.NumChildren(parent) {
		n := s.Child(parent, i)
		if s.Name(n) == tag {
			return n, true
		}
	}
	return 0, false
}

func xmlValue(entry *patch.Node, tag string) (string, bool) {
	for _, field := range entry.Children {
		if field.Tag == tag {
			return field.Text, true
		}
	}
	return "", false
}

// Missing key components in native Junos choices must not narrow the
// protection to the wrong sibling. Check every potentially matching entry.
func matchesEdit(edit, live *patch.Node, keys string) bool {
	if live.Tag != edit.Tag {
		return false
	}
	for _, key := range strings.Fields(keys) {
		if want, ok := xmlValue(edit, key); ok {
			have, found := xmlValue(live, key)
			if !found || have != want {
				return false
			}
		}
	}
	return true
}

func unmodeled(node *patch.Node, s *patch.Schema, id patch.SchemaNodeID, path string) string {
	for _, child := range node.Children {
		childPath := path + "/" + child.Tag
		n, ok := xmlChild(s, id, child.Tag)
		if !ok {
			return childPath
		}
		if at := unmodeled(child, s, n, childPath); at != "" {
			return at
		}
	}
	return ""
}

func guardEdits(edits, raw *patch.Node, s *patch.Schema, parent patch.SchemaNodeID, path string, merge bool) error {
	for _, edit := range edits.Children {
		n, ok := xmlChild(s, parent, edit.Tag)
		if !ok {
			return fmt.Errorf("generated edit contains unmodeled element %s/%s", path, edit.Tag)
		}
		at := path + "/" + edit.Tag
		for _, live := range raw.Children {
			if !matchesEdit(edit, live, s.Key(n)) {
				continue
			}
			op := edit.Attrs["operation"]
			if merge && (s.Kind(n) == patch.KindLeaf || s.Kind(n) == patch.KindLeafList) {
				op = "replace"
			}
			if op == "delete" || op == "replace" {
				if unknown := unmodeled(live, s, n, at); unknown != "" {
					return fmt.Errorf("refusing to %s %s: it would remove unmodeled device configuration at %s", op, at, unknown)
				}
			}
			if err := guardEdits(edit, live, s, n, at, merge); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *device) checkEntryOrder(current, plan *patch.Node) error {
	if d.release == nil {
		return nil
	}
	if err := projectedOrder(current, plan, d.schema, 0, "configuration", true); err != nil {
		return fmt.Errorf("%s: %w", d.release.description(), err)
	}
	return nil
}

// For refresh, align only unordered collections to prior state. For apply,
// check the relative order of existing keyed list entries against the plan:
// their leaf maps describe membership and values but cannot express a move.
// current is canonical, so like-tag children occupy contiguous runs.
func projectedOrder(current, ref *patch.Node, s *patch.Schema, parent patch.SchemaNodeID, path string, check bool) error {
	for start := 0; start < len(current.Children); {
		tag := current.Children[start].Tag
		end := start + 1
		for end < len(current.Children) && current.Children[end].Tag == tag {
			end++
		}
		items := current.Children[start:end]
		start = end
		n, ok := xmlChild(s, parent, tag)
		if !ok {
			continue
		}
		info := s.Info(n)
		if info.Kind == patch.KindLeaf || (check && info.Kind == patch.KindLeafList) {
			continue
		}
		identity := func(node *patch.Node) string {
			if info.Kind == patch.KindLeafList {
				return node.Text
			}
			var b strings.Builder
			for _, k := range strings.Fields(info.ListKey) {
				if text, present := xmlValue(node, k); present {
					b.WriteString(strconv.Quote(text))
				} else {
					b.WriteByte('-')
				}
			}
			return b.String()
		}
		refs := map[string]*patch.Node{}
		rank := map[string]int{}
		if ref != nil {
			for _, child := range ref.Children {
				if child.Tag == tag {
					id := identity(child)
					rank[id], refs[id] = len(rank), child
				}
			}
		}
		at := path + "/" + tag
		if check && info.OrderedByUser && info.Kind == patch.KindList {
			prev := -1
			for _, item := range items {
				if r, found := rank[identity(item)]; found {
					if r <= prev {
						return fmt.Errorf("user-ordered list %s has a different entry order; NETCONF diff cannot safely move these entries", at)
					}
					prev = r
				}
			}
		}
		if !check && !info.OrderedByUser && (info.ListKey != "" || info.Kind == patch.KindLeafList) {
			sort.SliceStable(items, func(i, j int) bool {
				a, b := identity(items[i]), identity(items[j])
				ia, oka := rank[a]
				ib, okb := rank[b]
				if oka != okb {
					return oka
				}
				if oka {
					return ia < ib
				}
				return a < b
			})
		}
		for _, item := range items {
			if len(item.Children) > 0 {
				if err := projectedOrder(item, refs[identity(item)], s, n, at, check); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
