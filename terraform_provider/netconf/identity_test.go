package netconf

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

const (
	systemRPC   = "<get-system-information/>"
	softwareRPC = "<get-software-information/>"
	unsupported = `<rpc-error><error-type>protocol</error-type><error-tag>operation-not-supported</error-tag><error-severity>error</error-severity></rpc-error>`
)

func systemRecord(model, os, release string) string {
	return fmt.Sprintf(`<j:system-information xmlns:j="http://xml.juniper.net/junos/24.4R1/junos-system">
<j:hardware-model>%s</j:hardware-model><j:os-name>%s</j:os-name><j:os-version>%s</j:os-version>
<j:host-name>misleading-qfx-alias</j:host-name></j:system-information>`, model, os, release)
}

func softwareRecord(model, release string) string {
	return fmt.Sprintf(`<software-information><product-model>%s</product-model><junos-version>%s</junos-version></software-information>`,
		model, release)
}

func multiRE(records ...string) string {
	var b strings.Builder
	b.WriteString(`<multi-routing-engine-results>`)
	for i, r := range records {
		fmt.Fprintf(&b, `<multi-routing-engine-item><re-name>node%d</re-name>%s</multi-routing-engine-item>`, i, r)
	}
	b.WriteString(`</multi-routing-engine-results>`)
	return b.String()
}

type identitySession struct {
	replies  map[string]string
	sent     []string
	closed   bool
	breakRPC string
}

func (s *identitySession) do(ctx context.Context, op string) ([]byte, error) {
	s.sent = append(s.sent, op)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if op == s.breakRPC {
		return nil, errors.New("connection lost")
	}
	payload, ok := s.replies[op]
	if !ok {
		payload = "<ok/>"
	}
	return []byte(`<rpc-reply xmlns="urn:ietf:params:xml:ns:netconf:base:1.0">` + payload + `</rpc-reply>`), nil
}

func (s *identitySession) close(context.Context) error {
	s.closed = true
	return nil
}

func identityClient(sessions ...*identitySession) *GoNCClient {
	return &GoNCClient{dial: func(context.Context) (rpcSession, error) {
		if len(sessions) == 0 {
			return nil, errors.New("no more sessions")
		}
		s := sessions[0]
		sessions = sessions[1:]
		return s, nil
	}}
}

func identityReplies(system, software string) *identitySession {
	return &identitySession{replies: map[string]string{systemRPC: system, softwareRPC: software}}
}

func TestPublishedIdentityFields(t *testing.T) {
	b, err := os.ReadFile("testdata/device_identities.xml")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures struct {
		Samples []struct {
			Family  string `xml:"family,attr"`
			Release string `xml:"release,attr"`
			RPC     string `xml:"rpc,attr"`
			Payload string `xml:",innerxml"`
		} `xml:"sample"`
	}
	if err := xml.Unmarshal(b, &fixtures); err != nil {
		t.Fatal(err)
	}
	for _, f := range fixtures.Samples {
		t.Run(f.Family, func(t *testing.T) {
			s := identityReplies(unsupported, unsupported)
			s.replies["<"+f.RPC+"/>"] = f.Payload
			id, err := identityClient(s).DeviceIdentity(context.Background())
			if err != nil || id != (DeviceIdentity{f.Family, f.Release}) {
				t.Fatalf("got %+v, %v", id, err)
			}
		})
	}
}

func TestDeviceIdentityStructuredReplies(t *testing.T) {
	// Field layouts: Juniper/netconf-perl docker/README.md (vMX);
	// Juniper/py-junos-eznc tests/unit/facts/rpc-reply/sw_info_{srx_cluster,nfx,ex}*;
	// Juniper/yang junos-rpc-{system,version} system/software-information-block.
	// Evolved model and raw release: Juniper "show version (Junos OS Evolved)".
	srx := `<software-information><host-name>leaf</host-name><product-model>srx5800</product-model>
<product-name>srx5800</product-name><junos-version>25.4R1-S2.4</junos-version></software-information>`
	for _, tt := range []struct {
		name, system, software, family, release string
	}{
		{"vmx", systemRecord("vmx", "junos", "16.1R3.10"), unsupported, "mx", "16.1R3.10"},
		{"srx cluster", systemRecord("srx5800", "junos-es", "25.4R1-S2.4"), multiRE(srx, srx), "es", "25.4R1-S2.4"},
		{"virtual SRX", unsupported, `<software-information><product-model>vSRX</product-model><product-name>vsrx</product-name><os-name>junos-es</os-name><junos-version>24.4R1.9</junos-version></software-information>`, "es", "24.4R1.9"},
		{"ex", systemRecord("ex2200-c-12t-2g", "junos-ex", "24.2R1.3"), unsupported, "ex", "24.2R1.3"},
		{"nfx", systemRecord("nfx250_s2_10_t", "junos-nfx", "25.2R1.8"), softwareRecord("NFX250_S2_10_T", "25.2R1.8"), "nfx", "25.2R1.8"},
		{"classic QFX", systemRecord("qfx5200-32c-32q", "junos-qfx", "15.1X53-D30.5"), unsupported, "qfx", "15.1X53-D30.5"},
		{"Evolved PTX", unsupported, softwareRecord("ptx10008", "20.4R2.4-EVO"), "evo", "20.4R2.4-EVO"},
		{"Evolved QFX", systemRecord("QFX5130-48C", "Junos OS Evolved", "23.4R2-EVO"), softwareRecord("qfx5130-48c", "23.4R2-EVO"), "evo", "23.4R2-EVO"},
		{"virtual Evolved", systemRecord("vJunosEvolved", "junos-evo", "24.4R1.9-EVO"), unsupported, "evo", "24.4R1.9-EVO"},
		{"CLI banner is metadata", unsupported, softwareRecord("mx960", "25.4R1") + `<cli><banner>{master:0}</banner></cli>`, "mx", "25.4R1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := identityReplies(tt.system, tt.software)
			client := identityClient(s)
			got, err := client.DeviceIdentity(context.Background())
			if err != nil || got != (DeviceIdentity{tt.family, tt.release}) {
				t.Fatalf("got %+v, %v", got, err)
			}
			if !slices.Equal(s.sent, []string{systemRPC, softwareRPC}) {
				t.Fatalf("unexpected operations: %v", s.sent)
			}
		})
	}
}

func TestDeviceIdentityRefusesIncompleteOrInconsistentEvidence(t *testing.T) {
	sys := systemRecord("mx960", "junos", "25.4R1.1")
	sw := softwareRecord("mx960", "25.4R1.1")
	for _, tt := range []struct {
		name, system, software string
	}{
		{"unavailable", unsupported, unsupported},
		{"denied", strings.Replace(unsupported, "operation-not-supported", "access-denied", 1), sw},
		{"partial unsupported", unsupported + sys, sw},
		{"no model", `<system-information><host-name>srx300</host-name><os-name>junos-es</os-name><os-version>25.4R1</os-version></system-information>`, sw},
		{"no release", sys, `<software-information><product-model>mx960</product-model><package-information><junos-version>25.4R1.1</junos-version></package-information></software-information>`},
		{"unknown release", unsupported, softwareRecord("mx960", "UNKNOWN")},
		{"not structured", `<output>Model: mx960 Junos: 25.4R1.1</output>`, sw},
		{"unknown model", systemRecord("not-an-mx960", "junos", "25.4R1.1"), sw},
		{"ambiguous model", systemRecord("Virtual Chassis", "junos", "25.4R1.1"), sw},
		{"unknown OS", systemRecord("mx960", "other", "25.4R1.1"), sw},
		{"OS contradicts model", systemRecord("ex4300", "junos-es", "25.4R1.1"), sw},
		{"classic PTX", unsupported, softwareRecord("ptx10008", "25.4R1.1")},
		{"virtual classic is not Evolved", unsupported, softwareRecord("vMX", "25.4R1.1-EVO")},
		{"EVO conflicts with platform family", systemRecord("qfx5130-48c", "junos-ex", "25.4R1.1-EVO"), unsupported},
		{"cross RPC family", sys, softwareRecord("srx300", "25.4R1.1")},
		{"cross RPC release", sys, softwareRecord("mx960", "25.4R1.2")},
		{"different product fields", sys, strings.Replace(sw, "</product-model>", "</product-model><product-name>ex4300</product-name>", 1)},
		{"mixed RE software", sys, multiRE(sw, softwareRecord("mx960", "25.4R1.1-S1"))},
		{"missing routing engine reply", sys, multiRE(sw, "")},
		{"trailing record", sys, sw + sw},
		{"duplicate field", sys, strings.Replace(sw, "</junos-version>", "</junos-version><junos-version>25.4R1.1</junos-version>", 1)},
		{"NFX release is not a package version", unsupported, `<software-information><product-model>nfx250_s2_10_t</product-model><version-information><component>kernel</component><release>25.2R1</release></version-information></software-information>`},
		{"malformed XML", sys, `<software-information><junos-version></software-information>`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := identityReplies(tt.system, tt.software)
			client := identityClient(s)
			id, err := client.DeviceIdentity(context.Background())
			if err == nil || id != (DeviceIdentity{}) || !s.closed {
				t.Fatalf("got %+v, %v, closed=%v", id, err, s.closed)
			}
			if err := client.SendCommit(); !errors.Is(err, errIdentityGuard) {
				t.Fatalf("unidentified client allowed commit: %v", err)
			}
			for _, op := range s.sent {
				if op != systemRPC && op != softwareRPC {
					t.Fatalf("sent %s", op)
				}
			}
		})
	}
}

func TestDeviceIdentityReconnectGuard(t *testing.T) {
	makeSession := func(release string) *identitySession {
		return identityReplies(systemRecord("srx300", "junos-es", release), softwareRecord("srx300", release))
	}
	old, changed, restored := makeSession("25.2R1.1"), makeSession("25.2R1.2"), makeSession("25.2R1.1")
	client := identityClient(old, changed, restored)
	if _, err := client.DeviceIdentity(context.Background()); err != nil {
		t.Fatal(err)
	}
	old.breakRPC = getConfigXMLStr
	if _, err := client.readRawConfig(); err == nil || !old.closed {
		t.Fatal("expected transport error")
	}
	if err := client.SendUpdate("", "<configuration/>", true); !errors.Is(err, errIdentityGuard) || !changed.closed {
		t.Fatalf("expected reconnect refusal: %v", err)
	}
	if !slices.Equal(changed.sent, []string{systemRPC, softwareRPC}) || len(restored.sent) != 0 {
		t.Fatalf("write or cleanup after guard refusal: %v, %v", changed.sent, restored.sent)
	}
	if err := client.SendCommit(); err != nil || !slices.Equal(restored.sent, []string{systemRPC, softwareRPC, commitStr}) {
		t.Fatalf("correct replacement not checked before commit: %v, %v", err, restored.sent)
	}
	restored.replies[systemRPC] = systemRecord("srx300", "junos-es", "25.2R1.2")
	if _, err := client.DeviceIdentity(context.Background()); err == nil || !restored.closed {
		t.Fatal("explicit recheck on an open session used a cached identity")
	}
}

func TestDeviceIdentityCancellation(t *testing.T) {
	s := identityReplies("", "")
	client := identityClient(s)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.DeviceIdentity(ctx); !errors.Is(err, context.Canceled) || len(s.sent) != 0 {
		t.Fatalf("canceled probe: %v, sent %v", err, s.sent)
	}
}
