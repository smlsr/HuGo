package prodcap_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

func TestCompareVersionsAndEvaluatePolicy(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.0.0", "1.0.0", 0},
		{"1.0.0", "1.0.1", -1},
		{"1.2.0", "1.10.0", -1},
		{"2.0.0", "1.9.9.9", 1},
		{"1.2.3.4", "1.2.3.5", -1},
		{"v1.2.3", "1.2.3", 0},
		{"1.2.3-rc1", "1.2.3", -1},
		{"1.2.3+abc", "1.2.3+def", 0},
	}
	for _, tc := range cases {
		got, err := prodcap.CompareVersions(tc.a, tc.b)
		if err != nil {
			t.Fatalf("CompareVersions(%q, %q) err = %v", tc.a, tc.b, err)
		}
		if got != tc.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}

	if _, err := prodcap.CompareVersions("not-a-version", "1.0.0"); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("invalid version err = %v, want ErrInvalidInput", err)
	}

	pol := prodcap.ClientVersionPolicy{
		Platform:            prodcap.PlatformMacOS,
		MinSupportedVersion: "1.2.0",
		RecommendedVersion:  "1.4.0",
		ForceUpdate:         false,
		UpdateURL:           "https://hugo.example.test/download/macos",
	}

	evOld, err := prodcap.EvaluatePolicy(pol, "1.1.9")
	if err != nil || evOld.Status != prodcap.VersionUpdateRequired || !evOld.ForceUpdate {
		t.Fatalf("EvaluatePolicy(1.1.9) = %+v, %v; want update_required + force", evOld, err)
	}

	evMid, err := prodcap.EvaluatePolicy(pol, "1.3.0")
	if err != nil || evMid.Status != prodcap.VersionUpdateRecommended || evMid.ForceUpdate {
		t.Fatalf("EvaluatePolicy(1.3.0) = %+v, %v; want update_recommended", evMid, err)
	}

	pol.ForceUpdate = true
	evForced, err := prodcap.EvaluatePolicy(pol, "1.3.0")
	if err != nil || evForced.Status != prodcap.VersionUpdateRequired || !evForced.ForceUpdate {
		t.Fatalf("EvaluatePolicy(1.3.0, force=true) = %+v, %v; want update_required", evForced, err)
	}

	evCur, err := prodcap.EvaluatePolicy(pol, "1.4.0")
	if err != nil || evCur.Status != prodcap.VersionOK || evCur.ForceUpdate {
		t.Fatalf("EvaluatePolicy(1.4.0) = %+v, %v; want ok", evCur, err)
	}
}

func TestSecretAndMFARedaction(t *testing.T) {
	const (
		secretOTP  = "849201"
		secretBody = "Your HuGo verification code is 849201"
		secretRef  = "vault:secret-raw-token-value"
	)

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))

	res := prodcap.MFACodeResult{
		Strategy:          prodcap.MFAStrategyVaultTOTP,
		Code:              secretOTP,
		ExpiresAt:         time.Now().UTC().Add(30 * time.Second),
		Attempt:           1,
		AttemptsRemaining: 2,
	}
	otpReq := prodcap.ScopedOTPRequest{
		AccountID: "01J0ACME000000000000000001",
		Domain:    "github.com",
		Channel:   prodcap.OTPChannelMail,
		Sender:    "noreply@github.com",
		Body:      secretBody,
	}
	hitl := prodcap.HITLCodeSubmission{
		AccountID:   "01J0ACME000000000000000001",
		Domain:      "bank.example.test",
		ChallengeID: "ch-1",
		Code:        secretOTP,
		SubmittedBy: "owner@acme.test",
	}
	matReq := prodcap.MaterializeRequest{
		TemplateID: "top20-linear",
		AccountID:  "01J0ACME000000000000000001",
		SecretRefs: map[string]string{"api_key": secretRef},
	}
	const vaultSecretID = "01J0VAULTSECRET00000000099"
	totpReq := prodcap.TOTPRequest{
		AccountID:         "01J0ACME000000000000000001",
		Domain:            "github.com",
		VaultTOTPSecretID: vaultSecretID,
	}
	stratDec := prodcap.MFAStrategyDecision{
		Strategy:          prodcap.MFAStrategyVaultTOTP,
		Domain:            "github.com",
		VaultTOTPSecretID: vaultSecretID,
	}

	logger.Info("mfa_audit", "result", res, "otp_req", otpReq, "hitl", hitl, "mat", matReq, "totp", totpReq, "strat", stratDec)
	out := buf.String()
	for _, forbidden := range []string{secretOTP, secretBody, secretRef, vaultSecretID} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("structured log leaked sensitive value %q: %s", forbidden, out)
		}
	}

	rawJSON, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal MFACodeResult: %v", err)
	}
	if strings.Contains(string(rawJSON), secretOTP) {
		t.Fatalf("JSON marshaling leaked MFACodeResult.Code: %s", rawJSON)
	}

	if err := prodcap.ValidateSecretRef("vault:totp/github"); err != nil {
		t.Fatalf("ValidateSecretRef valid ref failed: %v", err)
	}
	if err := prodcap.ValidateSecretRef("vault:totp/github with spaces"); !errors.Is(err, prodcap.ErrPlaintextSecretRejected) {
		t.Fatalf("ValidateSecretRef whitespace err = %v, want ErrPlaintextSecretRejected", err)
	}
	if err := prodcap.ValidateSecretRef("ghp_plainSecretValue123"); !errors.Is(err, prodcap.ErrPlaintextSecretRejected) {
		t.Fatalf("ValidateSecretRef plaintext err = %v, want ErrPlaintextSecretRejected", err)
	}
}

func TestEnumValidation(t *testing.T) {
	for _, p := range prodcap.AllPlatforms {
		if !p.Valid() {
			t.Fatalf("platform %q reported invalid", p)
		}
	}
	if prodcap.Platform("amiga").Valid() {
		t.Fatal("unknown platform reported valid")
	}
	for _, c := range prodcap.AllStorageCategories {
		if !c.Valid() {
			t.Fatalf("storage category %q reported invalid", c)
		}
	}
	if prodcap.ProtectedAuthProfilesCategory.Valid() {
		t.Fatal("browser_auth_profiles must not be in evictable storage categories")
	}
}
