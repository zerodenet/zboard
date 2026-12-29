// Package plugins owns extension lifecycle, never core business state transitions.
package plugins

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"runtime"
	"slices"

	"github.com/zerodenet/zboard/backend/internal/navigation"
	"strings"

	"github.com/Masterminds/semver/v3"
)

const MaxPackageBytes int64 = 32 << 20
const MaxConfigBytes = 64 << 10
const MaxConfigSchemaBytes = 32 << 10

var idPattern = regexp.MustCompile(`^[a-z0-9]+(?:[._-][a-z0-9]+)+$`)
var digestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
var pagePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
var providerKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)
var publicRoutePattern = regexp.MustCompile(`^/\.well-known/[a-z0-9][a-z0-9._-]*(?:/[a-z0-9][a-z0-9._-]*){1,5}$`)

type Requirements struct {
	ZBoard      string   `json:"zboard"`
	Recommended string   `json:"recommended_zboard_version"`
	Tested      []string `json:"tested_zboard_versions"`
	Protocol    int      `json:"plugin_protocol"`
	Bridge      int      `json:"ui_bridge"`
}
type Page struct {
	Menu    *navigation.Placement `json:"menu,omitempty"`
	ID      string                `json:"id"`
	Surface string                `json:"surface"`
	Title   string                `json:"title"`
	Purpose string                `json:"purpose,omitempty"`
}
type Slot struct {
	ID         string `json:"id"`
	Surface    string `json:"surface"`
	Slot       string `json:"slot"`
	Title      string `json:"title"`
	Entrypoint string `json:"entrypoint"`
}
type DNSProviderDefinition struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}
type HTTPRoute struct {
	ID     string `json:"id"`
	Method string `json:"method"`
	Path   string `json:"path"`
}

var slotSurfaces = map[string]string{
	"auth.login.methods":            "public",
	"account.security.identities":   "account",
	"admin.user.identities":         "admin",
	"account.checkout.payment":      "account",
	"account.orders.payment":        "account",
	"account.overview.cards":        "account",
	"account.subscriptions.actions": "account",
	"admin.user.actions":            "admin",
}

var identitySlots = map[string]bool{
	"auth.login.methods": true, "account.security.identities": true, "admin.user.identities": true,
}

type Components struct {
	UI     map[string]string `json:"ui,omitempty"`
	Server *struct {
		Executables map[string]string `json:"executables"`
	} `json:"server,omitempty"`
}
type Manifest struct {
	Data          *DataManifest   `json:"data,omitempty"`
	ConfigSchema  json.RawMessage `json:"config_schema,omitempty"`
	SchemaVersion int             `json:"schema_version"`
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	Description   string          `json:"description,omitempty"`
	Version       string          `json:"version"`
	Requires      Requirements    `json:"requires"`
	Capabilities  []string        `json:"capabilities"`
	Surfaces      []string        `json:"surfaces"`
	Components    Components      `json:"components"`
	Contributions struct {
		Pages                []Page                  `json:"pages"`
		Slots                []Slot                  `json:"slots,omitempty"`
		Tasks                []TaskDefinition        `json:"tasks,omitempty"`
		DNSProviders         []DNSProviderDefinition `json:"dns_providers,omitempty"`
		CertificateProviders []DNSProviderDefinition `json:"certificate_providers,omitempty"`
		HTTPRoutes           []HTTPRoute             `json:"http_routes,omitempty"`
	} `json:"contributions"`
	Files map[string]string `json:"files"`
}
type Compatibility struct {
	Compatible bool   `json:"compatible"`
	Tested     bool   `json:"tested"`
	Reason     string `json:"reason"`
	Warning    string `json:"warning,omitempty"`
}

func DecodeStrict(data []byte, out any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return errors.New("invalid JSON or unsupported fields")
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errors.New("trailing JSON is not allowed")
	}
	return nil
}
func SafePath(p string) bool {
	return p != "" && len(p) < 512 && strings.Count(p, "/") < 8 && p == path.Clean(p) && !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, ".") && !strings.ContainsAny(p, "\\:\x00") && !strings.Contains(p, "../")
}
func (m Manifest) Validate() error {
	if m.SchemaVersion != 1 || !idPattern.MatchString(m.ID) || len(m.ID) > 160 || strings.TrimSpace(m.Name) == "" || len(m.Name) > 160 || len(m.Description) > 2000 {
		return errors.New("invalid plugin identity or schema")
	}
	if _, err := semver.StrictNewVersion(m.Version); err != nil || len(m.Version) > 64 {
		return errors.New("invalid plugin version")
	}
	if m.Requires.ZBoard != "" {
		if _, err := semver.NewConstraint(m.Requires.ZBoard); err != nil {
			return errors.New("invalid advisory host version range")
		}
	}
	if len(m.Capabilities) == 0 || len(m.Capabilities) > 32 {
		return errors.New("declare supported capabilities")
	}
	seen := map[string]bool{}
	for _, c := range m.Capabilities {
		if seen[c] || !supportedCapability(c) {
			return fmt.Errorf("unsupported or duplicate capability: %s", c)
		}
		seen[c] = true
	}

	if seen[MeteringReadCapability] {
		accountPage := false
		for _, page := range m.Contributions.Pages {
			if page.Surface == "account" && (page.Purpose == "" || page.Purpose == "business") {
				accountPage = true
			}
		}
		if !seen[PageCapability] || !accountPage {
			return errors.New("metering read capability requires an account business page")
		}
	}
	if seen[CommerceOrdersReadCapability] {
		accountPage := false
		for _, page := range m.Contributions.Pages {
			if page.Surface == "account" && (page.Purpose == "" || page.Purpose == "business") {
				accountPage = true
			}
		}
		if !seen[PageCapability] || (!accountPage && !hasPaymentContribution(m)) {
			return errors.New("commerce order read capability requires an account business page or payment contribution")
		}
	}
	if seen[CommercePaymentsWriteCapability] && (m.Components.Server == nil || !seen[CommerceOrdersReadCapability] || !hasPaymentContribution(m)) {
		return errors.New("payment facts require a native runtime, order read grant and payment contribution")
	}
	if seen[CommerceQuoteProviderCapability] && m.Components.Server == nil {
		return errors.New("commerce quote provider requires a native runtime")
	}
	if seen[CommerceDiscountRedemptionCapability] && (m.Components.Server == nil || !seen[CommerceQuoteProviderCapability]) {
		return errors.New("commerce discount redemption requires an admitted native quote provider")
	}
	if len(m.Surfaces) > 3 || len(m.Contributions.Pages) > 24 || len(m.Contributions.Slots) > 24 || len(m.Contributions.HTTPRoutes) > 8 || len(m.Files) == 0 || len(m.Files) > 512 {
		return errors.New("plugin contribution limits exceeded")
	}
	surfaces := map[string]bool{}
	for _, s := range m.Surfaces {
		if surfaces[s] || !slices.Contains([]string{"public", "account", "admin"}, s) {
			return errors.New("invalid surface")
		}
		surfaces[s] = true
	}
	for s, p := range m.Components.UI {
		if !surfaces[s] || !strings.HasPrefix(p, "ui/") || !SafePath(p) || !digestPattern.MatchString(m.Files[p]) {
			return errors.New("invalid UI entrypoint")
		}
	}
	if len(m.Components.UI) > 0 && !seen["zboard.ui.page.v1"] {
		return errors.New("UI capability required")
	}
	pages := map[string]bool{}
	for _, p := range m.Contributions.Pages {
		key := p.Surface + ":" + p.ID
		if pages[key] || !pagePattern.MatchString(p.ID) || !surfaces[p.Surface] || m.Components.UI[p.Surface] == "" || p.Title == "" || len(p.Title) > 160 {
			return errors.New("invalid page contribution")
		}
		if p.Purpose != "" && p.Purpose != "business" && p.Purpose != "configuration" {
			return errors.New("invalid page purpose")
		}
		if p.Purpose == "configuration" && (p.Surface != "admin" || !(seen[ConfigCapability] || seen[ConfigReadCapability] || seen[ConfigWriteCapability])) {
			return errors.New("configuration pages require admin config capability")
		}
		if p.Menu != nil && (!p.Menu.Valid() || p.Purpose == "configuration") {
			return errors.New("invalid page menu placement")
		}
		pages[key] = true
	}
	slots := map[string]bool{}
	for _, contribution := range m.Contributions.Slots {
		key := contribution.Surface + ":" + contribution.Slot + ":" + contribution.ID
		requiredSurface, known := slotSurfaces[contribution.Slot]
		if slots[key] || !pagePattern.MatchString(contribution.ID) || !known || contribution.Surface != requiredSurface || !surfaces[contribution.Surface] || contribution.Title == "" || len(contribution.Title) > 160 || !strings.HasPrefix(contribution.Entrypoint, "ui/") || !SafePath(contribution.Entrypoint) || !digestPattern.MatchString(m.Files[contribution.Entrypoint]) {
			return errors.New("invalid slot contribution")
		}
		if !seen[PageCapability] || (!seen[UISlotCapability] && !(identitySlots[contribution.Slot] && seen[IdentityCapability])) {
			return errors.New("slots require UI and slot capabilities")
		}
		if identitySlots[contribution.Slot] && !seen[IdentityCapability] {
			return errors.New("identity slots require identity provider capability")
		}
		slots[key] = true
	}
	routes := map[string]bool{}
	for _, contribution := range m.Contributions.HTTPRoutes {
		method := strings.ToUpper(contribution.Method)
		key := method + ":" + contribution.Path
		if routes[key] || !pagePattern.MatchString(contribution.ID) ||
			(method != "GET" && method != "POST") || contribution.Method != method ||
			!publicRoutePattern.MatchString(contribution.Path) {
			return errors.New("invalid public HTTP route contribution")
		}
		routes[key] = true
	}
	if len(m.Contributions.HTTPRoutes) > 0 && (!seen[HTTPRouteCapability] || m.Components.Server == nil) {
		return errors.New("public HTTP routes require route capability and server runtime")
	}
	if seen[IdentityCapability] && (m.Components.Server == nil || !(seen[ConfigCapability] || seen[ConfigWriteCapability])) {
		return errors.New("identity provider requires a configurable server")
	}
	if seen[DNSProviderCapability] {
		if m.Components.Server == nil || !(seen[ConfigCapability] || seen[ConfigWriteCapability]) || len(m.Contributions.DNSProviders) == 0 || len(m.Contributions.DNSProviders) > 8 {
			return errors.New("DNS provider capability requires a configurable server and provider declarations")
		}
		providers := map[string]bool{}
		for _, provider := range m.Contributions.DNSProviders {
			if !providerKeyPattern.MatchString(provider.Key) || provider.Key == "cloudflare" || provider.Key == "letsencrypt" || strings.TrimSpace(provider.Name) == "" || len(provider.Name) > 100 || providers[provider.Key] {
				return errors.New("invalid or duplicate DNS provider declaration")
			}
			providers[provider.Key] = true
		}
	} else if len(m.Contributions.DNSProviders) > 0 {
		return errors.New("DNS provider declarations require the DNS provider capability")
	}
	if seen[CertificateProviderCapability] {
		if m.Components.Server == nil || !(seen[ConfigCapability] || seen[ConfigWriteCapability]) || len(m.Contributions.CertificateProviders) == 0 || len(m.Contributions.CertificateProviders) > 8 {
			return errors.New("certificate provider capability requires a configurable server and provider declarations")
		}
		providers := map[string]bool{}
		for _, provider := range m.Contributions.CertificateProviders {
			if !providerKeyPattern.MatchString(provider.Key) || provider.Key == "cloudflare" || provider.Key == "letsencrypt" || strings.TrimSpace(provider.Name) == "" || len(provider.Name) > 100 || providers[provider.Key] {
				return errors.New("invalid or duplicate certificate provider declaration")
			}
			providers[provider.Key] = true
		}
	} else if len(m.Contributions.CertificateProviders) > 0 {
		return errors.New("certificate provider declarations require the certificate provider capability")
	}
	dnsProviderNames := make(map[string]string, len(m.Contributions.DNSProviders))
	for _, provider := range m.Contributions.DNSProviders {
		dnsProviderNames[provider.Key] = provider.Name
	}
	for _, provider := range m.Contributions.CertificateProviders {
		if dnsName, shared := dnsProviderNames[provider.Key]; shared && dnsName != provider.Name {
			return errors.New("shared DNS and certificate provider declarations must use the same name")
		}
	}
	if m.Components.Server != nil {
		if !(seen[ConfigCapability] || seen[ConfigReadCapability] || seen[ConfigWriteCapability]) || len(m.Components.Server.Executables) == 0 || len(m.Components.Server.Executables) > 12 {
			return errors.New("server requires config capability and runtime")
		}
		for platform, p := range m.Components.Server.Executables {
			if !pagePattern.MatchString(platform) || !strings.HasPrefix(p, "runtimes/") || !SafePath(p) || !digestPattern.MatchString(m.Files[p]) {
				return errors.New("invalid runtime declaration")
			}
		}
	}
	if len(m.Components.UI) == 0 && m.Components.Server == nil {
		return errors.New("plugin has no component")
	}
	for p, h := range m.Files {
		if !SafePath(p) || !digestPattern.MatchString(h) || p == "manifest.json" || p == "signature.json" || p == "package.zbplugin" {
			return errors.New("invalid file declaration")
		}
	}
	if err := m.validateConfigSchema(seen); err != nil {
		return err
	}
	if err := m.validateTasks(); err != nil {
		return err
	}
	return m.validateData()
}

func (m Manifest) validateConfigSchema(capabilities map[string]bool) error {
	raw := bytes.TrimSpace(m.ConfigSchema)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	if !(capabilities[ConfigCapability] || capabilities[ConfigReadCapability] || capabilities[ConfigWriteCapability]) {
		return errors.New("config_schema requires config capability")
	}
	if len(raw) > MaxConfigSchemaBytes {
		return errors.New("config_schema exceeds 32 KiB limit")
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return errors.New("config_schema must be a JSON object")
	}
	if typ, _ := root["type"].(string); typ != "object" {
		return errors.New("config_schema root type must be object")
	}
	props, ok := root["properties"].(map[string]any)
	if !ok || len(props) > 64 {
		return errors.New("config_schema must declare an object properties map with at most 64 fields")
	}
	for name, entry := range props {
		if strings.TrimSpace(name) == "" || len(name) > 128 {
			return errors.New("config_schema contains invalid property name")
		}
		prop, ok := entry.(map[string]any)
		if !ok {
			return fmt.Errorf("config_schema property %q must be an object", name)
		}
		propType, _ := prop["type"].(string)
		switch propType {
		case "string", "number", "integer", "boolean":
		default:
			return fmt.Errorf("config_schema property %q has unsupported type %q", name, propType)
		}
	}
	if reqRaw, hasReq := root["required"]; hasReq {
		reqList, ok := reqRaw.([]any)
		if !ok {
			return errors.New("config_schema required must be an array of property names")
		}
		for _, item := range reqList {
			field, ok := item.(string)
			if !ok {
				return errors.New("config_schema required entries must be strings")
			}
			if _, exists := props[field]; !exists {
				return fmt.Errorf("config_schema required field %q is not declared in properties", field)
			}
		}
	}
	return nil
}
func (m Manifest) Compatibility(host string) Compatibility {
	if m.Requires.Protocol != 1 || m.Requires.Bridge != 1 {
		return Compatibility{Reason: "unsupported protocol version"}
	}
	if m.Components.Server != nil && m.Components.Server.Executables[runtime.GOOS+"-"+runtime.GOARCH] == "" {
		return Compatibility{Reason: "no runtime for this platform"}
	}
	// Product release numbers describe publisher test coverage, not the host API.
	// Admission is enforced by protocol, capabilities, platform and lifecycle.
	result := Compatibility{Compatible: true}
	v, err := semver.NewVersion(strings.TrimPrefix(host, "v"))
	if err != nil {
		result.Warning = "宿主发行版本无法识别，不影响插件接口准入。"
		return result
	}
	for _, tested := range m.Requires.Tested {
		if t, err := semver.NewVersion(tested); err == nil && t.String() == v.String() {
			result.Tested = true
			break
		}
	}
	if m.Requires.ZBoard != "" {
		c, err := semver.NewConstraint(m.Requires.ZBoard)
		if err == nil && v.Prerelease() != "" && !c.Check(v) && c.Check(marketplaceHostReleaseLine(v)) {
			if !result.Tested {
				result.Warning = "当前宿主为预发布版，所属版本符合插件要求，发布者未列出此构建的测试结果。"
			}
		} else if err != nil || !c.Check(v) {
			result.Warning = "当前发行版本不在发布者声明范围内；该声明仅供参考，不阻止安装或启用。"
		}
	}
	return result
}

func supportedCapability(c string) bool {
	return slices.Contains([]string{
		PageCapability, ConfigCapability, ConfigReadCapability, ConfigWriteCapability,
		IdentityCapability, StorageCapability, StorageReadCapability, StorageWriteCapability,
		HTTPRouteCapability, AccountAssertionCapability, SubscriptionProjectionCapability, MessageProjectionCapability,
		TaskCapability, MeteringReadCapability, CommerceOrdersReadCapability, CommercePaymentsWriteCapability, CommerceQuoteProviderCapability, CommerceDiscountRedemptionCapability, DNSProviderCapability, CertificateProviderCapability,
		AccountSelfReadCapability, AccountAdminReadCapability, SubscriptionReadCapability, SubscriptionConfigReadCapability, SubscriptionAdminReadCapability,
		SubscriptionQuotaWriteCapability, SubscriptionTermWriteCapability, SubscriptionStatusWriteCapability,
		MessageReadCapability, MessageAckCapability, UISlotCapability,
		HostDiscoveryCapability,
	}, c)
}
