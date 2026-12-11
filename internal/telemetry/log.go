package telemetry

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"reflect"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"go.opentelemetry.io/otel/attribute"
	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/log/global"
	"go.opentelemetry.io/otel/trace"
)

// RedactedPlaceholder replaces scrubbed values from the never-log list.
const RedactedPlaceholder = "[REDACTED]"

const maxRedactionDepth = 8

var (
	rePEMPrivateKey = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	reBearerToken   = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9\-._~+/]+=*`)
	reBasicAuth     = regexp.MustCompile(`(?i)\bBasic\s+[A-Za-z0-9+/=]{6,}`)
	reJWT           = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{4,}\.eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]*`)
	reSKToken       = regexp.MustCompile(`\bsk-(?:proj-|live-|test-|ant-)?[A-Za-z0-9_\-]{8,}\b`)
	reHugoToken     = regexp.MustCompile(`\bhugo_[A-Za-z0-9_\-]{4,}\b`)
	reGitHubToken   = regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{10,}\b`)
	reSlackToken    = regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9\-]{10,}\b`)
	reGoogleAPIKey  = regexp.MustCompile(`\bAIza[0-9A-Za-z\-_]{20,}\b`)
	reURLCreds      = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^/\s:@]+):([^/\s@]+)@`)
	reInlineSecret  = regexp.MustCompile(`(?i)(["']?)\b((?:[a-z0-9_-]*[_-])?(?:password|passwd|passphrase|pwd|secret|api[_-]?key|apikey|private[_-]?key|signing[_-]?key|credential|credentials|authorization|token))\b(["']?)(\s*[:=]\s*)(?:("(?:\\.|[^"\\])*")|('(?:\\.|[^'\\])*')|([^\s,&;"'}\]]+))`)
	reEmailAddress  = regexp.MustCompile(`\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}\b`)
)

var alwaysRedactedKeys = map[string]struct{}{
	// Tokens & credentials.
	"token":               {},
	"tokens":              {},
	"access_token":        {},
	"refresh_token":       {},
	"id_token":            {},
	"auth_token":          {},
	"bearer_token":        {},
	"session_token":       {},
	"csrf_token":          {},
	"oauth_token":         {},
	"box_token":           {},
	"install_token":       {},
	"hugo_box_token":      {},
	"authorization":       {},
	"proxy_authorization": {},
	"cookie":              {},
	"set_cookie":          {},
	"x_api_key":           {},
	"x_auth_token":        {},
	"x_bf_vk":             {},
	"x_hugo_token":        {},
	// Secrets.
	"secret":          {},
	"secrets":         {},
	"client_secret":   {},
	"webhook_secret":  {},
	"signing_key":     {},
	"private_key":     {},
	"kms_key":         {},
	"encryption_key":  {},
	"api_key":         {},
	"apikey":          {},
	"credential":      {},
	"credentials":     {},
	"admin_key":       {},
	"vapid_private":   {},
	"key_material":    {},
	"master_key":      {},
	"shared_secret":   {},
	"pkce_verifier":   {},
	"code_verifier":   {},
	"bifrost_admin":   {},
	"fcm_credentials": {},
	"apns_key":        {},
	// Passwords.
	"password":         {},
	"passwords":        {},
	"passwd":           {},
	"passphrase":       {},
	"pwd":              {},
	"pin":              {},
	"new_password":     {},
	"old_password":     {},
	"current_password": {},
	"confirm_password": {},
	"db_password":      {},
	// Message and untrusted content.
	"content":           {},
	"message":           {},
	"messages":          {},
	"message_content":   {},
	"message_body":      {},
	"message_text":      {},
	"chat_message":      {},
	"user_message":      {},
	"assistant_message": {},
	"prompt":            {},
	"prompts":           {},
	"completion":        {},
	"completions":       {},
	"page_text":         {},
	"page_content":      {},
	"tool_args":         {},
	"tool_arguments":    {},
	"tool_input":        {},
	"tool_output":       {},
	"tool_result":       {},
	"transcript":        {},
	"file_content":      {},
	"email_body":        {},
	"body_text":         {},
	"body_html":         {},
	"raw_body":          {},
	"llm_input":         {},
	"llm_output":        {},
}

var alwaysRedactedSuffixes = []string{
	"_token",
	"_secret",
	"_password",
	"_passwd",
	"_passphrase",
	"_api_key",
	"_apikey",
	"_private_key",
	"_signing_key",
	"_admin_key",
	"_credential",
	"_credentials",
	"_authorization",
}

var emailKeys = map[string]struct{}{
	"email":           {},
	"e_mail":          {},
	"mail":            {},
	"email_address":   {},
	"mail_address":    {},
	"user_email":      {},
	"actor_email":     {},
	"principal_email": {},
	"login_email":     {},
	"subject_email":   {},
}

var reservedRootLogKeys = map[string]struct{}{
	"ts":       {},
	"time":     {},
	"level":    {},
	"msg":      {},
	"service":  {},
	"version":  {},
	"commit":   {},
	"trace_id": {},
	"span_id":  {},
}

func normalizeKey(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return ""
	}
	runes := []rune(trimmed)
	var b strings.Builder
	b.Grow(len(trimmed) + 4)
	lastUnderscore := false
	for i, r := range runes {
		if r == '-' || r == '.' || r == '/' || r == ' ' || r == '_' {
			if b.Len() > 0 && !lastUnderscore {
				b.WriteByte('_')
				lastUnderscore = true
			}
			continue
		}
		if unicode.IsUpper(r) && b.Len() > 0 && !lastUnderscore {
			prev := runes[i-1]
			nextIsLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextIsLower) {
				b.WriteByte('_')
			}
		}
		b.WriteRune(unicode.ToLower(r))
		lastUnderscore = false
	}
	return strings.TrimRight(b.String(), "_")
}

func isAlwaysRedactedKey(key string) bool {
	nk := normalizeKey(key)
	if nk == "" {
		return false
	}
	if _, ok := alwaysRedactedKeys[nk]; ok {
		return true
	}
	for _, sfx := range alwaysRedactedSuffixes {
		if strings.HasSuffix(nk, sfx) {
			return true
		}
	}
	return false
}

func isEmailKey(key string) bool {
	nk := normalizeKey(key)
	if nk == "" {
		return false
	}
	if _, ok := emailKeys[nk]; ok {
		return true
	}
	return strings.HasSuffix(nk, "_email") || strings.HasSuffix(nk, "_e_mail")
}

// ScrubString redacts tokens, secrets, passwords, URL credentials, and
// optionally email addresses from a string value.
func ScrubString(s string, redactEmails bool) string {
	if s == "" {
		return s
	}
	out := rePEMPrivateKey.ReplaceAllString(s, RedactedPlaceholder)
	out = reBearerToken.ReplaceAllString(out, "Bearer "+RedactedPlaceholder)
	out = reBasicAuth.ReplaceAllString(out, "Basic "+RedactedPlaceholder)
	out = reJWT.ReplaceAllString(out, RedactedPlaceholder)
	out = reSKToken.ReplaceAllString(out, RedactedPlaceholder)
	out = reHugoToken.ReplaceAllString(out, RedactedPlaceholder)
	out = reGitHubToken.ReplaceAllString(out, RedactedPlaceholder)
	out = reSlackToken.ReplaceAllString(out, RedactedPlaceholder)
	out = reGoogleAPIKey.ReplaceAllString(out, RedactedPlaceholder)
	out = reURLCreds.ReplaceAllString(out, "${1}"+RedactedPlaceholder+"@")
	out = reInlineSecret.ReplaceAllStringFunc(out, func(match string) string {
		parts := reInlineSecret.FindStringSubmatch(match)
		if len(parts) < 8 {
			return RedactedPlaceholder
		}
		prefix := parts[1] + parts[2] + parts[3] + parts[4]
		switch {
		case parts[5] != "":
			return prefix + `"` + RedactedPlaceholder + `"`
		case parts[6] != "":
			return prefix + `'` + RedactedPlaceholder + `'`
		default:
			return prefix + RedactedPlaceholder
		}
	})
	if redactEmails {
		out = reEmailAddress.ReplaceAllString(out, RedactedPlaceholder)
	}
	return out
}

var strongAuthRefusalPhrases = []string{
	"auth_refus",
	"auth refus",
	"auth_den",
	"auth den",
	"auth_fail",
	"auth fail",
	"login_refus",
	"login refus",
	"login_den",
	"login den",
	"login_fail",
	"login fail",
	"signin_refus",
	"sign_in_refus",
	"sign-in refus",
	"sso_refus",
	"sso refus",
	"sso_fail",
	"sso fail",
	"invalid_credentials",
	"invalid credentials",
	"invalid_state",
	"unknown_user",
	"unknown user",
	"unknown identity",
	"unverified_email",
	"unverified email",
	"unauthorized",
	"forbidden",
	"access_denied",
	"access denied",
	"authentication failed",
	"authentication refused",
	"authorization denied",
	"link refusal",
	"link refused",
	"no_active_account",
	"bind_race",
}

var authContextTerms = []string{
	"auth", "login", "sso", "signin", "sign_in", "sign-in",
	"credential", "session", "token", "identity", "bind", "oidc", "permission",
}

var refusalTerms = []string{
	"refus", "deny", "denied", "reject", "fail", "invalid",
	"unknown", "revok", "unverified", "401", "403",
}

func messageLooksLikeAuthRefusal(msg string) bool {
	low := strings.ToLower(msg)
	for _, phrase := range strongAuthRefusalPhrases {
		if strings.Contains(low, phrase) {
			return true
		}
	}
	hasAuth := false
	for _, term := range authContextTerms {
		if strings.Contains(low, term) {
			hasAuth = true
			break
		}
	}
	if !hasAuth {
		return false
	}
	for _, term := range refusalTerms {
		if strings.Contains(low, term) {
			return true
		}
	}
	return false
}

func attrLooksLikeAuthRefusal(a slog.Attr, depth int) bool {
	if depth > maxRedactionDepth {
		return false
	}
	nk := normalizeKey(a.Key)
	v := resolveLogValue(a.Value, 0)

	switch v.Kind() {
	case slog.KindGroup:
		for _, child := range v.Group() {
			if attrLooksLikeAuthRefusal(child, depth+1) {
				return true
			}
		}
		return false
	case slog.KindBool:
		return boolAttrLooksLikeAuthRefusal(nk, v.Bool())
	case slog.KindInt64:
		return intAttrLooksLikeAuthRefusal(nk, v.Int64())
	case slog.KindUint64:
		return uintAttrLooksLikeAuthRefusal(nk, v.Uint64())
	case slog.KindString:
		return stringAttrLooksLikeAuthRefusal(nk, v.String())
	case slog.KindAny:
		return anyLooksLikeAuthRefusal(nk, v.Any(), depth+1)
	}
	return false
}

func boolAttrLooksLikeAuthRefusal(nk string, v bool) bool {
	return v && (nk == "auth_refusal" || nk == "auth_denied" || nk == "login_refused")
}

func intAttrLooksLikeAuthRefusal(nk string, v int64) bool {
	return (nk == "status" || nk == "http_status" || nk == "status_code" || nk == "http_response_status_code") &&
		(v == 401 || v == 403)
}

func uintAttrLooksLikeAuthRefusal(nk string, v uint64) bool {
	return (nk == "status" || nk == "http_status" || nk == "status_code" || nk == "http_response_status_code") &&
		(v == 401 || v == 403)
}

func stringAttrLooksLikeAuthRefusal(nk, val string) bool {
	low := strings.ToLower(strings.TrimSpace(val))
	if low == "" {
		return false
	}
	for _, phrase := range strongAuthRefusalPhrases {
		if strings.Contains(low, phrase) {
			return true
		}
	}
	if nk == "outcome" || nk == "result" || nk == "decision" || nk == "code" || nk == "reason" || nk == "event" || nk == "error" || nk == "err" {
		switch low {
		case "deny", "denied", "refuse", "refused", "reject", "rejected", "failed", "failure":
			return true
		}
		return messageLooksLikeAuthRefusal(low)
	}
	return false
}

func isNilReflectValue(rv reflect.Value) bool {
	if !rv.IsValid() {
		return true
	}
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Func, reflect.Map, reflect.Chan, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}

func bytesFromReflect(rv reflect.Value) string {
	n := rv.Len()
	buf := make([]byte, n)
	if rv.Kind() == reflect.Slice && rv.Type().Elem() == reflect.TypeFor[byte]() {
		copy(buf, rv.Bytes())
	} else {
		for i := range n {
			buf[i] = byte(rv.Index(i).Uint())
		}
	}
	return string(buf)
}

func structFieldKey(sf reflect.StructField) string {
	name := sf.Name
	if tag := sf.Tag.Get("json"); tag != "" {
		tagName, _, _ := strings.Cut(tag, ",")
		if tagName == "-" {
			return "-"
		}
		if tagName != "" {
			name = tagName
		}
	}
	return name
}

func anyLooksLikeAuthRefusal(nk string, val any, depth int) bool {
	if val == nil || depth > maxRedactionDepth {
		return false
	}
	rv := reflect.ValueOf(val)
	if isNilReflectValue(rv) {
		return false
	}
	if lv, ok := val.(slog.LogValuer); ok {
		return attrLooksLikeAuthRefusal(slog.Attr{Key: nk, Value: resolveLogValue(lv.LogValue(), 0)}, depth+1)
	}
	switch t := val.(type) {
	case string:
		return stringAttrLooksLikeAuthRefusal(nk, t)
	case []byte:
		return stringAttrLooksLikeAuthRefusal(nk, string(t))
	case time.Time, *time.Time, time.Duration, *time.Duration:
		return false
	case error:
		if stringAttrLooksLikeAuthRefusal(nk, t.Error()) {
			return true
		}
		return scalarLooksLikeAuthRefusal(nk, rv)
	case fmt.Stringer:
		if stringAttrLooksLikeAuthRefusal(nk, t.String()) {
			return true
		}
		return scalarLooksLikeAuthRefusal(nk, rv)
	case map[string]any:
		for k, mv := range t {
			if attrLooksLikeAuthRefusal(slog.Any(k, mv), depth+1) {
				return true
			}
		}
		return false
	case map[string]string:
		for k, mv := range t {
			if stringAttrLooksLikeAuthRefusal(normalizeKey(k), mv) {
				return true
			}
		}
		return false
	case []any:
		for _, elem := range t {
			if anyLooksLikeAuthRefusal(nk, elem, depth+1) {
				return true
			}
		}
		return false
	case []string:
		for _, elem := range t {
			if stringAttrLooksLikeAuthRefusal(nk, elem) {
				return true
			}
		}
		return false
	}

	switch rv.Kind() {
	case reflect.Pointer:
		return anyLooksLikeAuthRefusal(nk, rv.Elem().Interface(), depth+1)
	case reflect.Map:
		iter := rv.MapRange()
		for iter.Next() {
			k := fmt.Sprint(iter.Key().Interface())
			if attrLooksLikeAuthRefusal(slog.Any(k, iter.Value().Interface()), depth+1) {
				return true
			}
		}
	case reflect.Slice, reflect.Array:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			return stringAttrLooksLikeAuthRefusal(nk, bytesFromReflect(rv))
		}
		n := rv.Len()
		for i := range n {
			if anyLooksLikeAuthRefusal(nk, rv.Index(i).Interface(), depth+1) {
				return true
			}
		}
	case reflect.Struct:
		rt := rv.Type()
		for i := range rt.NumField() {
			sf := rt.Field(i)
			if !sf.IsExported() {
				continue
			}
			fieldVal := rv.Field(i).Interface()
			name := structFieldKey(sf)
			if name != "-" && attrLooksLikeAuthRefusal(slog.Any(name, fieldVal), depth+1) {
				return true
			}
			if name != sf.Name && attrLooksLikeAuthRefusal(slog.Any(sf.Name, fieldVal), depth+1) {
				return true
			}
		}
	default:
		return scalarLooksLikeAuthRefusal(nk, rv)
	}
	return false
}

func scalarLooksLikeAuthRefusal(nk string, rv reflect.Value) bool {
	switch rv.Kind() {
	case reflect.String:
		return stringAttrLooksLikeAuthRefusal(nk, rv.String())
	case reflect.Bool:
		return boolAttrLooksLikeAuthRefusal(nk, rv.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return intAttrLooksLikeAuthRefusal(nk, rv.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return uintAttrLooksLikeAuthRefusal(nk, rv.Uint())
	default:
		return false
	}
}

func resolveLogValue(v slog.Value, depth int) slog.Value {
	for v.Kind() == slog.KindLogValuer && depth < maxRedactionDepth {
		if isNilReflectValue(reflect.ValueOf(v.Any())) {
			return slog.AnyValue(nil)
		}
		v = v.Resolve()
		depth++
	}
	return v
}

func slogValueToAny(v slog.Value, depth int) any {
	if depth > maxRedactionDepth {
		return RedactedPlaceholder
	}
	v = resolveLogValue(v, 0)
	switch v.Kind() {
	case slog.KindBool:
		return v.Bool()
	case slog.KindInt64:
		return v.Int64()
	case slog.KindUint64:
		return v.Uint64()
	case slog.KindFloat64:
		return v.Float64()
	case slog.KindString:
		return v.String()
	case slog.KindDuration:
		return v.Duration()
	case slog.KindTime:
		return v.Time()
	case slog.KindGroup:
		group := v.Group()
		out := make(map[string]any, len(group))
		for _, child := range group {
			out[child.Key] = slogValueToAny(child.Value, depth+1)
		}
		return out
	case slog.KindAny:
		return v.Any()
	default:
		return nil
	}
}

func redactAttr(a slog.Attr, redactEmails bool, depth int) slog.Attr {
	if depth > maxRedactionDepth {
		return slog.String(a.Key, RedactedPlaceholder)
	}
	if a.Key != "" {
		if isAlwaysRedactedKey(a.Key) || (redactEmails && isEmailKey(a.Key)) {
			return slog.String(a.Key, RedactedPlaceholder)
		}
	}
	return slog.Attr{
		Key:   a.Key,
		Value: redactValue(a.Value, redactEmails, depth),
	}
}

func redactValue(v slog.Value, redactEmails bool, depth int) slog.Value {
	if depth > maxRedactionDepth {
		return slog.StringValue(RedactedPlaceholder)
	}
	v = resolveLogValue(v, 0)
	switch v.Kind() {
	case slog.KindString:
		return slog.StringValue(ScrubString(v.String(), redactEmails))
	case slog.KindGroup:
		src := v.Group()
		dst := make([]slog.Attr, len(src))
		for i, child := range src {
			dst[i] = redactAttr(child, redactEmails, depth+1)
		}
		return slog.GroupValue(dst...)
	case slog.KindAny:
		return slog.AnyValue(redactAny(v.Any(), redactEmails, depth+1))
	default:
		return v
	}
}

func redactAny(val any, redactEmails bool, depth int) any {
	if val == nil {
		return nil
	}
	if depth > maxRedactionDepth {
		return RedactedPlaceholder
	}
	rv := reflect.ValueOf(val)
	if isNilReflectValue(rv) {
		return nil
	}
	if lv, ok := val.(slog.LogValuer); ok {
		return slogValueToAny(redactValue(lv.LogValue(), redactEmails, depth+1), depth+1)
	}
	switch t := val.(type) {
	case string:
		return ScrubString(t, redactEmails)
	case []byte:
		return ScrubString(string(t), redactEmails)
	case time.Time:
		return t
	case *time.Time:
		return *t
	case time.Duration:
		return t
	case *time.Duration:
		return *t
	case error:
		return ScrubString(t.Error(), redactEmails)
	case fmt.Stringer:
		return ScrubString(t.String(), redactEmails)
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, mv := range t {
			if isAlwaysRedactedKey(k) || (redactEmails && isEmailKey(k)) {
				out[k] = RedactedPlaceholder
				continue
			}
			out[k] = redactAny(mv, redactEmails, depth+1)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(t))
		for k, mv := range t {
			if isAlwaysRedactedKey(k) || (redactEmails && isEmailKey(k)) {
				out[k] = RedactedPlaceholder
				continue
			}
			out[k] = ScrubString(mv, redactEmails)
		}
		return out
	case []string:
		out := make([]string, len(t))
		for i, s := range t {
			out[i] = ScrubString(s, redactEmails)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, elem := range t {
			out[i] = redactAny(elem, redactEmails, depth+1)
		}
		return out
	}

	switch rv.Kind() {
	case reflect.String:
		return ScrubString(rv.String(), redactEmails)
	case reflect.Pointer:
		return redactAny(rv.Elem().Interface(), redactEmails, depth+1)
	case reflect.Map:
		out := make(map[string]any, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			k := fmt.Sprint(iter.Key().Interface())
			if isAlwaysRedactedKey(k) || (redactEmails && isEmailKey(k)) {
				out[k] = RedactedPlaceholder
				continue
			}
			out[k] = redactAny(iter.Value().Interface(), redactEmails, depth+1)
		}
		return out
	case reflect.Slice, reflect.Array:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			return ScrubString(bytesFromReflect(rv), redactEmails)
		}
		n := rv.Len()
		out := make([]any, n)
		for i := range n {
			out[i] = redactAny(rv.Index(i).Interface(), redactEmails, depth+1)
		}
		return out
	case reflect.Struct:
		rt := rv.Type()
		out := make(map[string]any, rt.NumField())
		for i := range rt.NumField() {
			sf := rt.Field(i)
			if !sf.IsExported() {
				continue
			}
			name := structFieldKey(sf)
			if name == "-" {
				continue
			}
			if isAlwaysRedactedKey(name) || isAlwaysRedactedKey(sf.Name) ||
				(redactEmails && (isEmailKey(name) || isEmailKey(sf.Name))) {
				out[name] = RedactedPlaceholder
				continue
			}
			out[name] = redactAny(rv.Field(i).Interface(), redactEmails, depth+1)
		}
		return out
	default:
		return val
	}
}

// LogHandlerOption configures a telemetry slog.Handler.
type LogHandlerOption func(*logHandlerConfig)

type logHandlerConfig struct {
	writer         io.Writer
	level          slog.Leveler
	loggerProvider otellog.LoggerProvider
	disableBridge  bool
}

// WithLogOutput sets the JSON output destination for the slog handler (default os.Stdout).
func WithLogOutput(w io.Writer) LogHandlerOption {
	return func(c *logHandlerConfig) {
		c.writer = w
	}
}

// WithLogMinLevel sets the minimum log level for the slog handler (default slog.LevelInfo).
func WithLogMinLevel(level slog.Leveler) LogHandlerOption {
	return func(c *logHandlerConfig) {
		c.level = level
	}
}

// WithOTelLoggerProvider sets the OpenTelemetry LoggerProvider bridged by the slog handler.
func WithOTelLoggerProvider(lp otellog.LoggerProvider) LogHandlerOption {
	return func(c *logHandlerConfig) {
		c.loggerProvider = lp
	}
}

// WithDisableOTelLogBridge disables forwarding records to the OTel LoggerProvider.
func WithDisableOTelLogBridge() LogHandlerOption {
	return func(c *logHandlerConfig) {
		c.disableBridge = true
	}
}

type handlerFrame struct {
	group string
	attrs []slog.Attr
}

// LogHandler is a structured JSON slog.Handler that stamps required HUGO fields
// (ts, level, msg, service, version, commit, trace_id, span_id) on every line,
// redacts the never-log list recursively, and bridges records to OpenTelemetry logs.
type LogHandler struct {
	service        string
	level          slog.Leveler
	jsonHandler    *slog.JSONHandler
	loggerProvider otellog.LoggerProvider
	disableBridge  bool
	frames         []handlerFrame
}

// NewLogHandler creates a HUGO-compliant slog.Handler for service.
func NewLogHandler(service string, opts ...LogHandlerOption) *LogHandler {
	cfg := logHandlerConfig{
		writer: os.Stdout,
		level:  slog.LevelInfo,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.writer == nil {
		cfg.writer = io.Discard
	}
	if cfg.level == nil {
		cfg.level = slog.LevelInfo
	}
	if strings.TrimSpace(service) == "" {
		service = "hugo-unknown"
	}

	jsonOut := slog.NewJSONHandler(cfg.writer, &slog.HandlerOptions{
		Level: slog.Level(math.MinInt), // Level gating is handled by LogHandler.Enabled.
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == slog.TimeKey {
				t := a.Value.Time().UTC()
				return slog.String("ts", t.Format(time.RFC3339Nano))
			}
			return a
		},
	})

	return &LogHandler{
		service:        service,
		level:          cfg.level,
		jsonHandler:    jsonOut,
		loggerProvider: cfg.loggerProvider,
		disableBridge:  cfg.disableBridge,
	}
}

// NewLogger creates a *slog.Logger backed by NewLogHandler.
func NewLogger(service string, opts ...LogHandlerOption) *slog.Logger {
	return slog.New(NewLogHandler(service, opts...))
}

// Enabled reports whether level meets the configured minimum level.
func (h *LogHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.level.Level()
}

// WithAttrs returns a derived LogHandler carrying attrs.
func (h *LogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	nextFrames := make([]handlerFrame, len(h.frames), len(h.frames)+1)
	copy(nextFrames, h.frames)
	cloned := make([]slog.Attr, len(attrs))
	copy(cloned, attrs)
	nextFrames = append(nextFrames, handlerFrame{attrs: cloned})
	return &LogHandler{
		service:        h.service,
		level:          h.level,
		jsonHandler:    h.jsonHandler,
		loggerProvider: h.loggerProvider,
		disableBridge:  h.disableBridge,
		frames:         nextFrames,
	}
}

// WithGroup returns a derived LogHandler that nests subsequent attributes under name.
func (h *LogHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	nextFrames := make([]handlerFrame, len(h.frames), len(h.frames)+1)
	copy(nextFrames, h.frames)
	nextFrames = append(nextFrames, handlerFrame{group: name})
	return &LogHandler{
		service:        h.service,
		level:          h.level,
		jsonHandler:    h.jsonHandler,
		loggerProvider: h.loggerProvider,
		disableBridge:  h.disableBridge,
		frames:         nextFrames,
	}
}

// Handle formats r as JSON with all required root fields, recursively redacts
// sensitive keys/values, and bridges the scrubbed record to OpenTelemetry logs.
func (h *LogHandler) Handle(ctx context.Context, r slog.Record) error {
	if ctx == nil {
		ctx = context.Background()
	}

	ts := r.Time
	if ts.IsZero() {
		ts = time.Now().UTC()
	} else {
		ts = ts.UTC()
	}

	recordAttrs := make([]slog.Attr, 0, r.NumAttrs())
	r.Attrs(func(a slog.Attr) bool {
		recordAttrs = append(recordAttrs, a)
		return true
	})

	isAuthRefusal := messageLooksLikeAuthRefusal(r.Message)
	if !isAuthRefusal {
		for _, f := range h.frames {
			if f.group != "" && messageLooksLikeAuthRefusal(f.group+" "+r.Message) {
				isAuthRefusal = true
				break
			}
			for _, a := range f.attrs {
				if attrLooksLikeAuthRefusal(a, 0) {
					isAuthRefusal = true
					break
				}
			}
			if isAuthRefusal {
				break
			}
		}
	}
	if !isAuthRefusal {
		for _, a := range recordAttrs {
			if attrLooksLikeAuthRefusal(a, 0) {
				isAuthRefusal = true
				break
			}
		}
	}

	scrubbedMsg := ScrubString(r.Message, isAuthRefusal)

	var traceID, spanID string
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		traceID = sc.TraceID().String()
		spanID = sc.SpanID().String()
	}

	version := buildinfo.FullVersion()
	commit := buildinfo.ShortHash()

	userAttrs := buildGroupedScrubbedAttrs(h.frames, recordAttrs, isAuthRefusal)

	// Build final record for JSON output with authoritative root fields first so
	// required fields are always top-level even after WithGroup.
	outRec := slog.NewRecord(ts, r.Level, scrubbedMsg, r.PC)
	outRec.AddAttrs(
		slog.String("service", h.service),
		slog.String("version", version),
		slog.String("commit", commit),
		slog.String("trace_id", traceID),
		slog.String("span_id", spanID),
	)
	for _, a := range userAttrs {
		if a.Equal(slog.Attr{}) {
			continue
		}
		if _, reserved := reservedRootLogKeys[a.Key]; reserved {
			continue
		}
		outRec.AddAttrs(a)
	}

	jsonErr := h.jsonHandler.Handle(ctx, outRec)

	if !h.disableBridge {
		h.emitOTelLog(ctx, ts, r.Level, scrubbedMsg, version, commit, traceID, spanID, userAttrs)
	}

	return jsonErr
}

func buildGroupedScrubbedAttrs(frames []handlerFrame, recordAttrs []slog.Attr, redactEmails bool) []slog.Attr {
	// Fold frames from innermost to outermost so WithAttrs before WithGroup stay
	// at their original nesting level while WithAttrs after WithGroup nest inside it.
	tail := make([]slog.Attr, 0, len(recordAttrs))
	for _, a := range recordAttrs {
		if a.Equal(slog.Attr{}) {
			continue
		}
		tail = append(tail, redactAttr(a, redactEmails, 0))
	}

	for i := len(frames) - 1; i >= 0; i-- {
		f := frames[i]
		if f.group != "" {
			if len(tail) > 0 {
				if isAlwaysRedactedKey(f.group) || (redactEmails && isEmailKey(f.group)) {
					tail = []slog.Attr{slog.String(f.group, RedactedPlaceholder)}
				} else {
					tail = []slog.Attr{{Key: f.group, Value: slog.GroupValue(tail...)}}
				}
			}
			continue
		}
		if len(f.attrs) > 0 {
			prefix := make([]slog.Attr, 0, len(f.attrs)+len(tail))
			for _, a := range f.attrs {
				if a.Equal(slog.Attr{}) {
					continue
				}
				prefix = append(prefix, redactAttr(a, redactEmails, 0))
			}
			tail = append(prefix, tail...)
		}
	}
	return tail
}

func (h *LogHandler) emitOTelLog(
	ctx context.Context,
	ts time.Time,
	level slog.Level,
	msg string,
	version string,
	commit string,
	traceID string,
	spanID string,
	userAttrs []slog.Attr,
) {
	lp := h.loggerProvider
	if lp == nil {
		lp = global.GetLoggerProvider()
	}
	if lp == nil {
		return
	}

	var rec otellog.Record
	rec.SetTimestamp(ts)
	rec.SetObservedTimestamp(time.Now().UTC())
	rec.SetSeverity(slogLevelToOTel(level))
	rec.SetSeverityText(level.String())
	rec.SetBody(attribute.StringValue(msg))

	kvs := make([]attribute.KeyValue, 0, 5+len(userAttrs))
	kvs = append(kvs,
		attribute.String("service", h.service),
		attribute.String("version", version),
		attribute.String("commit", commit),
		attribute.String("trace_id", traceID),
		attribute.String("span_id", spanID),
	)
	for _, a := range userAttrs {
		if a.Equal(slog.Attr{}) {
			continue
		}
		if _, reserved := reservedRootLogKeys[a.Key]; reserved {
			continue
		}
		kvs = append(kvs, slogAttrToOTelAttr(a, 0))
	}
	rec.AddAttributes(kvs...)

	lp.Logger(InstrumentationName).Emit(ctx, rec)
}

func slogLevelToOTel(level slog.Level) otellog.Severity {
	switch {
	case level < slog.LevelInfo:
		return otellog.SeverityDebug
	case level < slog.LevelWarn:
		return otellog.SeverityInfo
	case level < slog.LevelError:
		return otellog.SeverityWarn
	default:
		return otellog.SeverityError
	}
}

func slogAttrToOTelAttr(a slog.Attr, depth int) attribute.KeyValue {
	return attribute.KeyValue{
		Key:   attribute.Key(a.Key),
		Value: slogValueToOTelValue(a.Value, depth),
	}
}

func slogValueToOTelValue(v slog.Value, depth int) attribute.Value {
	if depth > maxRedactionDepth {
		return attribute.StringValue(RedactedPlaceholder)
	}
	v = resolveLogValue(v, 0)
	switch v.Kind() {
	case slog.KindBool:
		return attribute.BoolValue(v.Bool())
	case slog.KindInt64:
		return attribute.Int64Value(v.Int64())
	case slog.KindUint64:
		return attribute.Int64Value(int64(v.Uint64()))
	case slog.KindFloat64:
		return attribute.Float64Value(v.Float64())
	case slog.KindString:
		return attribute.StringValue(v.String())
	case slog.KindDuration:
		return attribute.Int64Value(v.Duration().Nanoseconds())
	case slog.KindTime:
		return attribute.StringValue(v.Time().UTC().Format(time.RFC3339Nano))
	case slog.KindGroup:
		group := v.Group()
		kvs := make([]attribute.KeyValue, 0, len(group))
		for _, child := range group {
			kvs = append(kvs, slogAttrToOTelAttr(child, depth+1))
		}
		return attribute.MapValue(kvs...)
	case slog.KindAny:
		return anyToOTelValue(v.Any(), depth+1)
	default:
		return attribute.StringValue(v.String())
	}
}

func anyToOTelValue(val any, depth int) attribute.Value {
	if val == nil {
		return attribute.Value{}
	}
	if depth > maxRedactionDepth {
		return attribute.StringValue(RedactedPlaceholder)
	}
	switch t := val.(type) {
	case string:
		return attribute.StringValue(t)
	case bool:
		return attribute.BoolValue(t)
	case int:
		return attribute.IntValue(t)
	case int64:
		return attribute.Int64Value(t)
	case float64:
		return attribute.Float64Value(t)
	case time.Time:
		return attribute.StringValue(t.UTC().Format(time.RFC3339Nano))
	case time.Duration:
		return attribute.Int64Value(t.Nanoseconds())
	case []string:
		return attribute.StringSliceValue(t)
	case []any:
		vals := make([]attribute.Value, len(t))
		for i, elem := range t {
			vals[i] = anyToOTelValue(elem, depth+1)
		}
		return attribute.SliceValue(vals...)
	case map[string]any:
		kvs := make([]attribute.KeyValue, 0, len(t))
		for k, mv := range t {
			kvs = append(kvs, attribute.KeyValue{
				Key:   attribute.Key(k),
				Value: anyToOTelValue(mv, depth+1),
			})
		}
		return attribute.MapValue(kvs...)
	case map[string]string:
		kvs := make([]attribute.KeyValue, 0, len(t))
		for k, mv := range t {
			kvs = append(kvs, attribute.String(k, mv))
		}
		return attribute.MapValue(kvs...)
	default:
		rv := reflect.ValueOf(val)
		if isNilReflectValue(rv) {
			return attribute.Value{}
		}
		switch rv.Kind() {
		case reflect.String:
			return attribute.StringValue(rv.String())
		case reflect.Bool:
			return attribute.BoolValue(rv.Bool())
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			return attribute.Int64Value(rv.Int())
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
			return attribute.Int64Value(int64(rv.Uint()))
		case reflect.Float32, reflect.Float64:
			return attribute.Float64Value(rv.Float())
		default:
			return attribute.StringValue(fmt.Sprint(val))
		}
	}
}
