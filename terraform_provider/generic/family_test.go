package generic

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"terraform_provider/netconf"
	"terraform_provider/patch"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

type familyDevice struct {
	fakeDevice
	id     netconf.DeviceIdentity
	idErr  error
	probes int
}

func (f *familyDevice) DeviceIdentity(context.Context) (netconf.DeviceIdentity, error) {
	f.probes++
	return f.id, f.idErr
}

func familyModel(t *testing.T) *embeddedModel {
	t.Helper()
	leaf := func(name string) patch.SchemaNode { return patch.SchemaNode{Name: name, Type: "leaf"} }
	old := []patch.SchemaNode{
		leaf("z-first"), leaf("next-hop"),
		{Name: "enable", Type: "leaf", LeafType: "empty"},
		leaf("dial"), leaf("a-last"),
		{Name: "old-only", Type: "container", Status: "deprecated", Children: []patch.SchemaNode{leaf("flag")}},
		{Name: "peer", Type: "list", Key: "site name", OrderedBy: "user", Children: []patch.SchemaNode{leaf("name"), leaf("label"), leaf("site")}},
		{Name: "ordered", Type: "leaf-list", OrderedBy: "user"},
	}
	newer := []patch.SchemaNode{
		leaf("a-last"),
		{Name: "enable", Type: "container", Presence: "enable", Children: []patch.SchemaNode{leaf("limit")}},
		{Name: "next-hop", Type: "leaf-list"},
		{Name: "dial", Type: "container", Children: []patch.SchemaNode{leaf("mode")}},
		leaf("z-first"), leaf("new-only"),
		{Name: "peer", Type: "list", Key: "name", Children: []patch.SchemaNode{leaf("label"), leaf("site"), leaf("name")}},
		{Name: "ordered", Type: "leaf-list"},
	}
	c, err := patch.CompileFamily("es", []string{"25.2R1", "25.4R1"}, func(release string) (*patch.Schema, error) {
		if release == "25.2R1" {
			return patch.CompileSchema(old), nil
		}
		return patch.CompileSchema(newer), nil
	}, &patch.FamilyRegistry{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	return &embeddedModel{raw: gzipped(t, string(b))}
}

func jsonValue(t *testing.T, typ tftypes.Type, json string) tftypes.Value {
	t.Helper()
	raw := tfprotov6.DynamicValue{JSON: []byte(json)}
	v, err := raw.Unmarshal(typ)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func configureFamily(t *testing.T, s *Server, client netconf.Client) []*tfprotov6.Diagnostic {
	t.Helper()
	s.newClient = func(_, _, _, _ string, _ int) (netconf.Client, error) { return client, nil }
	config := jsonValue(t, providerType, `{"username":"test","host":"test","port":830}`)
	resp, err := s.ConfigureProvider(context.Background(), &tfprotov6.ConfigureProviderRequest{Config: dv(t, providerType, config)})
	if err != nil {
		t.Fatal(err)
	}
	return resp.Diagnostics
}

func familyPlan(t *testing.T, s *Server, config, proposed, prior tftypes.Value) *tfprotov6.PlanResourceChangeResponse {
	t.Helper()
	typ := proposed.Type()
	resp, err := s.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		Config: dv(t, typ, config), ProposedNewState: dv(t, typ, proposed), PriorState: dv(t, typ, prior),
	})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func familyApply(t *testing.T, s *Server, plan *tfprotov6.PlanResourceChangeResponse, prior tftypes.Value) *tfprotov6.ApplyResourceChangeResponse {
	t.Helper()
	resp, err := s.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		PlannedState: plan.PlannedState, PlannedPrivate: plan.PlannedPrivate, PriorState: dv(t, prior.Type(), prior),
	})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func requireDiag(t *testing.T, diags []*tfprotov6.Diagnostic, severity tfprotov6.DiagnosticSeverity, snippets ...string) {
	t.Helper()
	var details []string
	for _, d := range diags {
		details = append(details, d.Detail)
		ok := severity == d.Severity
		for _, snippet := range snippets {
			ok = ok && strings.Contains(d.Detail, snippet)
		}
		if ok {
			return
		}
	}
	t.Fatalf("no %s diagnostic with %q in %v", severity, snippets, details)
}

func TestFamilyOfflineSchemaAndInstanceSelection(t *testing.T) {
	model := familyModel(t)
	a, b := newServer("junos-es", model), newServer("junos-es", model)
	offline, _ := a.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	noDiags(t, offline.Diagnostics)
	if !offline.ServerCapabilities.PlanDestroy {
		t.Fatal("Terraform must request a release binding when planning destroy")
	}
	for _, name := range []string{"old_only", "new_only", "dial", "dial_leaf"} {
		if attribute(offline.ResourceSchemas[a.resourceType].Block.Attributes, name) == nil {
			t.Errorf("offline union omitted %s", name)
		}
	}
	resp, _ := a.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{TypeName: a.resourceType})
	noDiags(t, resp.Diagnostics)
	var endpoint map[string]tftypes.Value
	if err := jsonValue(t, providerType, `{"username":"test","port":830}`).As(&endpoint); err != nil {
		t.Fatal(err)
	}
	endpoint["host"] = tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
	a.newClient = func(_, _, _, _ string, _ int) (netconf.Client, error) {
		t.Fatal("must not connect to a default host for an unknown provider endpoint")
		return nil, nil
	}
	incomplete, _ := a.ConfigureProvider(context.Background(), &tfprotov6.ConfigureProviderRequest{
		Config: dv(t, providerType, tftypes.NewValue(providerType, endpoint)),
	})
	requireDiag(t, incomplete.Diagnostics, tfprotov6.DiagnosticSeverityError, "host must be known")
	old := &familyDevice{id: netconf.DeviceIdentity{Family: "es", Release: "25.3R1.8-S1"}}
	newer := &familyDevice{id: netconf.DeviceIdentity{Family: "es", Release: "25.4R1.7"}}
	requireDiag(t, configureFamily(t, a, old), tfprotov6.DiagnosticSeverityWarning, old.id.Release, "25.2R1")
	noDiags(t, configureFamily(t, b, newer))
	aDevice, ad := a.device()
	bDevice, bd := b.device()
	noDiags(t, append(ad, bd...))
	if aDevice.release.selected != "25.2R1" || bDevice.release.selected != "25.4R1" || aDevice.schema == bDevice.schema {
		t.Fatal("configured aliases do not have isolated projections")
	}
	typ := aDevice.typ
	none := tftypes.NewValue(typ, nil)
	v := jsonValue(t, typ, `{"resource_name":"r","next_hop":["one","two"],"new_only":"new","dial":[{"mode":"d"}]}`)
	noDiags(t, familyPlan(t, b, v, v, none).Diagnostics)
	diags := familyPlan(t, a, v, v, none).Diagnostics
	for _, name := range []string{"next_hop", "new_only", "dial"} {
		requireDiag(t, diags, tfprotov6.DiagnosticSeverityError, name, old.id.Release, "25.2R1")
	}
	if old.reads+newer.reads+old.commits+newer.commits != 0 {
		t.Fatal("schema or planning touched device configuration")
	}
	for _, tc := range []struct {
		id      netconf.DeviceIdentity
		err     error
		message string
	}{
		{netconf.DeviceIdentity{Family: "mx", Release: "25.2R1"}, nil, "mx"},
		{netconf.DeviceIdentity{Family: "es", Release: "25.1R1"}, nil, "25.1R1"},
		{netconf.DeviceIdentity{}, nil, "incomplete"},
		{netconf.DeviceIdentity{}, errors.New("ambiguous multi-RE"), "ambiguous"},
	} {
		f := &familyDevice{id: tc.id, idErr: tc.err}
		requireDiag(t, configureFamily(t, a, f), tfprotov6.DiagnosticSeverityError, tc.message)
		if d, _ := a.device(); d != nil || !f.closed || len(f.patches)+f.commits != 0 {
			t.Fatal("failed selection retained a configured client or wrote configuration")
		}
	}
}

func TestFamilyProjectionDiagnostics(t *testing.T) {
	s := newServer("junos-es", familyModel(t))
	f := &familyDevice{id: netconf.DeviceIdentity{Family: "es", Release: "25.2R1.9"}}
	noDiags(t, configureFamily(t, s, f))
	d, _ := s.device()
	typ, none := d.typ, tftypes.NewValue(d.typ, nil)
	for _, tc := range []struct {
		attrs, path, detail string
	}{
		{`"next_hop":[]`, "next_hop", "exactly one"},
		{`"next_hop":[null]`, "next_hop[0]", "null"},
		{`"enable":[]`, "enable", "exactly one"},
		{`"enable":[{"limit":"3"}]`, "enable[0].limit", "not available"},
		{`"old_only":[{},{}]`, "old_only", "at most one"},
		{`"peer":[{"name":"r"}]`, "peer[0].site", "list key"},
		{`"peer":[{"name":"r","site":"s"},{"name":"r","site":"s"}]`, "peer[1]", "duplicate"},
		{`"dial":[{}],"dial_leaf":"off"`, "dial", "not available"},
	} {
		t.Run(tc.path+tc.detail, func(t *testing.T) {
			v := jsonValue(t, typ, `{"resource_name":"r",`+tc.attrs+`}`)
			resp := familyPlan(t, s, v, v, none)
			requireDiag(t, resp.Diagnostics, tfprotov6.DiagnosticSeverityError, tc.path, tc.detail, f.id.Release, "25.2R1")
			for _, diag := range resp.Diagnostics {
				if diag.Attribute == nil {
					t.Fatal("missing protocol diagnostic attribute path")
				}
			}
		})
	}
	v := jsonValue(t, typ, `{"resource_name":"r","enable":[{}],"old_only":[{"flag":"x"}],"new_only":null}`)
	diags := familyPlan(t, s, v, v, none).Diagnostics
	requireDiag(t, diags, tfprotov6.DiagnosticSeverityWarning, "old_only[0].flag", "deprecated", f.id.Release)
	// Validate the user's config, not incidental attributes in ProposedNewState.
	proposed := jsonValue(t, typ, `{"resource_name":"r","new_only":"from-state"}`)
	noDiags(t, familyPlan(t, s, jsonValue(t, typ, `{"resource_name":"r"}`), proposed, none).Diagnostics)

	var attrs map[string]tftypes.Value
	if err := jsonValue(t, typ, `{"resource_name":"r"}`).As(&attrs); err != nil {
		t.Fatal(err)
	}
	attrs["next_hop"] = tftypes.NewValue(typ.AttributeTypes["next_hop"], tftypes.UnknownValue)
	v = tftypes.NewValue(typ, attrs)
	plan := familyPlan(t, s, v, v, none)
	noDiags(t, plan.Diagnostics)
	requireDiag(t, familyApply(t, s, plan, none).Diagnostics, tfprotov6.DiagnosticSeverityError, "next_hop", "unknown at apply")
	attrs["new_only"] = tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
	v = tftypes.NewValue(typ, attrs)
	requireDiag(t, familyPlan(t, s, v, v, none).Diagnostics, tfprotov6.DiagnosticSeverityError, "new_only", "not available")
	if f.reads+f.commits+len(f.patches) != 0 {
		t.Fatal("invalid configuration reached the device")
	}
}

func TestFamilyLifecycleAndWireOrder(t *testing.T) {
	model := familyModel(t)
	for _, tc := range []struct{ release, config, xml, patch string }{
		{"25.2R1.8", `"z_first":"z","next_hop":["one"],"enable":[{}],"dial_leaf":"off","a_last":"a","peer":[{"name":"r","label":"A","site":"w"}]`,
			`<z-first>z</z-first><next-hop>one</next-hop><enable/><dial>off</dial><a-last>a</a-last><peer><site>w</site><name>r</name><label>A</label></peer>`,
			`<z-first OP>z</z-first><next-hop OP>one</next-hop><enable OP/><dial OP>off</dial><a-last OP>a</a-last><peer OP><site>w</site><name>r</name><label OP>A</label></peer>`},
		{"25.4R1", `"z_first":"z","next_hop":["one","two"],"enable":[{"limit":"3"}],"dial":[{"mode":"on"}],"a_last":"a","peer":[{"name":"r","label":"A"}]`,
			`<a-last>a</a-last><enable><limit>3</limit></enable><next-hop>one</next-hop><next-hop>two</next-hop><dial><mode>on</mode></dial><z-first>z</z-first><peer><name>r</name><label>A</label></peer>`,
			`<a-last OP>a</a-last><enable><limit OP>3</limit></enable><next-hop OP>one</next-hop><next-hop OP>two</next-hop><dial><mode OP>on</mode></dial><z-first OP>z</z-first><peer OP><name>r</name><label OP>A</label></peer>`},
	} {
		t.Run(tc.release, func(t *testing.T) {
			s := newServer("junos-es", model)
			f := &familyDevice{id: netconf.DeviceIdentity{Family: "es", Release: tc.release}}
			unmanaged := `<outside><keep/></outside>`
			f.config = unmanaged
			f.onPatch = func(string) string { return tc.xml + unmanaged }
			noDiags(t, configureFamily(t, s, f))
			d, _ := s.device()
			typ, none := d.typ, tftypes.NewValue(d.typ, nil)
			v := jsonValue(t, typ, `{"resource_name":"r",`+tc.config+`}`)
			plan := familyPlan(t, s, v, v, none)
			noDiags(t, plan.Diagnostics)
			applied := familyApply(t, s, plan, none)
			noDiags(t, applied.Diagnostics)
			actual := compactXML(f.patches[0])
			expect := strings.ReplaceAll("<configuration>"+tc.patch+"</configuration>", " OP", ` nc:operation="create"`)
			if actual != expect {
				t.Fatalf("outgoing create patch:\n%s\nwant:\n%s", actual, expect)
			}
			read, _ := s.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{CurrentState: applied.NewState})
			noDiags(t, read.Diagnostics)
			state := decode(t, typ, read.NewState)
			if !state.Equal(decode(t, typ, plan.PlannedState)) {
				t.Fatalf("round-trip changed the published value: %s", state)
			}
			xml, err := ValueToConfig(state, d.schema)
			if err != nil {
				t.Fatal(err)
			}
			data, err := patch.MarshalTree(xml)
			if err != nil || compactXML(string(data)) != "<configuration>"+tc.xml+"</configuration>" {
				t.Fatalf("wrong XML binding: %s (%v)", data, err)
			}
			f.onPatch = func(string) string { return unmanaged }
			destroy := familyPlan(t, s, none, none, state)
			noDiags(t, destroy.Diagnostics)
			noDiags(t, familyApply(t, s, destroy, state).Diagnostics)
			if len(f.patches) != 2 || strings.Contains(f.patches[1], "outside") || f.commits != 2 {
				t.Fatalf("unexpected destroy: %v; commits %d", f.patches, f.commits)
			}
		})
	}
}

func TestFamilySavedPlansAndProtectedDescendants(t *testing.T) {
	s := newServer("junos-es", familyModel(t))
	old := &familyDevice{id: netconf.DeviceIdentity{Family: "es", Release: "25.2R1.8"}}
	newer := &familyDevice{id: netconf.DeviceIdentity{Family: "es", Release: "25.4R1"}}
	noDiags(t, configureFamily(t, s, old))
	d, _ := s.device()
	typ, none := d.typ, tftypes.NewValue(d.typ, nil)
	v := jsonValue(t, typ, `{"resource_name":"r","z_first":"yes"}`)
	plan := familyPlan(t, s, v, v, none)
	noDiags(t, plan.Diagnostics)
	noDiags(t, configureFamily(t, s, newer))
	replanned := familyPlan(t, s, v, v, none)
	if decode(t, typ, replanned.PlannedState).Equal(decode(t, typ, plan.PlannedState)) {
		t.Fatal("apply-time replan would silently switch release")
	}
	requireDiag(t, familyApply(t, s, plan, none).Diagnostics, tfprotov6.DiagnosticSeverityError, old.id.Release, newer.id.Release)
	newer.id.Release = "25.4R1.9"
	requireDiag(t, familyApply(t, s, replanned, none).Diagnostics, tfprotov6.DiagnosticSeverityError, "25.4R1.9", "new plan")
	if newer.commits+newer.reads+len(newer.patches) != 0 {
		t.Fatal("stale plan reached the device")
	}

	newer.id.Release = "25.4R1"
	for _, tc := range []struct{ state, raw string }{
		{`"peer":[{"name":"r","label":"A"}]`, `<peer><name>r</name><label>A</label><unmodeled/></peer>`},
		{`"enable":[{"limit":"3"}]`, `<enable><limit>3</limit><unmodeled/></enable>`},
	} {
		prior := jsonValue(t, typ, `{"resource_name":"r",`+tc.state+`}`)
		newer.config = tc.raw
		for _, desired := range []tftypes.Value{v, none} {
			planned := familyPlan(t, s, desired, desired, prior)
			resp := familyApply(t, s, planned, prior)
			requireDiag(t, resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "unmodeled", newer.id.Release)
			if newer.commits+len(newer.patches)+len(newer.loads) != 0 {
				t.Fatal("destructive parent edit or fallback reached the device")
			}
		}
	}
}

func TestFamilyRefreshReportsOrderedDrift(t *testing.T) {
	s := newServer("junos-es", familyModel(t))
	for _, tc := range []struct{ release, order string }{{"25.2R1", `"second","first"`}, {"25.4R1", `"first","second"`}} {
		f := &familyDevice{id: netconf.DeviceIdentity{Family: "es", Release: tc.release}}
		noDiags(t, configureFamily(t, s, f))
		d, _ := s.device()
		f.config = `<ordered>second</ordered><ordered>first</ordered>`
		prior, _ := d.withBinding(jsonValue(t, d.typ, `{"resource_name":"r","ordered":["first","second"]}`))
		read, _ := s.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{CurrentState: dv(t, d.typ, prior)})
		noDiags(t, read.Diagnostics)
		want, _ := d.withBinding(jsonValue(t, d.typ, fmt.Sprintf(`{"resource_name":"r","ordered":[%s]}`, tc.order)))
		if !decode(t, d.typ, read.NewState).Equal(want) {
			t.Fatalf("wrong %s read ordering", tc.release)
		}
	}
}

type fallbackDevice struct {
	*familyDevice
	afterLoad string
}

func (f *fallbackDevice) SendDirectTransaction(obj interface{}, commit bool) error {
	err := f.familyDevice.SendDirectTransaction(obj, commit)
	f.config = f.afterLoad
	return err
}

func TestFamilyDoesNotClaimUserOrderedListConvergence(t *testing.T) {
	model := familyModel(t)
	reversed := `<peer><site>w</site><name>b</name></peer><peer><site>w</site><name>a</name></peer>`
	for _, tc := range []struct {
		name, initial, afterPatch string
		commits                   int
	}{
		{"existing reorder", reversed, "", 0},
		{"readback after patch", "", reversed, 1},
		{"readback after fallback", "", "", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newServer("junos-es", model)
			f := &fallbackDevice{
				familyDevice: &familyDevice{id: netconf.DeviceIdentity{Family: "es", Release: "25.2R1"}},
				afterLoad:    reversed,
			}
			f.config = tc.initial
			f.onPatch = func(string) string { return tc.afterPatch }
			noDiags(t, configureFamily(t, s, f))
			d, _ := s.device()
			v := jsonValue(t, d.typ, `{"resource_name":"r","peer":[{"name":"a","site":"w"},{"name":"b","site":"w"}]}`)
			none := tftypes.NewValue(d.typ, nil)
			plan := familyPlan(t, s, v, v, none)
			noDiags(t, plan.Diagnostics)
			resp := familyApply(t, s, plan, none)
			requireDiag(t, resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "user-ordered", "configuration/peer", "cannot safely move")
			if f.commits != tc.commits {
				t.Fatalf("committed %d times, want %d", f.commits, tc.commits)
			}
		})
	}
}

// The one differing field below does not affect the Terraform type or chosen
// release. A catalog correction must still invalidate an already saved plan.
func TestFamilySavedPlanBindsExactCatalog(t *testing.T) {
	makeServer := func(status string) *Server {
		c, err := patch.CompileFamily("es", []string{"25.2R1"}, func(string) (*patch.Schema, error) {
			return patch.CompileSchema([]patch.SchemaNode{{Name: "foo", Type: "leaf", Status: status}}), nil
		}, &patch.FamilyRegistry{})
		if err != nil {
			t.Fatal(err)
		}
		b, err := c.MarshalBinary()
		if err != nil {
			t.Fatal(err)
		}
		return NewServer("junos-es", b)
	}
	old, corrected := makeServer(""), makeServer("deprecated")
	f := &familyDevice{id: netconf.DeviceIdentity{Family: "es", Release: "25.2R1.8"}}
	noDiags(t, configureFamily(t, old, f))
	noDiags(t, configureFamily(t, corrected, f))
	d, _ := old.device()
	v := jsonValue(t, d.typ, `{"resource_name":"r","foo":"x"}`)
	none := tftypes.NewValue(d.typ, nil)
	prior := familyPlan(t, old, v, v, none)
	current := familyPlan(t, corrected, v, v, none)
	if bindingOf(decode(t, d.typ, prior.PlannedState)) == bindingOf(decode(t, d.typ, current.PlannedState)) {
		t.Fatal("Terraform would accept an apply-time replan with a corrected catalog")
	}
	requireDiag(t, familyApply(t, corrected, prior, none).Diagnostics, tfprotov6.DiagnosticSeverityError, "catalog sha256:", "new plan")
	if f.commits+f.reads+len(f.patches) != 0 {
		t.Fatal("catalog mismatch was not caught before device access")
	}
}

func TestFamilyFallbackCannotOverwriteUnmodeledContent(t *testing.T) {
	s := newServer("junos-es", familyModel(t))
	f := &familyDevice{id: netconf.DeviceIdentity{Family: "es", Release: "25.2R1"}}
	f.config = `<z-first><unmodeled/></z-first>`
	noDiags(t, configureFamily(t, s, f))
	d, _ := s.device()
	v := jsonValue(t, d.typ, `{"resource_name":"r","z_first":"","a_last":"change"}`)
	none := tftypes.NewValue(d.typ, nil)
	plan := familyPlan(t, s, v, v, none)
	noDiags(t, plan.Diagnostics)
	resp := familyApply(t, s, plan, none)
	requireDiag(t, resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "fallback merge", "z-first/unmodeled")
	if len(f.patches) != 1 || strings.Contains(f.patches[0], "z-first") || len(f.loads) != 0 {
		t.Fatalf("unsafe fallback submitted: patches %v, loads %v", f.patches, f.loads)
	}
}
