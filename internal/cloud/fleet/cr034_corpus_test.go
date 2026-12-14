package fleet_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/hugo-ai/hugo/internal/cloud/fleet"
)

func TestCR034_AC5_ManifestCorpusProviderAndProberParity(t *testing.T) {
	id := testBuildIdentity()

	t.Run("default_manifest_matches_gateway_build_identity", func(t *testing.T) {
		provider := fleet.NewManifestCorpusProvider(fleet.CorpusConfig{
			ServiceName: fleet.ServiceCloudAPI,
			BuildIdentityFunc: func() fleet.BuildIdentity {
				return id
			},
			Getenv: func(string) string { return "" },
		})

		rows, err := provider.CorpusRows(context.Background(), id.ShortHash)
		if err != nil {
			t.Fatalf("CorpusRows() error: %v", err)
		}
		if len(rows) != 2 {
			t.Fatalf("expected 2 corpus rows (computer-image, plugins-bundle), got %d", len(rows))
		}

		byName := make(map[string]int, len(rows))
		for i, r := range rows {
			byName[r.Service] = i
		}
		for _, name := range []string{fleet.ServiceComputerImage, fleet.ServicePluginsBundle} {
			idx, ok := byName[name]
			if !ok {
				t.Fatalf("missing corpus row %q", name)
			}
			r := rows[idx]
			if r.Status != fleet.StatusOK {
				t.Fatalf("%s status=%q want ok", name, r.Status)
			}
			if r.Kind != fleet.KindCorpus {
				t.Fatalf("%s kind=%q want corpus", name, r.Kind)
			}
			if r.Version != id.Version {
				t.Fatalf("%s version=%q want %q", name, r.Version, id.Version)
			}
			if r.ShortHash == nil || *r.ShortHash != id.ShortHash {
				t.Fatalf("%s shortHash=%v want %q", name, r.ShortHash, id.ShortHash)
			}
		}

		skillsVer, err := provider.SkillsBundleVersion(context.Background())
		if err != nil || skillsVer != id.Version {
			t.Fatalf("SkillsBundleVersion=(%q, %v) want (%q, nil)", skillsVer, err, id.Version)
		}

		srv := startFakeHealthServer(t, func(w http.ResponseWriter, _ *http.Request) {
			writeHealthyJSON(w, fleet.ServiceCloudWorker, id.Version, id.ShortHash, "go1.26.12")
		})
		reg, err := fleet.NewRegistry(fleet.RegistryConfig{
			SelfService: fleet.ServiceCloudAPI,
			EndpointOverrides: map[string]string{
				fleet.ServiceCloudHub:       srv.URL,
				fleet.ServiceCloudScheduler: srv.URL,
				fleet.ServiceCloudWorker:    srv.URL,
				fleet.ServiceWeb:            srv.URL,
				fleet.ServiceBifrost:        srv.URL,
				fleet.ServiceOTelCollector:  srv.URL,
				fleet.ServiceFakes:          srv.URL,
				fleet.ServiceBoxd:           srv.URL,
			},
		})
		if err != nil {
			t.Fatalf("NewRegistry: %v", err)
		}
		prober := fleet.NewProber(reg,
			fleet.WithBuildIdentity(id),
			fleet.WithCorpusProvider(provider),
			fleet.WithSchemaVersionProvider(func(context.Context) (string, error) { return "0031", nil }),
			fleet.WithSkillsBundleVersionProvider(provider.SkillsBundleVersion),
		)
		defer func() { _ = prober.Close(context.Background()) }()

		rep, err := prober.ProbeAll(context.Background())
		if err != nil {
			t.Fatalf("ProbeAll() error: %v", err)
		}
		if rep.Status != fleet.StatusOK {
			t.Fatalf("report status=%q want ok", rep.Status)
		}
		if !rep.AllUp {
			t.Fatalf("report allUp=false want true")
		}
		if !rep.AllVersionMatch {
			t.Fatalf("report allVersionMatch=false want true")
		}
		if rep.SchemaVersion == nil || *rep.SchemaVersion != "0031" {
			t.Fatalf("schemaVersion=%v want 0031", rep.SchemaVersion)
		}
		if rep.SkillsBundleVersion == nil || *rep.SkillsBundleVersion != id.Version {
			t.Fatalf("skillsBundleVersion=%v want %q", rep.SkillsBundleVersion, id.Version)
		}

		foundCorpus := 0
		for _, s := range rep.Services {
			if s.Service == fleet.ServiceComputerImage || s.Service == fleet.ServicePluginsBundle {
				foundCorpus++
				if s.Kind != fleet.KindCorpus {
					t.Fatalf("%s kind=%q want corpus", s.Service, s.Kind)
				}
				if !s.VersionMatch {
					t.Fatalf("%s versionMatch=false want true", s.Service)
				}
			}
		}
		if foundCorpus != 2 {
			t.Fatalf("expected 2 corpus rows in FleetReport, got %d", foundCorpus)
		}
	})

	t.Run("env_override_drift_surfaces_version_mismatch", func(t *testing.T) {
		envMap := map[string]string{
			"HUGO_COMPUTER_IMAGE_VERSION": "0.1.0.99.deadbeef0",
			"HUGO_COMPUTER_IMAGE_HASH":    "deadbeef01234567890abcdef1234567890abcde",
			"HUGO_SKILLS_BUNDLE_VERSION":  "0.1.0.200.skills001",
		}
		provider := fleet.NewManifestCorpusProvider(fleet.CorpusConfig{
			ServiceName: fleet.ServiceCloudAPI,
			BuildIdentityFunc: func() fleet.BuildIdentity {
				return id
			},
			Getenv: func(k string) string { return envMap[k] },
		})

		gotSkills, err := provider.SkillsBundleVersion(context.Background())
		if err != nil || gotSkills != "0.1.0.200.skills001" {
			t.Fatalf("SkillsBundleVersion override=(%q, %v) want 0.1.0.200.skills001", gotSkills, err)
		}

		reg, err := fleet.NewRegistry(fleet.RegistryConfig{
			SelfService: fleet.ServiceCloudAPI,
		})
		if err != nil {
			t.Fatalf("NewRegistry: %v", err)
		}
		prober := fleet.NewProber(reg,
			fleet.WithBuildIdentity(id),
			fleet.WithCorpusProvider(provider),
			fleet.WithSchemaVersionProvider(func(context.Context) (string, error) { return "0031", nil }),
		)
		defer func() { _ = prober.Close(context.Background()) }()

		rep, err := prober.ProbeAll(context.Background())
		if err != nil {
			t.Fatalf("ProbeAll() error: %v", err)
		}
		if rep.AllVersionMatch {
			t.Fatalf("expected allVersionMatch=false when HUGO_COMPUTER_IMAGE_VERSION drifts")
		}
		if rep.Status != fleet.StatusDegraded {
			t.Fatalf("expected status=degraded on corpus version drift, got %q", rep.Status)
		}
	})

	t.Run("hash_override_without_version_override_surfaces_short_hash_drift", func(t *testing.T) {
		envMap := map[string]string{
			"HUGO_PLUGINS_BUNDLE_HASH": "sha256:cafe1234567890abcdef1234567890abcdef1234",
		}
		provider := fleet.NewManifestCorpusProvider(fleet.CorpusConfig{
			ServiceName:       fleet.ServiceCloudAPI,
			BuildIdentityFunc: func() fleet.BuildIdentity { return id },
			Getenv:            func(k string) string { return envMap[k] },
		})
		rows, err := provider.CorpusRows(context.Background(), id.Version)
		if err != nil {
			t.Fatalf("CorpusRows() error: %v", err)
		}
		var found bool
		for _, r := range rows {
			if r.Service == fleet.ServicePluginsBundle {
				found = true
				if r.ShortHash == nil || *r.ShortHash != "cafe12345" {
					t.Fatalf("expected plugins-bundle shortHash=cafe12345 from HUGO_PLUGINS_BUNDLE_HASH, got %v", r.ShortHash)
				}
			}
		}
		if !found {
			t.Fatalf("expected plugins-bundle row")
		}
	})

	t.Run("seven_char_hash_override_and_version_override_keep_hash_consistent", func(t *testing.T) {
		envMap := map[string]string{
			"HUGO_PLUGINS_BUNDLE_HASH":    "deadbee",
			"HUGO_COMPUTER_IMAGE_VERSION": "0.1.0.209.123456789",
		}
		provider := fleet.NewManifestCorpusProvider(fleet.CorpusConfig{
			ServiceName:       fleet.ServiceCloudAPI,
			BuildIdentityFunc: func() fleet.BuildIdentity { return id },
			Getenv:            func(k string) string { return envMap[k] },
		})
		rows, err := provider.CorpusRows(context.Background(), id.Version)
		if err != nil {
			t.Fatalf("CorpusRows() error: %v", err)
		}
		for _, r := range rows {
			if r.Service == fleet.ServicePluginsBundle {
				if r.ShortHash == nil || *r.ShortHash != "deadbee" {
					t.Fatalf("expected 7-char shortHash=deadbee, got %v", r.ShortHash)
				}
			}
			if r.Service == fleet.ServiceComputerImage {
				if r.Hash == nil || *r.Hash != "123456789" {
					t.Fatalf("expected computer-image hash=123456789 from version override, got %v", r.Hash)
				}
				if r.ShortHash == nil || *r.ShortHash != "123456789" {
					t.Fatalf("expected computer-image shortHash=123456789, got %v", r.ShortHash)
				}
			}
		}
	})
}
