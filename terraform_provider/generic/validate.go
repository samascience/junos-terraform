package generic

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"terraform_provider/patch"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

type fieldPath struct {
	attr *tftypes.AttributePath
	text string
}

func (p fieldPath) child(name string) fieldPath {
	text := name
	if p.text != "" {
		text = p.text + "." + name
	}
	return fieldPath{p.attr.WithAttributeName(name), text}
}

func (p fieldPath) index(i int) fieldPath {
	return fieldPath{p.attr.WithElementKeyInt(i), fmt.Sprintf("%s[%d]", p.text, i)}
}

type releaseCheck struct {
	*releaseView
	plan  bool
	diags []*tfprotov6.Diagnostic
}

func (d *device) validate(v tftypes.Value, plan bool) []*tfprotov6.Diagnostic {
	check := &releaseCheck{releaseView: d.release, plan: plan}
	if !v.IsNull() {
		check.object(v, 0, fieldPath{attr: tftypes.NewAttributePath()})
	}
	return check.diags
}

func (c *releaseCheck) report(p fieldPath, severity tfprotov6.DiagnosticSeverity, message string) {
	summary := "Configuration not valid for selected Junos release"
	if severity == tfprotov6.DiagnosticSeverityWarning {
		summary = "Deprecated Junos configuration"
	}
	c.diags = append(c.diags, &tfprotov6.Diagnostic{
		Severity: severity, Summary: summary, Attribute: p.attr,
		Detail: fmt.Sprintf("%s: %s (%s).", p.text, message, c.description()),
	})
}

func (c *releaseCheck) known(v tftypes.Value, p fieldPath) bool {
	if !v.IsKnown() && !c.plan {
		c.report(p, tfprotov6.DiagnosticSeverityError, "value is still unknown at apply")
	}
	return v.IsKnown()
}

func (c *releaseCheck) object(v tftypes.Value, parent patch.SchemaNodeID, p fieldPath) {
	if !c.known(v, p) {
		return
	}
	var attrs map[string]tftypes.Value
	if err := v.As(&attrs); err != nil {
		c.report(p, tfprotov6.DiagnosticSeverityError, "expected an object")
		return
	}
	active := make(map[string]patch.SchemaNodeID, c.schema.NumChildren(parent))
	for i := range c.schema.NumChildren(parent) {
		n := c.schema.Child(parent, i)
		name, _ := c.schema.Binding(n)
		active[name] = n
	}
	var supplied []string
	for name, val := range attrs {
		if val.IsNull() || (parent == 0 && (name == resourceNameAttribute || name == bindingAttribute)) {
			continue
		}
		supplied = append(supplied, name)
	}
	sort.Strings(supplied)
	for _, name := range supplied {
		child := p.child(name)
		n, ok := active[name]
		if !ok {
			c.report(child, tfprotov6.DiagnosticSeverityError, "this attribute or XML form is not available")
			continue
		}
		info := c.schema.Info(n)
		if c.plan && (info.Status == "deprecated" || info.Status == "obsolete") {
			c.report(child, tfprotov6.DiagnosticSeverityWarning, "this node or an ancestor is "+info.Status)
		}
		c.value(attrs[name], n, child, info)
	}
}

func (c *releaseCheck) value(v tftypes.Value, n patch.SchemaNodeID, p fieldPath, info patch.NodeInfo) {
	if !c.known(v, p) {
		return
	}
	_, wire := c.schema.Binding(n)
	if wire == patch.KindLeaf {
		c.scalar(v, p, info)
		return
	}
	var items []tftypes.Value
	if err := v.As(&items); err != nil {
		c.report(p, tfprotov6.DiagnosticSeverityError, "expected a list")
		return
	}
	switch {
	case info.Kind == patch.KindLeaf && len(items) != 1:
		c.report(p, tfprotov6.DiagnosticSeverityError, "a configured leaf requires exactly one item")
	case info.Kind == patch.KindContainer && len(items) > 1:
		c.report(p, tfprotov6.DiagnosticSeverityError, "a container accepts at most one object")
	}
	var keys []string
	for _, key := range strings.Fields(info.ListKey) {
		found := false
		for i := range c.schema.NumChildren(n) {
			child := c.schema.Child(n, i)
			if c.schema.Name(child) == key {
				name, _ := c.schema.Binding(child)
				keys = append(keys, name)
				found = true
				break
			}
		}
		// Native Junos choices use the selected case element, not these
		// synthetic YANG key leaves. Other missing keys are not safe to edit.
		if len(items) != 0 && !found && key != "choice-ident" && key != "choice-value" {
			c.report(p, tfprotov6.DiagnosticSeverityError, fmt.Sprintf("the model does not expose required list key %q", key))
		}
	}
	seen := map[string]bool{}
	for i, item := range items {
		ip := p.index(i)
		if item.IsNull() {
			c.report(ip, tfprotov6.DiagnosticSeverityError, "null list elements are not configuration")
			continue
		}
		if !c.known(item, ip) {
			continue
		}
		var identity string
		if wire == patch.KindLeafList {
			identity = c.scalar(item, ip, info)
		} else {
			c.object(item, n, ip)
			identity = c.listIdentity(item, ip, keys)
		}
		if identity != "" {
			if seen[identity] {
				c.report(ip, tfprotov6.DiagnosticSeverityError, "duplicate list value or entry key")
			}
			seen[identity] = true
		}
	}
}

func (c *releaseCheck) scalar(v tftypes.Value, p fieldPath, info patch.NodeInfo) string {
	var text string
	if err := v.As(&text); err != nil {
		c.report(p, tfprotov6.DiagnosticSeverityError, "expected a string")
	} else if info.EmptyLeaf && text != "" {
		c.report(p, tfprotov6.DiagnosticSeverityError, "a YANG empty leaf requires an empty string")
	}
	return strconv.Quote(text)
}

func (c *releaseCheck) listIdentity(v tftypes.Value, p fieldPath, keys []string) string {
	if len(keys) == 0 {
		return ""
	}
	var attrs map[string]tftypes.Value
	if v.As(&attrs) != nil {
		return ""
	}
	var id strings.Builder
	complete := true
	for _, name := range keys {
		k := attrs[name]
		if k.IsNull() {
			c.report(p.child(name), tfprotov6.DiagnosticSeverityError, "required list key is missing")
			complete = false
			continue
		}
		var text string
		if k.IsKnown() && !k.Type().Is(tftypes.String) {
			// A scalar key may have a published list-of-string binding.
			var items []tftypes.Value
			if k.As(&items) != nil || len(items) != 1 {
				complete = false
				continue
			}
			k = items[0]
		}
		if !k.IsKnown() || k.IsNull() || k.As(&text) != nil {
			complete = false
			continue
		}
		if len(keys) == 1 && text == "" {
			c.report(p.child(name), tfprotov6.DiagnosticSeverityError, "list key must not be empty")
		}
		id.WriteString(strconv.Quote(text))
	}
	if !complete {
		return ""
	}
	return id.String()
}
