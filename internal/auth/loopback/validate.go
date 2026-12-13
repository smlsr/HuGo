package loopback

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/httpx"
)

const (
	// CallbackPath is the sole permitted loopback HTTP callback path.
	CallbackPath = "/auth/callback"

	// MobileDeepLinkCallbackURL is the sole permitted mobile deep-link callback URI.
	MobileDeepLinkCallbackURL = "hugo://auth/callback"

	maxDeviceNameLength = 128
	maxAppVersionLength = 64
)

// ValidatedStart holds the sanitized and strictly validated inputs from
// `POST /api/v1/auth/app/handoffs`.
type ValidatedStart struct {
	ClientKind          gen.AppAuthClientKind
	CallbackMode        gen.AppAuthCallbackMode
	CallbackURL         *string
	LoopbackPort        *int
	CodeChallenge       string
	CodeChallengeMethod gen.AppAuthHandoffStartRequestCodeChallengeMethod
	State               string
	HandoffKeyHash      string
	TokenClass          gen.TokenClass
	DeviceName          *string
	EndpointKind        *gen.NotificationEndpointKind
	AppVersion          *string
}

// ValidateStartRequest enforces all CAP-AUTH-WEB-LOOPBACK invariants on
// `startAppAuthHandoff`, returning an RFC 6901 `*httpx.FieldError` (HTTP 422)
// on any violation.
func ValidateStartRequest(req gen.AppAuthHandoffStartRequest) (ValidatedStart, *httpx.FieldError) {
	if !req.ClientKind.Valid() {
		return ValidatedStart{}, &httpx.FieldError{
			Field:   "/client_kind",
			Message: "client_kind must be one of desktop, ios, android, cli, extension",
		}
	}
	if !req.CallbackMode.Valid() {
		return ValidatedStart{}, &httpx.FieldError{
			Field:   "/callback_mode",
			Message: "callback_mode must be one of loopback_post, deep_link, manual_code",
		}
	}
	if req.CodeChallengeMethod != gen.S256 {
		return ValidatedStart{}, &httpx.FieldError{
			Field:   "/code_challenge_method",
			Message: "only S256 PKCE code_challenge_method is accepted",
		}
	}

	challenge := strings.TrimSpace(req.CodeChallenge)
	if !isValidPKCEChallenge(challenge) {
		return ValidatedStart{}, &httpx.FieldError{
			Field:   "/code_challenge",
			Message: "code_challenge must be a 43-128 character unpadded base64url S256 digest",
		}
	}

	state := strings.TrimSpace(req.State)
	if !isValidStateKey(state) {
		return ValidatedStart{}, &httpx.FieldError{
			Field:   "/state",
			Message: "state must be 16 to 128 printable non-whitespace ASCII characters",
		}
	}

	handoffKeyHash := strings.ToLower(strings.TrimSpace(req.HandoffKeyHash))
	if !isValidSHA256Hex(handoffKeyHash) {
		return ValidatedStart{}, &httpx.FieldError{
			Field:   "/handoff_key_hash",
			Message: "handoff_key_hash must be a 64-character lowercase hex SHA-256 digest",
		}
	}

	var (
		cbURL        *string
		loopbackPort *int
	)
	rawCB := ""
	if req.CallbackUrl != nil {
		rawCB = strings.TrimSpace(*req.CallbackUrl)
	}

	switch req.CallbackMode {
	case gen.AppAuthCallbackModeLoopbackPost:
		if rawCB == "" && req.LoopbackPort != nil {
			p := int(*req.LoopbackPort)
			if p < 1 || p > 65535 {
				return ValidatedStart{}, &httpx.FieldError{
					Field:   "/loopback_port",
					Message: "loopback_port must be between 1 and 65535",
				}
			}
			canonical := fmt.Sprintf("http://127.0.0.1:%d%s", p, CallbackPath)
			cbURL = &canonical
			loopbackPort = &p
		} else {
			normalized, port, err := ValidateLoopbackCallbackURL(rawCB)
			if err != nil {
				return ValidatedStart{}, &httpx.FieldError{
					Field:   "/callback_url",
					Message: err.Error(),
				}
			}
			if req.LoopbackPort != nil && int(*req.LoopbackPort) != port {
				return ValidatedStart{}, &httpx.FieldError{
					Field:   "/loopback_port",
					Message: "loopback_port must match the port in callback_url",
				}
			}
			cbURL = &normalized
			loopbackPort = &port
		}
	case gen.AppAuthCallbackModeDeepLink:
		if req.LoopbackPort != nil {
			return ValidatedStart{}, &httpx.FieldError{
				Field:   "/loopback_port",
				Message: "loopback_port must be omitted when callback_mode is deep_link",
			}
		}
		normalized, err := ValidateDeepLinkCallbackURL(rawCB)
		if err != nil {
			return ValidatedStart{}, &httpx.FieldError{
				Field:   "/callback_url",
				Message: err.Error(),
			}
		}
		cbURL = &normalized
	case gen.AppAuthCallbackModeManualCode:
		if req.LoopbackPort != nil {
			return ValidatedStart{}, &httpx.FieldError{
				Field:   "/loopback_port",
				Message: "loopback_port must be omitted when callback_mode is manual_code",
			}
		}
		if rawCB != "" {
			return ValidatedStart{}, &httpx.FieldError{
				Field:   "/callback_url",
				Message: "callback_url must be omitted when callback_mode is manual_code",
			}
		}
	}

	tokenClass := gen.TokenClassInteractiveApp
	if req.TokenClass != nil && strings.TrimSpace(string(*req.TokenClass)) != "" {
		tc := *req.TokenClass
		if !tc.Valid() || (tc != gen.TokenClassInteractiveApp && tc != gen.TokenClassWebSession) {
			return ValidatedStart{}, &httpx.FieldError{
				Field:   "/token_class",
				Message: "token_class for app auth handoff must be interactive_app or web_session",
			}
		}
		tokenClass = tc
	}

	var deviceName *string
	if req.DeviceName != nil {
		dn := strings.TrimSpace(*req.DeviceName)
		if len(dn) > maxDeviceNameLength || containsControlChars(dn) {
			return ValidatedStart{}, &httpx.FieldError{
				Field:   "/device_name",
				Message: "device_name must be at most 128 printable characters",
			}
		}
		if dn != "" {
			deviceName = &dn
		}
	}

	var endpointKind *gen.NotificationEndpointKind
	if req.EndpointKind != nil && strings.TrimSpace(string(*req.EndpointKind)) != "" {
		ek := *req.EndpointKind
		if !ek.Valid() {
			return ValidatedStart{}, &httpx.FieldError{
				Field:   "/endpoint_kind",
				Message: "endpoint_kind must be one of ios, macos, windows, android, web, companion",
			}
		}
		endpointKind = &ek
	}

	var appVersion *string
	if req.AppVersion != nil {
		av := strings.TrimSpace(*req.AppVersion)
		if len(av) > maxAppVersionLength || containsControlChars(av) {
			return ValidatedStart{}, &httpx.FieldError{
				Field:   "/app_version",
				Message: "app_version must be at most 64 printable characters",
			}
		}
		if av != "" {
			appVersion = &av
		}
	}

	return ValidatedStart{
		ClientKind:          req.ClientKind,
		CallbackMode:        req.CallbackMode,
		CallbackURL:         cbURL,
		LoopbackPort:        loopbackPort,
		CodeChallenge:       challenge,
		CodeChallengeMethod: gen.S256,
		State:               state,
		HandoffKeyHash:      handoffKeyHash,
		TokenClass:          tokenClass,
		DeviceName:          deviceName,
		EndpointKind:        endpointKind,
		AppVersion:          appVersion,
	}, nil
}

// ValidateLoopbackCallbackURL strictly requires
// `http://127.0.0.1:<port>/auth/callback` or `http://[::1]:<port>/auth/callback`
// with an explicit TCP port in 1..65535 and no userinfo, query, or fragment.
func ValidateLoopbackCallbackURL(raw string) (string, int, error) {
	if raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		return "", 0, fmt.Errorf("callback_url must be http://127.0.0.1:<port>/auth/callback or http://[::1]:<port>/auth/callback")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", 0, fmt.Errorf("callback_url is malformed")
	}
	if u.Scheme != "http" {
		return "", 0, fmt.Errorf("loopback_post callback_url must use http scheme on 127.0.0.1 or [::1]")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return "", 0, fmt.Errorf("callback_url must not contain userinfo, query parameters, or fragment")
	}
	host := u.Hostname()
	if host != "127.0.0.1" && host != "::1" {
		return "", 0, fmt.Errorf("loopback_post callback_url host must be strictly 127.0.0.1 or [::1]")
	}
	portStr := u.Port()
	if portStr == "" {
		return "", 0, fmt.Errorf("loopback_post callback_url must include an explicit ephemeral port")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("loopback_post callback_url port must be between 1 and 65535")
	}
	if u.Path != CallbackPath || (u.RawPath != "" && u.RawPath != CallbackPath) {
		return "", 0, fmt.Errorf("loopback_post callback_url path must be exactly %s", CallbackPath)
	}

	var canonical string
	if host == "::1" {
		canonical = fmt.Sprintf("http://[::1]:%d%s", port, CallbackPath)
	} else {
		canonical = fmt.Sprintf("http://127.0.0.1:%d%s", port, CallbackPath)
	}
	return canonical, port, nil
}

// ValidateDeepLinkCallbackURL strictly requires `hugo://auth/callback`.
func ValidateDeepLinkCallbackURL(raw string) (string, error) {
	if raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		return "", fmt.Errorf("deep_link callback_url must be %s", MobileDeepLinkCallbackURL)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("deep_link callback_url is malformed")
	}
	if u.Scheme != "hugo" || u.Host != "auth" || u.Path != "/callback" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return "", fmt.Errorf("deep_link callback_url must be exactly %s", MobileDeepLinkCallbackURL)
	}
	return MobileDeepLinkCallbackURL, nil
}

func isValidPKCEChallenge(s string) bool {
	if len(s) < 43 || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if !ok {
			return false
		}
	}
	return true
}

func isValidStateKey(s string) bool {
	if len(s) < 16 || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func isValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func containsControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}
