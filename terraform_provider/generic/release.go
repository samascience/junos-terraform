package generic

import (
	"context"
	"fmt"
	"maps"

	"terraform_provider/netconf"
	"terraform_provider/patch"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// Terraform replans creates/updates during apply, replacing PlannedPrivate.
// Core compares known planned attributes across that replan, so the public
// stamp protects saved plans even when the new release accepts the same HCL.
// Destroy has no planned object; its binding travels in PlannedPrivate.
const bindingAttribute = "jtaf_device_binding"

type releaseView struct {
	identity    netconf.DeviceIdentity
	selected    string
	fingerprint string
	schema      *patch.Schema
}

func (r *releaseView) description() string {
	return fmt.Sprintf("%s %s (model %s)", r.identity.Family, r.identity.Release, r.selected)
}

func (r *releaseView) stamp() string {
	return r.description() + "; catalog sha256:" + r.fingerprint
}

func readIdentity(ctx context.Context, client netconf.Client) (netconf.DeviceIdentity, error) {
	probe, ok := client.(netconf.IdentityReader)
	if !ok {
		return netconf.DeviceIdentity{}, fmt.Errorf("NETCONF client does not provide structured device identity")
	}
	id, err := probe.DeviceIdentity(ctx)
	if err != nil {
		return id, fmt.Errorf("reading device identity: %w", err)
	}
	if id.Family == "" || id.Release == "" {
		return id, fmt.Errorf("incomplete device identity: family %q, release %q", id.Family, id.Release)
	}
	return id, nil
}

func selectRelease(ctx context.Context, client netconf.Client, model compiledModel) (*releaseView, *tfprotov6.Diagnostic, error) {
	c := model.catalog
	id, err := readIdentity(ctx, client)
	if err != nil {
		return nil, nil, err
	}
	if id.Family != c.Family {
		return nil, nil, fmt.Errorf("device reports family %q, release %q; provider models family %q", id.Family, id.Release, c.Family)
	}
	selected, fallback, err := c.Select(id.Release)
	if err != nil {
		return nil, nil, err
	}
	schema, err := c.Project(selected)
	if err != nil {
		return nil, nil, err
	}
	r := &releaseView{identity: id, selected: selected, schema: schema, fingerprint: model.fingerprint}
	if fallback {
		return r, warningDiag("Using an earlier Junos model", fmt.Sprintf("Device reports %s %s; selected the nearest earlier model %s.", id.Family, id.Release, selected)), nil
	}
	return r, nil, nil
}

func (d *device) checkIdentity(ctx context.Context) error {
	if d.release == nil {
		return nil
	}
	id, err := readIdentity(ctx, d.client)
	if err != nil {
		return err
	}
	if id != d.release.identity {
		return fmt.Errorf("configured for %s but device now reports %s %s; generate a new plan", d.release.description(), id.Family, id.Release)
	}
	return nil
}

func (d *device) checkPlan(ctx context.Context, planned tftypes.Value, private []byte) error {
	want := d.release.stamp()
	if string(private) != want {
		return fmt.Errorf("saved plan binding %q does not match configured %s; generate a new plan", private, want)
	}
	if got := bindingOf(planned); !planned.IsNull() && got != want {
		return fmt.Errorf("planned %s %q does not match configured %s; generate a new plan", bindingAttribute, got, want)
	}
	return d.checkIdentity(ctx)
}

func bindingOf(v tftypes.Value) string {
	var attrs map[string]tftypes.Value
	if !v.IsKnown() || v.IsNull() || v.As(&attrs) != nil {
		return ""
	}
	var stamp string
	if b, ok := attrs[bindingAttribute]; ok && b.IsKnown() && !b.IsNull() {
		_ = b.As(&stamp)
	}
	return stamp
}

func (d *device) withBinding(v tftypes.Value) (tftypes.Value, error) {
	if d.release == nil || v.IsNull() {
		return v, nil
	}
	var attrs map[string]tftypes.Value
	if err := v.As(&attrs); err != nil {
		return tftypes.Value{}, err
	}
	attrs = maps.Clone(attrs)
	attrs[bindingAttribute] = tftypes.NewValue(tftypes.String, d.release.stamp())
	return tftypes.NewValue(d.typ, attrs), nil
}
