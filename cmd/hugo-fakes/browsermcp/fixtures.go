package browsermcp

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
)

// SnapshotNode represents a single normalized accessibility-tree node returned
// by the browser-mcp doubles with stable refs and sensitive-input redaction.
type SnapshotNode struct {
	Ref         string         `json:"ref"`
	Role        string         `json:"role"`
	Name        string         `json:"name"`
	Value       string         `json:"value,omitempty"`
	Sensitive   bool           `json:"sensitive,omitempty"`
	Interactive bool           `json:"interactive,omitempty"`
	Children    []SnapshotNode `json:"children,omitempty"`
}

// PageSnapshot is the deterministic accessibility-tree snapshot payload emitted
// by Playwright, Chrome DevTools, Browserbase, and Kernel doubles.
type PageSnapshot struct {
	URL           string         `json:"url"`
	Title         string         `json:"title"`
	BackendKind   string         `json:"backend_kind"`
	Mode          string         `json:"mode"`
	ProfileID     string         `json:"profile_id,omitempty"`
	SessionID     string         `json:"session_id,omitempty"`
	ContextID     string         `json:"context_id,omitempty"`
	TabID         string         `json:"tab_id,omitempty"`
	Authenticated bool           `json:"authenticated"`
	Tainted       bool           `json:"tainted"`
	SnapshotFirst bool           `json:"snapshot_first"`
	Nodes         []SnapshotNode `json:"nodes"`
	CompactTree   string         `json:"compact_tree"`
}

// buildDeterministicPNG renders a deterministic valid 4x4 PNG fixture in memory
// using the Go standard library so zero binary blobs need to be committed.
func buildDeterministicPNG() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	bg := color.RGBA{R: 24, G: 52, B: 96, A: 255}
	accent := color.RGBA{R: 72, G: 187, B: 120, A: 255}
	for y := range 4 {
		for x := range 4 {
			if (x+y)%2 == 0 {
				img.SetRGBA(x, y, bg)
			} else {
				img.SetRGBA(x, y, accent)
			}
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// validateSafeID rejects empty IDs, path traversal segments, slashes, and
// control characters in profile/session/context/tab identifiers.
func validateSafeID(id string) error {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return fmt.Errorf("identifier must not be empty")
	}
	if len(trimmed) > maxSafeIdentifierLen {
		return fmt.Errorf("identifier exceeds maximum length of %d", maxSafeIdentifierLen)
	}
	if trimmed == "." || trimmed == ".." || strings.Contains(trimmed, "..") {
		return fmt.Errorf("identifier must not contain path traversal segments")
	}
	for _, r := range trimmed {
		if r == '/' || r == '\\' || r < 0x20 || r == 0x7f {
			return fmt.Errorf("identifier contains forbidden character")
		}
	}
	return nil
}

// normalizeRef strips surrounding brackets so both "e2" and "[e2]" resolve cleanly.
func normalizeRef(ref string) string {
	r := strings.TrimSpace(ref)
	r = strings.TrimPrefix(r, "[")
	r = strings.TrimSuffix(r, "]")
	return r
}

// buildFixtureSnapshot constructs a deterministic accessibility-tree snapshot
// matching /fake/sites/{crm,shop,login}, corporate portals, strict partner
// sites, or generic public URLs. Sensitive field values are ALWAYS masked empty.
func buildFixtureSnapshot(rawURL string, typedValues map[string]string, authenticated bool) (title string, nodes []SnapshotNode) {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		u = "https://hugo.localtest.me/fake/sites/crm"
	}
	low := strings.ToLower(u)

	switch {
	case strings.Contains(low, "/fake/sites/login") || strings.Contains(low, "/login") || strings.Contains(low, "/signin"):
		title = "Acme SSO Login"
		usernameVal := ""
		if typedValues != nil {
			usernameVal = typedValues["e2"]
		}
		nodes = []SnapshotNode{
			{
				Ref:  "e1",
				Role: "heading",
				Name: "Sign in to Acme Portal",
			},
			{
				Ref:         "e2",
				Role:        "textbox",
				Name:        "Email",
				Value:       usernameVal,
				Interactive: true,
			},
			{
				Ref:         "e3",
				Role:        "textbox",
				Name:        "Password",
				Value:       "", // Always masked on sensitive inputs.
				Sensitive:   true,
				Interactive: true,
			},
			{
				Ref:         "e4",
				Role:        "textbox",
				Name:        "One-time code",
				Value:       "", // Always masked on sensitive OTP inputs.
				Sensitive:   true,
				Interactive: true,
			},
			{
				Ref:         "e5",
				Role:        "button",
				Name:        "Sign in",
				Interactive: true,
			},
		}

	case strings.Contains(low, "/fake/sites/shop") || strings.Contains(low, "/shop"):
		title = "Acme Supply Shop"
		qtyVal := "1"
		if typedValues != nil && typedValues["e3"] != "" {
			qtyVal = typedValues["e3"]
		}
		nodes = []SnapshotNode{
			{
				Ref:  "e1",
				Role: "heading",
				Name: "Acme Hardware Checkout",
			},
			{
				Ref:  "e2",
				Role: "text",
				Name: "Sensor Kit Pro — $149.00",
			},
			{
				Ref:         "e3",
				Role:        "textbox",
				Name:        "Quantity",
				Value:       qtyVal,
				Interactive: true,
			},
			{
				Ref:         "e4",
				Role:        "button",
				Name:        "Pay $149.00",
				Interactive: true,
			},
		}

	case strings.Contains(low, "corp.acme.test"):
		title = "Acme Corp Portal — Dashboard"
		searchVal := ""
		if typedValues != nil {
			searchVal = typedValues["e2"]
		}
		nodes = []SnapshotNode{
			{
				Ref:  "e1",
				Role: "heading",
				Name: "Acme Internal Portal",
			},
			{
				Ref:         "e2",
				Role:        "textbox",
				Name:        "Search employees or tickets",
				Value:       searchVal,
				Interactive: true,
			},
			{
				Ref:         "e3",
				Role:        "button",
				Name:        "Open Q4 Budget",
				Interactive: true,
			},
			{
				Ref:         "e4",
				Role:        "link",
				Name:        "Engineering Handbook",
				Interactive: true,
			},
		}

	case strings.Contains(low, "strict-partner.test"):
		title = "Strict Partner Portal"
		statusLabel := "Verification required"
		if authenticated {
			statusLabel = "Authenticated partner session"
		}
		nodes = []SnapshotNode{
			{
				Ref:  "e1",
				Role: "heading",
				Name: "Partner Order Console",
			},
			{
				Ref:  "e2",
				Role: "status",
				Name: statusLabel,
			},
			{
				Ref:         "e3",
				Role:        "button",
				Name:        "Download Invoice CSV",
				Interactive: true,
			},
		}

	case strings.Contains(low, "banking.") || strings.Contains(low, "bank"):
		title = "First National Bank — Account Summary"
		nodes = []SnapshotNode{
			{
				Ref:  "e1",
				Role: "heading",
				Name: "Checking Account",
			},
			{
				Ref:       "e2",
				Role:      "textbox",
				Name:      "Account PIN",
				Value:     "",
				Sensitive: true,
			},
		}

	case strings.Contains(low, "mail.personal."):
		title = "Personal Inbox — Private Mail"
		nodes = []SnapshotNode{
			{
				Ref:  "e1",
				Role: "heading",
				Name: "Private Inbox",
			},
		}

	case strings.Contains(low, "/fake/sites/crm") || strings.Contains(low, "/crm"):
		title = "Acme CRM — Leads (25)"
		filterVal := ""
		if typedValues != nil {
			filterVal = typedValues["e2"]
		}
		nodes = []SnapshotNode{
			{
				Ref:  "e1",
				Role: "heading",
				Name: "CRM Leads (25 active)",
			},
			{
				Ref:         "e2",
				Role:        "textbox",
				Name:        "Filter leads",
				Value:       filterVal,
				Interactive: true,
			},
			{
				Ref:         "e3",
				Role:        "button",
				Name:        "Export CSV",
				Interactive: true,
			},
			{
				Ref:  "e4",
				Role: "table",
				Name: "Leads Table",
				Children: []SnapshotNode{
					{Ref: "e5", Role: "row", Name: "Lead 01 — Globex Manufacturing — Qualified"},
					{Ref: "e6", Role: "row", Name: "Lead 02 — Initech Labs — Proposal"},
					{Ref: "e7", Role: "row", Name: "Lead 03 — Stark Robotics — Negotiation"},
				},
			},
		}

	default:
		title = "Fixture Page — " + u
		queryVal := ""
		if typedValues != nil {
			queryVal = typedValues["e2"]
		}
		nodes = []SnapshotNode{
			{
				Ref:  "e1",
				Role: "heading",
				Name: title,
			},
			{
				Ref:         "e2",
				Role:        "textbox",
				Name:        "Search",
				Value:       queryVal,
				Interactive: true,
			},
			{
				Ref:         "e3",
				Role:        "button",
				Name:        "Submit",
				Interactive: true,
			},
			{
				Ref:         "e4",
				Role:        "link",
				Name:        "Next page",
				Interactive: true,
			},
		}
	}

	return title, nodes
}

func renderCompactTree(url, title string, nodes []SnapshotNode) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Page: %s (%s)\n", title, url)
	var walk func(items []SnapshotNode, depth int)
	walk = func(items []SnapshotNode, depth int) {
		indent := strings.Repeat("  ", depth)
		for _, n := range items {
			fmt.Fprintf(&b, "%s- [%s] %s %q", indent, n.Ref, n.Role, n.Name)
			if n.Sensitive {
				b.WriteString(" (sensitive, value masked)")
			} else if n.Value != "" {
				fmt.Fprintf(&b, " value=%q", n.Value)
			}
			b.WriteByte('\n')
			if len(n.Children) > 0 {
				walk(n.Children, depth+1)
			}
		}
	}
	walk(nodes, 0)
	return b.String()
}

func findNodeByRef(nodes []SnapshotNode, ref string) (*SnapshotNode, bool) {
	target := normalizeRef(ref)
	for i := range nodes {
		if nodes[i].Ref == target {
			return &nodes[i], true
		}
		if len(nodes[i].Children) > 0 {
			if found, ok := findNodeByRef(nodes[i].Children, target); ok {
				return found, true
			}
		}
	}
	return nil, false
}
