// Package actions implements HUGO's policy-gated, audit-first browser action
// tools (`browser_navigate`, `browser_click`, `browser_type`, `browser_select`,
// `browser_press`, `browser_wait`, plus router-selected `Upload` and `Download`
// dispatch) with accessibility-ref validation, PageInfo policy classification,
// CR-007 multi-backend Browser MCP routing metadata, and daemon-side
// `{secret: name}` resolution (docs/spec/DESIGN.md §10.1, §10.4, §15;
// docs/spec/DOMAIN-FLOWS.md F2, F6, F15; ticket BRW-ACTIONS + CR-007).
package actions

import (
	"net/url"
	"slices"
	"strings"

	"github.com/hugo-ai/hugo/internal/browser/snapshot"
	"github.com/hugo-ai/hugo/internal/policy/kinds"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const maxPageInfoFieldNames = 16

// PageInfo captures the sanitized, non-secret browser page context extracted
// for a proposed browser action and handed to policy classification
// (`internal/policy/kinds`) and `PolicyRequest.Metadata` (docs/spec/DESIGN.md §15).
//
// Query strings, fragments, userinfo, and field values are NEVER retained in
// PageInfo so tokens or typed secrets never influence classification or leak
// into policy/audit metadata.
type PageInfo struct {
	// URL is the sanitized page URL (scheme + host + path, without userinfo,
	// query parameters, or fragment).
	URL string `json:"url,omitempty"`
	// URLPath is the clean URL path component (without query or fragment).
	URLPath string `json:"url_path,omitempty"`
	// Site is the lowercase hostname (without port) extracted from URL.
	Site string `json:"site,omitempty"`
	// ButtonLabel is the accessible label of the button, link, or control being activated.
	ButtonLabel string `json:"button_label,omitempty"`
	// FieldNames lists accessible labels or names of targeted or form fields (never values).
	FieldNames []string `json:"field_names,omitempty"`
	// FieldType describes the target input type when known (for example "password").
	FieldType string `json:"field_type,omitempty"`
	// Sensitive reports whether the targeted control is a sensitive input field.
	Sensitive bool `json:"sensitive,omitempty"`
	// Role is the ARIA role of the targeted element when resolved from a snapshot ref.
	Role string `json:"role,omitempty"`
}

// SanitizePageURL strips userinfo, query parameters, and fragments from rawURL
// and returns (cleanURL, urlPath, lowercaseSite).
func SanitizePageURL(rawURL string) (cleanURL, urlPath, site string) {
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return "", "", ""
	}
	if idx := strings.IndexAny(raw, "?#"); idx >= 0 {
		raw = raw[:idx]
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", ""
	}

	u, err := url.Parse(raw)
	if err == nil && u.Scheme != "" && u.Host != "" {
		u.User = nil
		u.RawQuery = ""
		u.ForceQuery = false
		u.Fragment = ""
		u.RawFragment = ""
		p := u.Path
		if p == "" {
			p = "/"
		}
		return u.String(), p, strings.ToLower(strings.TrimSpace(u.Hostname()))
	}

	// Relative path or malformed URL fallback: keep only the path component.
	if schemeIdx := strings.Index(raw, "://"); schemeIdx >= 0 {
		rest := raw[schemeIdx+3:]
		if slashIdx := strings.IndexByte(rest, '/'); slashIdx >= 0 {
			return rest[slashIdx:], rest[slashIdx:], ""
		}
		return "", "/", ""
	}
	if strings.HasPrefix(raw, "/") {
		return raw, raw, ""
	}
	return raw, raw, ""
}

// BuildPageInfo constructs a sanitized PageInfo for an action from the current
// or target page URL, an optional resolved snapshot RefTarget, optional form
// field names captured from the active snapshot, and optional caller overrides.
//
// When fieldTargeted is true (for example browser_type or browser_select),
// FieldNames includes only the targeted field's name and explicit overrides so
// unrelated password fields elsewhere on the page do not falsely mark a
// non-sensitive textbox as a password input.
func BuildPageInfo(
	rawURL string,
	target *snapshot.RefTarget,
	buttonOverride string,
	pageFieldNames []string,
	fieldTargeted bool,
	extraFieldNames ...string,
) PageInfo {
	cleanURL, urlPath, site := SanitizePageURL(rawURL)
	info := PageInfo{
		URL:     cleanURL,
		URLPath: urlPath,
		Site:    site,
	}

	seenFields := make(map[string]struct{})
	addField := func(name string) {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" || len(info.FieldNames) >= maxPageInfoFieldNames {
			return
		}
		key := strings.ToLower(trimmed)
		if _, dup := seenFields[key]; dup {
			return
		}
		seenFields[key] = struct{}{}
		info.FieldNames = append(info.FieldNames, trimmed)
	}

	if target != nil {
		info.Role = strings.ToLower(strings.TrimSpace(target.Role))
		info.Sensitive = target.Sensitive
		targetName := strings.TrimSpace(target.Name)
		if fieldTargeted {
			addField(targetName)
		} else if isFieldRole(info.Role) {
			addField(targetName)
		} else if targetName != "" {
			info.ButtonLabel = targetName
		}
		if target.Sensitive {
			info.FieldType = "password"
		}
	}

	if trimmedBtn := strings.TrimSpace(buttonOverride); trimmedBtn != "" {
		info.ButtonLabel = trimmedBtn
	}

	for _, extra := range extraFieldNames {
		addField(extra)
	}

	// Only attach page-level field names when neither a button label nor a
	// targeted field was identified (e.g. generic form submission without an
	// explicit button label), so clicking an unrelated button like "Export CSV"
	// on a page that also renders a password field does not falsely classify the
	// export button as credential_change.
	if !fieldTargeted && info.ButtonLabel == "" && len(info.FieldNames) == 0 {
		for _, fn := range pageFieldNames {
			addField(fn)
		}
	}

	// Re-check sensitivity against resolved field names when typing/selecting so
	// fields labeled Password/OTP/Card/Token are always flagged even if a remote
	// MCP adapter omitted the sensitive boolean.
	if fieldTargeted && !info.Sensitive {
		for _, fn := range info.FieldNames {
			if snapshot.IsSensitiveField(snapshot.FieldSignals{
				Role:  info.Role,
				Name:  fn,
				Label: fn,
			}) {
				info.Sensitive = true
				info.FieldType = "password"
				break
			}
		}
	}

	return info
}

// ToKindsPageInfo converts PageInfo to internal/policy/kinds.PageInfo so
// kinds.Classify inspects only button label, field names, and clean URL path.
func (p PageInfo) ToKindsPageInfo() *kinds.PageInfo {
	urlForKinds := p.URL
	if urlForKinds == "" {
		urlForKinds = p.URLPath
	}
	if urlForKinds == "" && p.ButtonLabel == "" && len(p.FieldNames) == 0 {
		return nil
	}
	return &kinds.PageInfo{
		URL:         urlForKinds,
		ButtonLabel: p.ButtonLabel,
		FieldNames:  slices.Clone(p.FieldNames),
	}
}

// Classify classifies call using PageInfo through internal/policy/kinds.
func (p PageInfo) Classify(call ports.ToolCall, ann *ports.ToolAnnotations) ports.ActionKind {
	return kinds.Classify(kinds.FromToolCall(call, ann), p.ToKindsPageInfo())
}

// Metadata returns non-secret PolicyRequest.Metadata entries representing this
// PageInfo (matching internal/policy/engine's pageInfoFromRequest and
// isTypingIntoSecretField keys).
func (p PageInfo) Metadata() map[string]string {
	meta := make(map[string]string, 8)
	if p.URL != "" {
		meta["page_url"] = p.URL
		meta["url"] = p.URL
	}
	if p.URLPath != "" {
		meta["url_path"] = p.URLPath
	}
	if p.Site != "" {
		meta["site"] = p.Site
	}
	if p.ButtonLabel != "" {
		meta["button_label"] = p.ButtonLabel
	}
	if len(p.FieldNames) > 0 {
		meta["field_names"] = strings.Join(p.FieldNames, ",")
		meta["field_name"] = p.FieldNames[0]
	}
	if p.FieldType != "" {
		meta["field_type"] = p.FieldType
		meta["input_type"] = p.FieldType
	}
	if p.Role != "" {
		meta["element_role"] = p.Role
	}
	return meta
}

// ExtractSnapshotFieldNames collects bounded, deduplicated, non-secret input
// field labels from a snapshot node tree (never field values).
func ExtractSnapshotFieldNames(nodes []snapshot.Node) []string {
	if len(nodes) == 0 {
		return nil
	}
	seen := make(map[string]struct{})
	out := make([]string, 0, 8)
	var walk func(ns []snapshot.Node)
	walk = func(ns []snapshot.Node) {
		for _, n := range ns {
			if len(out) >= maxPageInfoFieldNames {
				return
			}
			role := strings.ToLower(strings.TrimSpace(n.Role))
			if isFieldRole(role) {
				label := strings.TrimSpace(n.Name)
				if label != "" {
					key := strings.ToLower(label)
					if _, dup := seen[key]; !dup {
						seen[key] = struct{}{}
						out = append(out, label)
					}
				}
			}
			if len(n.Children) > 0 {
				walk(n.Children)
			}
		}
	}
	walk(nodes)
	return out
}

// ExtractNativeRefMap builds a map of live backend native refs to canonical
// HUGO snapshot refs (`e1`, `e2`, ...) for a snapshot tree.
func ExtractNativeRefMap(nodes []snapshot.Node) map[string]string {
	if len(nodes) == 0 {
		return nil
	}
	out := make(map[string]string)
	var walk func(ns []snapshot.Node)
	walk = func(ns []snapshot.Node) {
		for _, n := range ns {
			if n.Ref != "" && strings.TrimSpace(n.NativeRef) != "" {
				native := strings.TrimSpace(n.NativeRef)
				if _, exists := out[native]; !exists {
					out[native] = snapshot.NormalizeRef(n.Ref)
				}
			}
			if len(n.Children) > 0 {
				walk(n.Children)
			}
		}
	}
	walk(nodes)
	if len(out) == 0 {
		return nil
	}
	return out
}

func isFieldRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "textbox", "searchbox", "combobox", "listbox", "spinbutton", "slider",
		"checkbox", "radio", "switch", "input", "textarea", "select", "password":
		return true
	default:
		return false
	}
}
