package netconf

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"regexp"
	"strings"

	nc "nemith.io/netconf"
)

// DeviceIdentity is the YANG family and the release reported by the device.
// Release retains build numbers, service-release suffixes and Evolved markers.
type DeviceIdentity struct {
	Family  string
	Release string
}

// IdentityReader is optional: single-release providers do not probe devices.
type IdentityReader interface {
	DeviceIdentity(context.Context) (DeviceIdentity, error)
}

var _ IdentityReader = (*GoNCClient)(nil)

var errIdentityGuard = errors.New("NETCONF identity check failed")

// DeviceIdentity reads the current identity. The first successful result pins
// this client: no configuration RPC can use a new session until its identity
// matches, and a failed initial probe does not opt back into legacy behavior.
func (g *GoNCClient) DeviceIdentity(ctx context.Context) (DeviceIdentity, error) {
	g.Lock.Lock()
	defer g.Lock.Unlock()
	g.sessionMu.Lock()
	defer g.sessionMu.Unlock()

	if g.identity == nil {
		g.identity = &DeviceIdentity{}
	}
	if err := g.openLocked(ctx); err != nil {
		return DeviceIdentity{}, fmt.Errorf("%w: %w", errIdentityGuard, err)
	}
	return g.verifyIdentityLocked(ctx)
}

func (g *GoNCClient) verifyIdentityLocked(ctx context.Context) (DeviceIdentity, error) {
	id, err := probeIdentity(ctx, func(ctx context.Context, op string) (string, error) {
		return g.sendLocked(ctx, op, parseIdentityRPC)
	})
	if err == nil && g.identity.Family != "" && *g.identity != id {
		err = fmt.Errorf("device changed from %s %s to %s %s; reconfigure and re-plan",
			g.identity.Family, g.identity.Release, id.Family, id.Release)
	}
	if err != nil {
		_ = g.closeLocked(ctx)
		return DeviceIdentity{}, fmt.Errorf("%w: %w", errIdentityGuard, err)
	}
	*g.identity = id
	return id, nil
}

// Do not treat a partial multi-RE response (data plus a member's refusal)
// as evidence that the whole device doesn't implement this particular RPC.
func parseIdentityRPC(raw []byte) (string, error) {
	payload, err := parseReply(raw)
	if unsupportedIdentityRPC(err) {
		var reply struct {
			Children []identityNode `xml:",any"`
		}
		if xml.Unmarshal(raw, &reply) != nil || len(reply.Children) != 1 || reply.Children[0].XMLName.Local != "rpc-error" {
			return "", fmt.Errorf("incomplete identity RPC reply: %v", err)
		}
	}
	return payload, err
}

const (
	systemInfo   = "system-information"
	softwareInfo = "software-information"
)

func probeIdentity(ctx context.Context, send operationExecutor) (DeviceIdentity, error) {
	var id DeviceIdentity
	for _, info := range []string{systemInfo, softwareInfo} {
		if err := ctx.Err(); err != nil {
			return DeviceIdentity{}, err
		}
		rpc := "get-" + info
		reply, err := send(ctx, "<"+rpc+"/>")
		if unsupportedIdentityRPC(err) {
			continue
		}
		if err == nil {
			err = parseIdentityReply(reply, info, &id)
		}
		if err != nil {
			return DeviceIdentity{}, fmt.Errorf("%s: %w", rpc, err)
		}
	}
	if id.Family == "" {
		return DeviceIdentity{}, errors.New("neither identity RPC is supported")
	}
	return id, nil
}

func unsupportedIdentityRPC(err error) bool {
	var errs nc.RPCErrors
	if !errors.As(err, &errs) || len(errs) == 0 {
		return false
	}
	for _, rpcErr := range errs {
		// These RPCs have no arguments. Unknown-element means the
		// operation itself isn't recognized; access-denied is not optional.
		if rpcErr.Tag != nc.ErrOperationNotSupported && rpcErr.Tag != nc.ErrUnknownElement {
			return false
		}
	}
	return true
}

type identityNode struct {
	XMLName  xml.Name
	Text     string         `xml:",chardata"`
	Children []identityNode `xml:",any"`
}

func parseIdentityReply(payload, info string, id *DeviceIdentity) error {
	// execute returns inner XML. Wrap it so a trailing contradictory result
	// can't be silently ignored by xml.Unmarshal.
	var root identityNode
	if err := xml.Unmarshal([]byte("<reply>"+payload+"</reply>"), &root); err != nil {
		return err
	}
	// Junos may append CLI banner metadata after the structured data.
	if n := len(root.Children); n > 1 && root.Children[n-1].XMLName.Local == "cli" {
		root.Children = root.Children[:n-1]
	}
	if len(root.Children) != 1 || strings.TrimSpace(root.Text) != "" {
		return fmt.Errorf("expected a single structured %s result", info)
	}
	result := root.Children[0]
	if result.XMLName.Local == info {
		return mergeIdentity(result, info, id)
	}
	if result.XMLName.Local != "multi-routing-engine-results" || len(result.Children) == 0 {
		return fmt.Errorf("unexpected %s result %q", info, result.XMLName.Local)
	}
	for _, item := range result.Children {
		switch item.XMLName.Local {
		case "multi-routing-engine-item", "multi-routing-engine-result":
		default:
			return fmt.Errorf("unexpected multi-RE result %q", item.XMLName.Local)
		}
		found := false
		for _, child := range item.Children {
			if child.XMLName.Local == "re-name" {
				continue
			}
			if found || child.XMLName.Local != info {
				return fmt.Errorf("unexpected routing engine output %q", child.XMLName.Local)
			}
			if err := mergeIdentity(child, info, id); err != nil {
				return err
			}
			found = true
		}
		if !found {
			return fmt.Errorf("routing engine missing %s", info)
		}
	}
	return nil
}

func mergeIdentity(record identityNode, info string, id *DeviceIdentity) error {
	modelFields := []string{"hardware-model"}
	releaseField := "os-version"
	if info == softwareInfo {
		modelFields = []string{"product-model", "product-name"}
		releaseField = "junos-version"
	}
	osName, err := record.leaf("os-name")
	if err != nil {
		return err
	}
	release, err := record.leaf(releaseField)
	if err != nil {
		return err
	}
	var detected DeviceIdentity
	for _, field := range modelFields {
		model, err := record.leaf(field)
		if err != nil {
			return err
		}
		if model != "" {
			// NFX JDM may only publish the release of its management
			// daemon. Other component/package versions are not OS releases.
			if release == "" && info == softwareInfo && strings.HasPrefix(strings.ToLower(model), "nfx") {
				release, err = record.managementRelease()
				if err != nil {
					return err
				}
			}
			family, err := identityFamily(model, osName, release)
			if err != nil {
				return err
			}
			if detected.Family != "" && detected.Family != family {
				return fmt.Errorf("conflicting product families %s and %s", detected.Family, family)
			}
			detected.Family = family
		}
	}
	if detected.Family == "" {
		return errors.New("missing device model")
	}
	switch strings.ToLower(release) {
	case "", "unknown", "n/a", "not available":
		return fmt.Errorf("missing or unknown %s", releaseField)
	}
	detected.Release = release
	if id.Family != "" && *id != detected {
		return fmt.Errorf("inconsistent device identities: %s %s and %s %s",
			id.Family, id.Release, detected.Family, detected.Release)
	}
	*id = detected
	return nil
}

func (n identityNode) leaf(name string) (string, error) {
	value := ""
	for _, child := range n.Children {
		if child.XMLName.Local == name {
			text := strings.TrimSpace(child.Text)
			if value != "" || text == "" || len(child.Children) != 0 {
				return "", fmt.Errorf("empty, repeated or non-scalar identity field %s", name)
			}
			value = text
		}
	}
	return value, nil
}

func (n identityNode) managementRelease() (string, error) {
	release := ""
	for _, child := range n.Children {
		if child.XMLName.Local != "version-information" {
			continue
		}
		component, err := child.leaf("component")
		if err != nil {
			return "", err
		}
		if component == "MGD" {
			if release != "" {
				return "", errors.New("multiple NFX management release records")
			}
			release, err = child.leaf("release")
			if err != nil || release == "" {
				return "", errors.New("missing or ambiguous NFX management release")
			}
		}
	}
	return release, nil
}

var chassisModel = regexp.MustCompile(`^(mx|srx|ex|nfx|qfx|acx|ptx)[0-9]+[a-z0-9_-]*$`)

func identityFamily(model, osName, release string) (string, error) {
	var chassis string
	evoCapable := false
	switch m := strings.ToLower(model); m {
	case "vmx", "vjunos-router":
		chassis = "mx"
	case "vsrx", "vsrx3", "vsrx 3.0", "csrx":
		chassis = "es"
	case "vjunos-switch", "vex":
		chassis = "ex"
	case "vqfx", "vqfx-10000":
		chassis = "qfx"
	case "vjunosevolved", "vjunos-evolved":
		chassis = "evo"
		evoCapable = true
	default:
		match := chassisModel.FindStringSubmatch(m)
		if match == nil {
			return "", fmt.Errorf("unrecognized device model %q", model)
		}
		chassis = match[1]
		evoCapable = true
		if chassis == "srx" {
			chassis = "es"
		}
	}

	osFamily := ""
	switch os := strings.ToLower(osName); os {
	case "", "junos", "junos os":
		// "junos" is not sufficient to identify an MX.
	case "junos-es", "junos-ex", "junos-nfx", "junos-qfx":
		osFamily = strings.TrimPrefix(os, "junos-")
	case "junos-evo", "junos os evolved", "junos-evolved":
		osFamily = "evo"
	default:
		return "", fmt.Errorf("unrecognized os-name %q", osName)
	}
	// os-name can be the platform family, not the OS variant. For
	// example SRX440 reports junos-es *and* a -EVO release.
	if osFamily != "" && osFamily != "evo" && osFamily != chassis {
		return "", fmt.Errorf("inconsistent os-name %q and model %q / release %q", osName, model, release)
	}
	evolved := strings.HasSuffix(strings.ToUpper(release), "-EVO") || osFamily == "evo" || chassis == "evo"
	if evolved {
		if !evoCapable {
			return "", fmt.Errorf("inconsistent Evolved identity for %q", model)
		}
		chassis = "evo"
	}
	if chassis == "acx" || chassis == "ptx" {
		return "", fmt.Errorf("no classic family provider for %q", model)
	}
	return chassis, nil
}
