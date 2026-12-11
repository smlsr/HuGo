package httpx

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultLimit is the default page size when no limit query parameter is
	// supplied, matching api/openapi/hugo.v1.yaml and ports.DefaultPageLimit.
	DefaultLimit = ports.DefaultPageLimit

	// MaxLimit is the upper bound enforced on page size, matching
	// api/openapi/hugo.v1.yaml and ports.MaxPageLimit.
	MaxLimit = ports.MaxPageLimit

	// MaxCursorLength bounds accepted opaque cursor query tokens.
	MaxCursorLength = 1024

	// QueryParamCursor is the query parameter carrying the opaque page cursor.
	QueryParamCursor = "cursor"

	// QueryParamLimit is the query parameter carrying the requested page size.
	QueryParamLimit = "limit"

	// HeaderLink is the RFC 8288 response header used for pagination links.
	HeaderLink = "Link"
)

var (
	// ErrInvalidCursor indicates a malformed or invalid opaque pagination cursor.
	// It wraps ports.ErrInvalidInput and maps to 400 invalid_cursor via MapError.
	ErrInvalidCursor = fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)

	// ErrInvalidLimit indicates a non-integer or non-positive limit parameter.
	// It wraps ports.ErrInvalidInput and maps to 400 invalid_limit via MapError.
	ErrInvalidLimit = fmt.Errorf("%w: invalid limit", ports.ErrInvalidInput)
)

// PageParams holds parsed, validated pagination query parameters.
type PageParams struct {
	// Cursor is the validated opaque cursor token passed by the client (or "").
	Cursor string

	// Limit is the effective page size clamped to [1, MaxLimit].
	Limit int
}

// ListOpts converts PageParams into ports.ListOpts for repository List calls.
func (p PageParams) ListOpts(filter map[string]string) ports.ListOpts {
	return ports.ListOpts{
		Cursor: p.Cursor,
		Limit:  NormalizeLimit(p.Limit),
		Filter: filter,
	}
}

// EncodeCursor encodes a non-empty cursor payload into an unpadded base64url
// opaque cursor string compatible with pkg/ports/core/fakes.MemoryRepo.
// Encoding an empty string returns "".
func EncodeCursor(raw string) string {
	if raw == "" {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// DecodeCursor validates and decodes an unpadded base64url opaque cursor token.
// Malformed, empty, non-UTF-8, padded, or oversized cursors return ErrInvalidCursor.
func DecodeCursor(token string) (string, error) {
	b, err := decodeCursorBytes(token)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(b) {
		return "", ErrInvalidCursor
	}
	return string(b), nil
}

// ValidateCursor verifies that token is a well-formed non-empty opaque cursor.
func ValidateCursor(token string) error {
	_, err := DecodeCursor(token)
	return err
}

// EncodeCursorJSON marshals v to JSON and encodes it as an unpadded base64url
// opaque cursor token for composite keyset pagination.
func EncodeCursorJSON[T any](v T) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// DecodeCursorJSON validates token and decodes its JSON payload into T,
// rejecting unknown fields or trailing tokens with ErrInvalidCursor.
func DecodeCursorJSON[T any](token string) (T, error) {
	var zero T
	b, err := decodeCursorBytes(token)
	if err != nil {
		return zero, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var out T
	if err := dec.Decode(&out); err != nil {
		return zero, ErrInvalidCursor
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return zero, ErrInvalidCursor
	}
	return out, nil
}

func decodeCursorBytes(token string) ([]byte, error) {
	if token == "" || len(token) > MaxCursorLength {
		return nil, ErrInvalidCursor
	}
	if strings.ContainsAny(token, " \t\r\n=") {
		return nil, ErrInvalidCursor
	}
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(b) == 0 {
		return nil, ErrInvalidCursor
	}
	return b, nil
}

// ClampLimit bounds limit to [1, maxLimit], returning defaultLimit when limit <= 0.
// Non-positive defaultLimit or maxLimit fall back to DefaultLimit / MaxLimit.
func ClampLimit(limit, defaultLimit, maxLimit int) int {
	if defaultLimit <= 0 {
		defaultLimit = DefaultLimit
	}
	if maxLimit <= 0 {
		maxLimit = MaxLimit
	}
	if defaultLimit > maxLimit {
		defaultLimit = maxLimit
	}
	if limit <= 0 {
		return defaultLimit
	}
	if limit > maxLimit {
		return maxLimit
	}
	return limit
}

// NormalizeLimit clamps limit using DefaultLimit (50) and MaxLimit (200).
func NormalizeLimit(limit int) int {
	return ClampLimit(limit, DefaultLimit, MaxLimit)
}

// ParsePageParams parses and validates the `cursor` and `limit` query
// parameters from r using OpenAPI defaults (default 50, max 200).
func ParsePageParams(r *http.Request) (PageParams, error) {
	return ParsePageParamsWithBounds(r, DefaultLimit, MaxLimit)
}

// ParsePageParamsWithBounds parses and validates `cursor` and `limit` query
// parameters using caller-specified defaultLimit and maxLimit bounds.
// Values above maxLimit are clamped to maxLimit; non-integer or <= 0 explicit
// limit values return ErrInvalidLimit; malformed cursors return ErrInvalidCursor.
func ParsePageParamsWithBounds(r *http.Request, defaultLimit, maxLimit int) (PageParams, error) {
	if defaultLimit <= 0 {
		defaultLimit = DefaultLimit
	}
	if maxLimit <= 0 {
		maxLimit = MaxLimit
	}
	if defaultLimit > maxLimit {
		defaultLimit = maxLimit
	}

	if r == nil || r.URL == nil {
		return PageParams{Limit: defaultLimit}, nil
	}

	q := r.URL.Query()

	cursor := q.Get(QueryParamCursor)
	if cursor != "" {
		if err := ValidateCursor(cursor); err != nil {
			return PageParams{}, err
		}
	}

	limit := defaultLimit
	if q.Has(QueryParamLimit) {
		rawLimit := strings.TrimSpace(q.Get(QueryParamLimit))
		if rawLimit != "" {
			parsed, err := strconv.Atoi(rawLimit)
			if err != nil || parsed < 1 {
				return PageParams{}, ErrInvalidLimit
			}
			limit = ClampLimit(parsed, defaultLimit, maxLimit)
		}
	}

	return PageParams{
		Cursor: cursor,
		Limit:  limit,
	}, nil
}

// FormatNextLink constructs an RFC 8288 `Link` header value for the next page
// (`<nextURL>; rel="next"`), preserving u's path and other query parameters
// while replacing `cursor` with nextCursor. Returns "" when u is nil or
// nextCursor is empty.
func FormatNextLink(u *url.URL, nextCursor string) string {
	if u == nil || nextCursor == "" {
		return ""
	}
	nextURL := *u
	q := nextURL.Query()
	q.Set(QueryParamCursor, nextCursor)
	nextURL.RawQuery = q.Encode()
	nextURL.Fragment = ""
	return fmt.Sprintf("<%s>; rel=\"next\"", nextURL.String())
}

// WriteNextLink writes the RFC 8288 `Link: <...>; rel="next"` response header
// onto w when nextCursor is non-empty. When nextCursor is empty it is a no-op.
func WriteNextLink(w http.ResponseWriter, r *http.Request, nextCursor string) {
	if w == nil || r == nil || nextCursor == "" {
		return
	}
	if link := FormatNextLink(r.URL, nextCursor); link != "" {
		w.Header().Set(HeaderLink, link)
	}
}
