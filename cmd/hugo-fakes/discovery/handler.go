// Package discovery implements deterministic, zero-network offline test doubles
// for HuGo's multi-protocol digital/MCP discovery engine mounted at
// /fake/discovery/ (docs/spec/INTEGRATIONS.md, docs/spec/FIXTURES.md, ticket CAP-MCP-DISCOVERY).
//
// Served endpoints:
//   - GET  /fake/discovery/directory.json[?mode=valid|tampered|expired|wrong_key]
//   - GET  /fake/discovery/directory-pubkey
//   - GET  /fake/discovery/dns?type=TXT&name=<fqdn>
//   - GET  /fake/discovery/dns?type=SRV&service=<svc>&proto=<proto>&name=<domain>
//   - GET|HEAD /fake/discovery/wellknown/{domain}[/.well-known/...]
package discovery

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	mcpdiscovery "github.com/hugo-ai/hugo/internal/mcp/discovery"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// DirectoryPubKeyFixture holds the public verification key metadata for the
// offline signed Cloud Known Connector Directory fixture.
type DirectoryPubKeyFixture struct {
	KeyID        string `json:"key_id"`
	Algorithm    string `json:"algorithm"`
	PublicKeyHex string `json:"public_key_hex"`
	Description  string `json:"description,omitempty"`
}

// DNSTXTEntry represents one deterministic TXT zone entry in fixtures/data/discovery/dns.json.
type DNSTXTEntry struct {
	DNSSECValid *bool    `json:"dnssec_valid,omitempty"`
	Records     []string `json:"records"`
}

// DNSSRVEntry represents one deterministic SRV zone entry in fixtures/data/discovery/dns.json.
type DNSSRVEntry struct {
	CNAME       string               `json:"cname"`
	DNSSECValid *bool                `json:"dnssec_valid,omitempty"`
	Addrs       []*prodcap.SRVRecord `json:"addrs"`
}

// DNSFixture represents fixtures/data/discovery/dns.json.
type DNSFixture struct {
	TXT map[string]DNSTXTEntry `json:"txt"`
	SRV map[string]DNSSRVEntry `json:"srv"`
}

// WellKnownPathFixture describes one served .well-known path response.
type WellKnownPathFixture struct {
	Status        int            `json:"status,omitempty"`
	RedirectTo    string         `json:"redirect_to,omitempty"`
	OversizeBytes int            `json:"oversize_bytes,omitempty"`
	Links         []string       `json:"links,omitempty"`
	Body          map[string]any `json:"body,omitempty"`
}

// WellKnownDomainFixture describes all .well-known paths and root Link headers for one domain.
type WellKnownDomainFixture struct {
	RootLinks []string                        `json:"root_links,omitempty"`
	Paths     map[string]WellKnownPathFixture `json:"paths,omitempty"`
}

// WellKnownFixture represents fixtures/data/discovery/wellknown.json.
type WellKnownFixture struct {
	Domains map[string]WellKnownDomainFixture `json:"domains"`
}

// Handler serves deterministic offline discovery doubles under /fake/discovery/.
type Handler struct {
	dirValid     []byte
	dirTampered  []byte
	dirExpired   []byte
	dirWrongKey  []byte
	pubKeyRaw    []byte
	pubKeyInfo   DirectoryPubKeyFixture
	trustedKeys  map[string]ed25519.PublicKey
	dnsFixture   DNSFixture
	wellKnown    WellKnownFixture
	fakeResolver *FakeDNSResolver
}

// NewHandlerFromDir loads all discovery fixtures from dir/discovery or dir directly.
func NewHandlerFromDir(dir string) (*Handler, error) {
	resolved, err := resolveDiscoveryFixturesDir(dir)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(resolved)
	if err != nil {
		return nil, fmt.Errorf("fake discovery: open fixtures dir %q: %w", resolved, err)
	}
	defer root.Close()
	return NewHandlerFromFS(root.FS())
}

// NewHandlerFromFS loads all discovery fixtures from fsys.
func NewHandlerFromFS(fsys fs.FS) (*Handler, error) {
	readReq := func(name string) ([]byte, error) {
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("fake discovery: read %s: %w", name, err)
		}
		return b, nil
	}

	dirValid, err := readReq("directory.json")
	if err != nil {
		return nil, err
	}
	dirTampered, err := readReq("directory-tampered.json")
	if err != nil {
		return nil, err
	}
	dirExpired, err := readReq("directory-expired.json")
	if err != nil {
		return nil, err
	}
	dirWrongKey, err := readReq("directory-wrong-key.json")
	if err != nil {
		return nil, err
	}
	pubKeyRaw, err := readReq("directory-pubkey.json")
	if err != nil {
		return nil, err
	}
	dnsRaw, err := readReq("dns.json")
	if err != nil {
		return nil, err
	}
	wkRaw, err := readReq("wellknown.json")
	if err != nil {
		return nil, err
	}

	var pubInfo DirectoryPubKeyFixture
	if err := json.Unmarshal(pubKeyRaw, &pubInfo); err != nil {
		return nil, fmt.Errorf("fake discovery: parse directory-pubkey.json: %w", err)
	}
	pubKey, err := mcpdiscovery.ParseEd25519PublicKey(pubInfo.PublicKeyHex)
	if err != nil {
		return nil, fmt.Errorf("fake discovery: invalid directory public key: %w", err)
	}
	trustedKeys := map[string]ed25519.PublicKey{
		strings.TrimSpace(pubInfo.KeyID): pubKey,
	}

	var dnsFx DNSFixture
	if err := json.Unmarshal(dnsRaw, &dnsFx); err != nil {
		return nil, fmt.Errorf("fake discovery: parse dns.json: %w", err)
	}
	var wkFx WellKnownFixture
	if err := json.Unmarshal(wkRaw, &wkFx); err != nil {
		return nil, fmt.Errorf("fake discovery: parse wellknown.json: %w", err)
	}

	h := &Handler{
		dirValid:    dirValid,
		dirTampered: dirTampered,
		dirExpired:  dirExpired,
		dirWrongKey: dirWrongKey,
		pubKeyRaw:   pubKeyRaw,
		pubKeyInfo:  pubInfo,
		trustedKeys: trustedKeys,
		dnsFixture:  dnsFx,
		wellKnown:   wkFx,
	}
	h.fakeResolver = NewFakeDNSResolver(dnsFx)
	return h, nil
}

func resolveDiscoveryFixturesDir(dir string) (string, error) {
	candidates := []string{
		filepath.Join(dir, "discovery"),
		dir,
	}
	for _, cand := range candidates {
		info, err := os.Stat(cand)
		if err == nil && info.IsDir() {
			if _, err := os.Stat(filepath.Join(cand, "directory.json")); err == nil {
				return cand, nil
			}
		}
	}
	return "", fmt.Errorf("fake discovery: fixtures directory %q missing discovery/directory.json", dir)
}

// PublicKeys returns a defensive copy of the trusted Ed25519 verification keys
// matching fixtures/data/discovery/directory.json.
func (h *Handler) PublicKeys() map[string]ed25519.PublicKey {
	out := make(map[string]ed25519.PublicKey, len(h.trustedKeys))
	for k, v := range h.trustedKeys {
		out[k] = slices.Clone(v)
	}
	return out
}

// DNSResolver returns the in-process FakeDNSResolver backed by fixtures/data/discovery/dns.json.
func (h *Handler) DNSResolver() *FakeDNSResolver {
	return h.fakeResolver
}

// ServeHTTP dispatches /directory.json, /directory-pubkey, /dns, and /wellknown/{domain}...
// (mounted by cmd/hugo-fakes under /fake/discovery).
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	p := r.URL.Path
	if p == "" {
		p = "/"
	}

	switch {
	case p == "/directory.json":
		h.serveDirectory(w, r)
	case p == "/directory-pubkey" || p == "/directory-pubkey.json":
		h.servePubKey(w, r)
	case p == "/dns":
		h.serveDNS(w, r)
	case p == "/wellknown" || strings.HasPrefix(p, "/wellknown/"):
		h.serveWellKnown(w, r)
	default:
		writeJSONError(w, http.StatusNotFound, "not_found", fmt.Sprintf("unknown discovery fake path %q", p))
	}
}

func (h *Handler) serveDirectory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET or HEAD")
		return
	}
	mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
	var payload []byte
	switch mode {
	case "", "valid":
		payload = h.dirValid
	case "tampered":
		payload = h.dirTampered
	case "expired":
		payload = h.dirExpired
	case "wrong_key", "wrong-key":
		payload = h.dirWrongKey
	default:
		writeJSONError(w, http.StatusBadRequest, "invalid_mode", fmt.Sprintf("unsupported directory mode %q", mode))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(payload)
	}
}

func (h *Handler) servePubKey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET or HEAD")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(h.pubKeyRaw)
	}
}

func (h *Handler) serveDNS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET")
		return
	}
	q := r.URL.Query()
	qType := strings.ToUpper(strings.TrimSpace(q.Get("type")))
	if qType == "" {
		qType = "TXT"
	}

	switch qType {
	case "TXT":
		name := strings.TrimSpace(q.Get("name"))
		recs, dnssec, err := h.fakeResolver.LookupTXTWithDNSSEC(r.Context(), name)
		if err != nil {
			if errors.Is(err, ports.ErrInvalidInput) {
				writeJSONError(w, http.StatusBadRequest, "invalid_input", err.Error())
				return
			}
			writeJSONError(w, http.StatusNotFound, "nxdomain", fmt.Sprintf("TXT record %q not found", name))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"type":         "TXT",
			"name":         normalizeDNSKey(name),
			"dnssec_valid": dnssec,
			"records":      recs,
		})
	case "SRV":
		service := strings.TrimSpace(q.Get("service"))
		proto := strings.TrimSpace(q.Get("proto"))
		name := strings.TrimSpace(q.Get("name"))
		var (
			cname  string
			addrs  []*prodcap.SRVRecord
			dnssec *bool
			err    error
		)
		if service == "" && proto == "" && strings.HasPrefix(name, "_") {
			// Allow direct FQDN queries such as ?type=SRV&name=_mcp._tcp.poppy-demo.example.test
			entry, ok := h.fakeResolver.lookupSRVDirect(name)
			if !ok {
				err = ports.ErrNotFound
			} else {
				cname = entry.CNAME
				addrs = cloneSRVRecords(entry.Addrs)
				dnssec = cloneBool(entry.DNSSECValid)
			}
		} else {
			cname, addrs, dnssec, err = h.fakeResolver.LookupSRVWithDNSSEC(r.Context(), service, proto, name)
		}
		if err != nil {
			if errors.Is(err, ports.ErrInvalidInput) {
				writeJSONError(w, http.StatusBadRequest, "invalid_input", err.Error())
				return
			}
			writeJSONError(w, http.StatusNotFound, "nxdomain", fmt.Sprintf("SRV record not found for %q", name))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"type":         "SRV",
			"name":         normalizeDNSKey(name),
			"cname":        cname,
			"dnssec_valid": dnssec,
			"addrs":        addrs,
		})
	default:
		writeJSONError(w, http.StatusBadRequest, "unsupported_type", fmt.Sprintf("unsupported DNS query type %q", qType))
	}
}

func (h *Handler) serveWellKnown(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET or HEAD")
		return
	}
	trimmed := strings.TrimPrefix(r.URL.Path, "/wellknown")
	trimmed = strings.TrimPrefix(trimmed, "/")
	if trimmed == "" {
		writeJSONError(w, http.StatusBadRequest, "missing_domain", "domain path segment is required")
		return
	}

	var domain, subPath string
	if idx := strings.IndexByte(trimmed, '/'); idx >= 0 {
		domain = strings.ToLower(strings.TrimSuffix(trimmed[:idx], "."))
		subPath = trimmed[idx:]
	} else {
		domain = strings.ToLower(strings.TrimSuffix(trimmed, "."))
		subPath = "/"
	}

	domFx, ok := h.wellKnown.Domains[domain]
	if !ok {
		writeJSONError(w, http.StatusNotFound, "domain_not_found", fmt.Sprintf("no well-known fixture for %q", domain))
		return
	}

	if subPath == "/" || subPath == "" {
		for _, link := range domFx.RootLinks {
			w.Header().Add("Link", link)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"domain": domain,
				"ok":     true,
			})
		}
		return
	}

	pathFx, ok := domFx.Paths[subPath]
	if !ok {
		writeJSONError(w, http.StatusNotFound, "not_found", fmt.Sprintf("no well-known path %q for %q", subPath, domain))
		return
	}

	for _, link := range pathFx.Links {
		w.Header().Add("Link", link)
	}

	status := pathFx.Status
	if status == 0 {
		status = http.StatusOK
	}
	if pathFx.RedirectTo != "" {
		if status < 300 || status > 399 {
			status = http.StatusFound
		}
		w.Header().Set("Location", pathFx.RedirectTo)
		w.WriteHeader(status)
		return
	}
	if pathFx.OversizeBytes > 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if r.Method != http.MethodHead {
			padLen := max(0, pathFx.OversizeBytes-32)
			var buf bytes.Buffer
			buf.WriteString(`{"vendor_name":"Oversize","pad":"`)
			buf.Write(bytes.Repeat([]byte("a"), padLen))
			buf.WriteString(`"}`)
			_, _ = w.Write(buf.Bytes())
		}
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if r.Method != http.MethodHead && pathFx.Body != nil {
		_ = json.NewEncoder(w).Encode(pathFx.Body)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{
		"error":   code,
		"message": msg,
	})
}

// --- In-process FakeDNSResolver (prodcap.DNSResolver + discovery.DNSSECResolver) ---

// FakeDNSResolver serves deterministic TXT and SRV records (with DNSSEC flags)
// from fixtures/data/discovery/dns.json without any network calls.
type FakeDNSResolver struct {
	txt map[string]DNSTXTEntry
	srv map[string]DNSSRVEntry
}

var (
	_ prodcap.DNSResolver         = (*FakeDNSResolver)(nil)
	_ mcpdiscovery.DNSSECResolver = (*FakeDNSResolver)(nil)
)

// NewFakeDNSResolver builds a FakeDNSResolver from a parsed DNSFixture.
func NewFakeDNSResolver(fx DNSFixture) *FakeDNSResolver {
	txt := make(map[string]DNSTXTEntry, len(fx.TXT))
	for k, v := range fx.TXT {
		txt[normalizeDNSKey(k)] = DNSTXTEntry{
			DNSSECValid: cloneBool(v.DNSSECValid),
			Records:     slices.Clone(v.Records),
		}
	}
	srv := make(map[string]DNSSRVEntry, len(fx.SRV))
	for k, v := range fx.SRV {
		srv[normalizeDNSKey(k)] = DNSSRVEntry{
			CNAME:       v.CNAME,
			DNSSECValid: cloneBool(v.DNSSECValid),
			Addrs:       cloneSRVRecords(v.Addrs),
		}
	}
	return &FakeDNSResolver{txt: txt, srv: srv}
}

// NewDNSResolverFromDir loads a FakeDNSResolver directly from fixtures/data/discovery/dns.json.
func NewDNSResolverFromDir(dir string) (*FakeDNSResolver, error) {
	h, err := NewHandlerFromDir(dir)
	if err != nil {
		return nil, err
	}
	return h.DNSResolver(), nil
}

// LookupTXT implements prodcap.DNSResolver.
func (r *FakeDNSResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	recs, _, err := r.LookupTXTWithDNSSEC(ctx, name)
	return recs, err
}

// LookupTXTWithDNSSEC implements discovery.DNSSECResolver.
func (r *FakeDNSResolver) LookupTXTWithDNSSEC(ctx context.Context, name string) ([]string, *bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
	}
	key := normalizeDNSKey(name)
	if key == "" {
		return nil, nil, fmt.Errorf("%w: DNS name is required", ports.ErrInvalidInput)
	}
	entry, ok := r.txt[key]
	if !ok || len(entry.Records) == 0 {
		return nil, nil, ports.ErrNotFound
	}
	return slices.Clone(entry.Records), cloneBool(entry.DNSSECValid), nil
}

// LookupSRV implements prodcap.DNSResolver.
func (r *FakeDNSResolver) LookupSRV(ctx context.Context, service, proto, name string) (string, []*prodcap.SRVRecord, error) {
	cname, addrs, _, err := r.LookupSRVWithDNSSEC(ctx, service, proto, name)
	return cname, addrs, err
}

// LookupSRVWithDNSSEC implements discovery.DNSSECResolver.
func (r *FakeDNSResolver) LookupSRVWithDNSSEC(ctx context.Context, service, proto, name string) (string, []*prodcap.SRVRecord, *bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", nil, nil, err
		}
	}
	svc := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(service)), "_")
	pr := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(proto)), "_")
	dom := normalizeDNSKey(name)
	if svc == "" || pr == "" || dom == "" {
		return "", nil, nil, fmt.Errorf("%w: service, proto, and name are required", ports.ErrInvalidInput)
	}
	fqdn := fmt.Sprintf("_%s._%s.%s", svc, pr, dom)
	entry, ok := r.srv[fqdn]
	if !ok || len(entry.Addrs) == 0 {
		return "", nil, nil, ports.ErrNotFound
	}
	cname := entry.CNAME
	if cname == "" {
		cname = fqdn + "."
	}
	return cname, cloneSRVRecords(entry.Addrs), cloneBool(entry.DNSSECValid), nil
}

func (r *FakeDNSResolver) lookupSRVDirect(fqdn string) (DNSSRVEntry, bool) {
	entry, ok := r.srv[normalizeDNSKey(fqdn)]
	return entry, ok
}

// --- HTTP-backed DNS resolver client against /fake/discovery/dns ---

// HTTPDNSResolver implements prodcap.DNSResolver and discovery.DNSSECResolver
// by querying a running hugo-fakes `/fake/discovery/dns` endpoint.
type HTTPDNSResolver struct {
	baseURL string
	client  *http.Client
}

var (
	_ prodcap.DNSResolver         = (*HTTPDNSResolver)(nil)
	_ mcpdiscovery.DNSSECResolver = (*HTTPDNSResolver)(nil)
)

// NewHTTPDNSResolver creates an HTTPDNSResolver pointing at baseURL (e.g.
// "http://127.0.0.1:PORT/fake/discovery/dns").
func NewHTTPDNSResolver(baseURL string, client *http.Client) *HTTPDNSResolver {
	if client == nil {
		client = http.DefaultClient
	}
	return &HTTPDNSResolver{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		client:  client,
	}
}

// LookupTXT implements prodcap.DNSResolver.
func (r *HTTPDNSResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	recs, _, err := r.LookupTXTWithDNSSEC(ctx, name)
	return recs, err
}

// LookupTXTWithDNSSEC implements discovery.DNSSECResolver.
func (r *HTTPDNSResolver) LookupTXTWithDNSSEC(ctx context.Context, name string) ([]string, *bool, error) {
	if strings.TrimSpace(name) == "" {
		return nil, nil, fmt.Errorf("%w: DNS name is required", ports.ErrInvalidInput)
	}
	u := fmt.Sprintf("%s?type=TXT&name=%s", r.baseURL, url.QueryEscape(name))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, nil, err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil, ports.ErrNotFound
	}
	if resp.StatusCode == http.StatusBadRequest {
		return nil, nil, ports.ErrInvalidInput
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("fake dns TXT status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, nil, err
	}
	var out struct {
		DNSSECValid *bool    `json:"dnssec_valid"`
		Records     []string `json:"records"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, nil, err
	}
	if len(out.Records) == 0 {
		return nil, nil, ports.ErrNotFound
	}
	return out.Records, out.DNSSECValid, nil
}

// LookupSRV implements prodcap.DNSResolver.
func (r *HTTPDNSResolver) LookupSRV(ctx context.Context, service, proto, name string) (string, []*prodcap.SRVRecord, error) {
	cname, addrs, _, err := r.LookupSRVWithDNSSEC(ctx, service, proto, name)
	return cname, addrs, err
}

// LookupSRVWithDNSSEC implements discovery.DNSSECResolver.
func (r *HTTPDNSResolver) LookupSRVWithDNSSEC(ctx context.Context, service, proto, name string) (string, []*prodcap.SRVRecord, *bool, error) {
	if strings.TrimSpace(service) == "" || strings.TrimSpace(proto) == "" || strings.TrimSpace(name) == "" {
		return "", nil, nil, fmt.Errorf("%w: service, proto, and name are required", ports.ErrInvalidInput)
	}
	u := fmt.Sprintf("%s?type=SRV&service=%s&proto=%s&name=%s",
		r.baseURL,
		url.QueryEscape(service),
		url.QueryEscape(proto),
		url.QueryEscape(name),
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", nil, nil, err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return "", nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", nil, nil, ports.ErrNotFound
	}
	if resp.StatusCode == http.StatusBadRequest {
		return "", nil, nil, ports.ErrInvalidInput
	}
	if resp.StatusCode != http.StatusOK {
		return "", nil, nil, fmt.Errorf("fake dns SRV status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", nil, nil, err
	}
	var out struct {
		CNAME       string               `json:"cname"`
		DNSSECValid *bool                `json:"dnssec_valid"`
		Addrs       []*prodcap.SRVRecord `json:"addrs"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", nil, nil, err
	}
	if len(out.Addrs) == 0 {
		return "", nil, nil, ports.ErrNotFound
	}
	return out.CNAME, out.Addrs, out.DNSSECValid, nil
}

func normalizeDNSKey(name string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
}

func cloneBool(b *bool) *bool {
	if b == nil {
		return nil
	}
	v := *b
	return &v
}

func cloneSRVRecords(in []*prodcap.SRVRecord) []*prodcap.SRVRecord {
	if len(in) == 0 {
		return nil
	}
	out := make([]*prodcap.SRVRecord, len(in))
	for i, r := range in {
		if r == nil {
			continue
		}
		cp := *r
		out[i] = &cp
	}
	return out
}
