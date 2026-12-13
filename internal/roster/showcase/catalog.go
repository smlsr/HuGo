package showcase

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"

	"go.yaml.in/yaml/v4"

	intcatalog "github.com/hugo-ai/hugo/internal/integrations/catalog"
	"github.com/hugo-ai/hugo/pkg/ports"
)

//go:embed manifests/*.yaml
var embeddedManifests embed.FS

var (
	// ErrInvalidManifest wraps every manifest validation failure.
	ErrInvalidManifest = fmt.Errorf("%w: invalid showcase manifest", ports.ErrInvalidInput)
	// ErrNotFound is returned for an unknown template id.
	ErrNotFound = fmt.Errorf("%w: showcase template", ports.ErrNotFound)
)

// Catalog is an immutable, validated set of showcase templates.
type Catalog struct {
	byID    map[string]Manifest
	ordered []Manifest
}

var (
	defaultOnce sync.Once
	defaultCat  *Catalog
	defaultErr  error
)

// Default returns the catalog loaded from the embedded manifests, validated
// against the embedded integration catalog. It is built once per process.
func Default() (*Catalog, error) {
	defaultOnce.Do(func() {
		integrations, err := intcatalog.New()
		if err != nil {
			defaultErr = fmt.Errorf("showcase: load integration catalog: %w", err)
			return
		}
		defaultCat, defaultErr = LoadFromFS(context.Background(), embeddedManifests, integrations)
	})
	return defaultCat, defaultErr
}

// EmbeddedFS exposes the embedded manifest tree (rooted at `manifests/`).
func EmbeddedFS() fs.FS {
	return embeddedManifests
}

// LoadFromFS parses and validates every `manifests/*.yaml` file in fsys.
func LoadFromFS(ctx context.Context, fsys fs.FS, integrations *intcatalog.Catalog) (*Catalog, error) {
	names, err := fs.Glob(fsys, "manifests/*.yaml")
	if err != nil {
		return nil, fmt.Errorf("showcase: glob manifests: %w", err)
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("%w: no manifests found", ErrInvalidManifest)
	}
	sort.Strings(names)
	cat := &Catalog{byID: make(map[string]Manifest, len(names))}
	var errs []error
	for _, name := range names {
		raw, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("showcase: read %s: %w", name, err)
		}
		m, err := Parse(raw)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			continue
		}
		if want := strings.TrimSuffix(path.Base(name), ".yaml"); m.ID != want {
			errs = append(errs, fmt.Errorf("%w: %s: id %q must match file name %q", ErrInvalidManifest, name, m.ID, want))
			continue
		}
		if err := Validate(ctx, m, integrations); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			continue
		}
		if _, dup := cat.byID[m.ID]; dup {
			errs = append(errs, fmt.Errorf("%w: duplicate template id %q", ErrInvalidManifest, m.ID))
			continue
		}
		cat.byID[m.ID] = m
		cat.ordered = append(cat.ordered, m)
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	slices.SortStableFunc(cat.ordered, func(a, b Manifest) int {
		if ra, rb := realmOrder(a.Realm), realmOrder(b.Realm); ra != rb {
			return ra - rb
		}
		if a.Rank != b.Rank {
			return a.Rank - b.Rank
		}
		return strings.Compare(a.ID, b.ID)
	})
	return cat, nil
}

// Parse decodes one manifest, rejecting unknown fields.
func Parse(raw []byte) (Manifest, error) {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, fmt.Errorf("%w: %v", ErrInvalidManifest, err)
	}
	return normalizeYAML(m), nil
}

func realmOrder(r Realm) int {
	for i, x := range Realms() {
		if x == r {
			return i
		}
	}
	return len(Realms())
}

// List returns the templates in website order, optionally filtered by realm.
func (c *Catalog) List(realm Realm) []Manifest {
	if c == nil {
		return nil
	}
	out := make([]Manifest, 0, len(c.ordered))
	for _, m := range c.ordered {
		if realm == "" || m.Realm == realm {
			out = append(out, m)
		}
	}
	return out
}

// Get returns the template with id.
func (c *Catalog) Get(id string) (Manifest, error) {
	if c == nil {
		return Manifest{}, ErrNotFound
	}
	m, ok := c.byID[strings.TrimSpace(id)]
	if !ok {
		return Manifest{}, fmt.Errorf("%w: %q", ErrNotFound, id)
	}
	return m, nil
}

// normalizeYAML converts yaml.v3's map[string]interface{} trees into
// JSON-compatible values so specs marshal and compare the same way the
// routines API stores them.
func normalizeYAML(m Manifest) Manifest {
	for i := range m.Variables {
		m.Variables[i].Default = normalizeValue(m.Variables[i].Default)
	}
	for i := range m.Bots {
		m.Bots[i].Models = normalizeMap(m.Bots[i].Models)
		m.Bots[i].DefaultSelection = normalizeMap(m.Bots[i].DefaultSelection)
	}
	for i := range m.Routines {
		r := &m.Routines[i]
		r.Model = normalizeMap(r.Model)
		for j := range r.Triggers {
			r.Triggers[j].Spec = normalizeMap(r.Triggers[j].Spec)
		}
		for j := range r.Steps {
			r.Steps[j].ToolOrPrompt = normalizeMap(r.Steps[j].ToolOrPrompt)
			r.Steps[j].RetryPolicy = normalizeMap(r.Steps[j].RetryPolicy)
		}
	}
	return m
}

func normalizeMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = normalizeValue(v)
	}
	return out
}

func normalizeValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return normalizeMap(t)
	case map[any]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[fmt.Sprint(k)] = normalizeValue(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = normalizeValue(val)
		}
		return out
	default:
		return v
	}
}
