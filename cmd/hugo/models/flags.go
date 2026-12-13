package models

import (
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"github.com/spf13/pflag"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/core"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

var (
	// safeProfileULIDPattern matches canonical 26-character Crockford Base32 ULIDs
	// used for model_profiles IDs, rejecting opaque tokens, API keys, and emails.
	safeProfileULIDPattern = regexp.MustCompile(`^[0-7][0-9A-HJKMNP-TV-Z]{25}$`)

	// safeModelRefPattern constrains logged model references to canonical
	// cloud:<provider>/<model> or local:<engine>/<model> identifiers.
	safeModelRefPattern = regexp.MustCompile(`^(cloud|local):[a-z0-9][a-z0-9._-]{0,63}/[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,127}$`)
)

// SelectionFlags binds reusable model-selection CLI flags (`--model-mode`,
// `--profile`, `--profile-text`, `--model`, `--reasoning-effort`) consumable by
// CLI chat and run commands without ever echoing secrets or tokens.
type SelectionFlags struct {
	Mode            string
	ProfileID       string
	ProfileText     string
	ModelRef        string
	ReasoningEffort string
}

// Bind registers `--model-mode`, `--profile`, `--profile-text`, `--model`, and
// `--reasoning-effort` onto fs for use by CLI chat/run commands.
func (f *SelectionFlags) Bind(fs *pflag.FlagSet) {
	if f == nil || fs == nil {
		return
	}
	fs.StringVar(&f.Mode, "model-mode", "", "Model selection mode: cloud, profile, or manual")
	fs.StringVar(&f.ProfileID, "profile", "", "Stored model profile ID (valid when mode is profile)")
	fs.StringVar(&f.ProfileText, "profile-text", "", "Inline natural-language routing instructions (valid when mode is profile)")
	fs.StringVar(&f.ModelRef, "model", "", "Canonical model ref: cloud:<provider>/<model> or local:<engine>/<model> (mode=manual)")
	fs.StringVar(&f.ReasoningEffort, "reasoning-effort", "", "Reasoning effort: auto, none, low, medium, high, or max")
}

// IsSet reports whether any model-selection flag was supplied.
func (f *SelectionFlags) IsSet() bool {
	if f == nil {
		return false
	}
	return strings.TrimSpace(f.Mode) != "" ||
		strings.TrimSpace(f.ProfileID) != "" ||
		strings.TrimSpace(f.ProfileText) != "" ||
		strings.TrimSpace(f.ModelRef) != "" ||
		strings.TrimSpace(f.ReasoningEffort) != ""
}

// Build validates the selection flags and converts them into a generated
// `gen.ModelSelection`. Returns (nil, nil) when no selection flags were set.
func (f *SelectionFlags) Build() (*gen.ModelSelection, error) {
	if f == nil || !f.IsSet() {
		return nil, nil
	}
	return buildModelSelection(f.Mode, f.ProfileID, f.ProfileText, f.ModelRef, f.ReasoningEffort)
}

// LogValue implements slog.LogValuer so logging SelectionFlags never emits
// tokens, API keys, or BYOK secrets.
func (f SelectionFlags) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("mode", sanitizeLogMode(f.Mode)),
		slog.String("profile_id", sanitizeLogProfileID(f.ProfileID)),
		slog.Bool("has_profile_text", strings.TrimSpace(f.ProfileText) != ""),
		slog.String("model_ref", sanitizeLogModelRef(f.ModelRef)),
		slog.String("reasoning_effort", sanitizeLogEffort(f.ReasoningEffort)),
	)
}

// String returns a scrubbed summary safe for diagnostics (never echoes raw secrets).
func (f SelectionFlags) String() string {
	return fmt.Sprintf("mode=%s profile_id=%s has_profile_text=%t model_ref=%s effort=%s",
		sanitizeLogMode(f.Mode),
		sanitizeLogProfileID(f.ProfileID),
		strings.TrimSpace(f.ProfileText) != "",
		sanitizeLogModelRef(f.ModelRef),
		sanitizeLogEffort(f.ReasoningEffort),
	)
}

func sanitizeLogMode(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	switch s {
	case "auto", "cloud", "local", "profile", "manual":
		return s
	default:
		return telemetry.RedactedPlaceholder
	}
}

func sanitizeLogEffort(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	switch s {
	case string(gen.ModelReasoningEffortAuto),
		string(gen.ModelReasoningEffortNone),
		string(gen.ModelReasoningEffortLow),
		string(gen.ModelReasoningEffortMedium),
		string(gen.ModelReasoningEffortHigh),
		string(gen.ModelReasoningEffortMax):
		return s
	default:
		return telemetry.RedactedPlaceholder
	}
}

func sanitizeLogModelRef(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if len(s) > 128 || telemetry.ScrubString(s, true) != s {
		return telemetry.RedactedPlaceholder
	}
	parsed, err := modelselect.ParseModelRef(s)
	if err != nil {
		return telemetry.RedactedPlaceholder
	}
	canonical := parsed.String()
	if telemetry.ScrubString(parsed.Model, true) != parsed.Model || !safeModelRefPattern.MatchString(canonical) {
		return telemetry.RedactedPlaceholder
	}
	return canonical
}

func sanitizeLogProfileID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if telemetry.ScrubString(s, true) != s || !safeProfileULIDPattern.MatchString(s) {
		return telemetry.RedactedPlaceholder
	}
	return s
}

func buildModelSelection(rawMode, rawProfileID, rawProfileText, rawModelRef, rawEffort string) (*gen.ModelSelection, error) {
	modeStr := strings.ToLower(strings.TrimSpace(rawMode))
	profileID := strings.TrimSpace(rawProfileID)
	profileText := strings.TrimSpace(rawProfileText)
	modelRef := strings.TrimSpace(rawModelRef)
	effortStr := strings.ToLower(strings.TrimSpace(rawEffort))

	if modeStr == "" && profileID == "" && profileText == "" && modelRef == "" && effortStr == "" {
		return nil, nil
	}

	if profileID != "" && profileText != "" {
		return nil, &core.UsageError{Msg: "model selection: --profile and --profile-text are mutually exclusive"}
	}

	if modeStr == "" {
		switch {
		case modelRef != "" && (profileID != "" || profileText != ""):
			return nil, &core.UsageError{Msg: "model selection: cannot combine --model with --profile or --profile-text"}
		case modelRef != "":
			modeStr = string(gen.ModelSelectionModeManual)
		case profileID != "" || profileText != "":
			modeStr = string(gen.ModelSelectionModeProfile)
		default:
			return nil, &core.UsageError{Msg: "model selection: reasoning effort requires --mode (or --profile, --profile-text, or --model)"}
		}
	}

	mode, err := parseSelectionMode(modeStr)
	if err != nil {
		return nil, err
	}

	sel := &gen.ModelSelection{
		Mode: mode,
	}

	switch mode {
	case gen.ModelSelectionModeCloud:
		if profileID != "" || profileText != "" || modelRef != "" {
			return nil, &core.UsageError{Msg: "model selection: mode cloud cannot be combined with --profile, --profile-text, or --model"}
		}
	case gen.ModelSelectionModeProfile:
		if modelRef != "" {
			return nil, &core.UsageError{Msg: "model selection: mode profile cannot be combined with --model"}
		}
		if profileID == "" && profileText == "" {
			return nil, &core.UsageError{Msg: "model selection: mode profile requires --profile or --profile-text"}
		}
		if profileID != "" {
			sel.ProfileId = &profileID
		}
		if profileText != "" {
			sel.ProfileText = &profileText
		}
	case gen.ModelSelectionModeManual:
		if profileID != "" || profileText != "" {
			return nil, &core.UsageError{Msg: "model selection: mode manual cannot be combined with --profile or --profile-text"}
		}
		if modelRef == "" {
			return nil, &core.UsageError{Msg: "model selection: mode manual requires --model (cloud:<provider>/<model> or local:<engine>/<model>)"}
		}
		canonical, err := validateCanonicalModelRef(modelRef)
		if err != nil {
			return nil, err
		}
		sel.ModelRef = &canonical
	}

	if effortStr != "" {
		effort, err := parseSelectionReasoningEffort(effortStr)
		if err != nil {
			return nil, err
		}
		sel.ReasoningEffort = &effort
	}

	return sel, nil
}

func parseSelectionMode(v string) (gen.ModelSelectionMode, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case string(gen.ModelSelectionModeCloud):
		return gen.ModelSelectionModeCloud, nil
	case string(gen.ModelSelectionModeProfile):
		return gen.ModelSelectionModeProfile, nil
	case string(gen.ModelSelectionModeManual):
		return gen.ModelSelectionModeManual, nil
	default:
		return "", &core.UsageError{Msg: "model selection: mode must be cloud, profile, or manual"}
	}
}

func parseSelectionReasoningEffort(v string) (gen.ModelSelectionReasoningEffort, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case string(gen.ModelSelectionReasoningEffortAuto):
		return gen.ModelSelectionReasoningEffortAuto, nil
	case string(gen.ModelSelectionReasoningEffortNone):
		return gen.ModelSelectionReasoningEffortNone, nil
	case string(gen.ModelSelectionReasoningEffortLow):
		return gen.ModelSelectionReasoningEffortLow, nil
	case string(gen.ModelSelectionReasoningEffortMedium):
		return gen.ModelSelectionReasoningEffortMedium, nil
	case string(gen.ModelSelectionReasoningEffortHigh):
		return gen.ModelSelectionReasoningEffortHigh, nil
	case string(gen.ModelSelectionReasoningEffortMax):
		return gen.ModelSelectionReasoningEffortMax, nil
	default:
		return "", &core.UsageError{Msg: "model selection: reasoning effort must be auto, none, low, medium, high, or max"}
	}
}

func parseReasoningEffort(v string) (gen.ModelReasoningEffort, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case string(gen.ModelReasoningEffortAuto):
		return gen.ModelReasoningEffortAuto, nil
	case string(gen.ModelReasoningEffortNone):
		return gen.ModelReasoningEffortNone, nil
	case string(gen.ModelReasoningEffortLow):
		return gen.ModelReasoningEffortLow, nil
	case string(gen.ModelReasoningEffortMedium):
		return gen.ModelReasoningEffortMedium, nil
	case string(gen.ModelReasoningEffortHigh):
		return gen.ModelReasoningEffortHigh, nil
	case string(gen.ModelReasoningEffortMax):
		return gen.ModelReasoningEffortMax, nil
	default:
		return "", &core.UsageError{Msg: "invalid reasoning effort (valid: auto, none, low, medium, high, max)"}
	}
}

func parseProfileScope(v string) (gen.ModelProfileScope, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case string(gen.ModelProfileScopeUser):
		return gen.ModelProfileScopeUser, nil
	case string(gen.ModelProfileScopeBot):
		return gen.ModelProfileScopeBot, nil
	case string(gen.ModelProfileScopeAccount):
		return gen.ModelProfileScopeAccount, nil
	default:
		return "", &core.UsageError{Msg: "invalid profile scope (valid: user, bot, account)"}
	}
}

func parseProviderScope(v string) (gen.ModelProviderScope, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case string(gen.ModelProviderScopeCloud):
		return gen.ModelProviderScopeCloud, nil
	case string(gen.ModelProviderScopeLocal):
		return gen.ModelProviderScopeLocal, nil
	default:
		return "", &core.UsageError{Msg: "invalid provider scope (valid: cloud, local)"}
	}
}

func parseLockMode(v string) (gen.ModelLockMode, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case string(gen.ModelLockModeUnrestricted):
		return gen.ModelLockModeUnrestricted, nil
	case string(gen.ModelLockModeCurated):
		return gen.ModelLockModeCurated, nil
	case string(gen.ModelLockModeProfileLocked):
		return gen.ModelLockModeProfileLocked, nil
	case string(gen.ModelLockModeCloudAutoOnly):
		return gen.ModelLockModeCloudAutoOnly, nil
	default:
		return "", &core.UsageError{Msg: "invalid --lock-mode (valid: unrestricted, curated, profile_locked, cloud_auto_only)"}
	}
}

func parseCostTier(v string) (gen.ModelCostTier, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case string(gen.ModelCostTierEconomy):
		return gen.ModelCostTierEconomy, nil
	case string(gen.ModelCostTierStandard):
		return gen.ModelCostTierStandard, nil
	case string(gen.ModelCostTierFlagship):
		return gen.ModelCostTierFlagship, nil
	case string(gen.ModelCostTierUnlimited):
		return gen.ModelCostTierUnlimited, nil
	default:
		return "", &core.UsageError{Msg: "invalid --max-cost (valid: economy, standard, flagship, unlimited)"}
	}
}

func parseRoutingModes(values []string) ([]gen.ModelRoutingMode, error) {
	seen := make(map[gen.ModelRoutingMode]struct{}, 3)
	out := make([]gen.ModelRoutingMode, 0, len(values))
	for _, raw := range values {
		for _, part := range strings.Split(raw, ",") {
			p := strings.ToLower(strings.TrimSpace(part))
			if p == "" {
				continue
			}
			var mode gen.ModelRoutingMode
			switch p {
			case string(gen.ModelRoutingModeCloud):
				mode = gen.ModelRoutingModeCloud
			case string(gen.ModelRoutingModeProfile):
				mode = gen.ModelRoutingModeProfile
			case string(gen.ModelRoutingModeManual):
				mode = gen.ModelRoutingModeManual
			default:
				return nil, &core.UsageError{Msg: "invalid --allowed-modes entry (valid: cloud, profile, manual)"}
			}
			if _, ok := seen[mode]; !ok {
				seen[mode] = struct{}{}
				out = append(out, mode)
			}
		}
	}
	if len(out) == 0 {
		return nil, &core.UsageError{Msg: "--allowed-modes must include at least one of cloud, profile, or manual"}
	}
	return out, nil
}

func validateCanonicalModelRef(raw string) (string, error) {
	parsed, err := modelselect.ParseModelRef(strings.TrimSpace(raw))
	if err != nil {
		return "", &core.UsageError{Msg: "invalid model ref (expected cloud:<provider>/<model> or local:<engine>/<model>)"}
	}
	return parsed.String(), nil
}

func validateCloudModelRef(raw string) (string, error) {
	parsed, err := modelselect.ParseModelRef(strings.TrimSpace(raw))
	if err != nil || parsed.Scope != modelselect.ProviderScopeCloud {
		return "", &core.UsageError{Msg: "invalid --default-cloud-model (expected cloud:<provider>/<model>)"}
	}
	return parsed.String(), nil
}
