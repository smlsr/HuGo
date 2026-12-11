package ports

import (
	"context"
	"fmt"
	"io"
	"time"
)

// DefaultSignedURLTTL is the default validity window for signed blob upload
// URLs when SignedUploadRequest.TTL is zero or negative.
const DefaultSignedURLTTL = 15 * time.Minute

// ErrDigestMismatch indicates that uploaded or retrieved blob content did not
// match its declared SHA-256 hex digest. It wraps ErrInvalidInput.
var ErrDigestMismatch = fmt.Errorf("%w: blob sha256 digest mismatch", ErrInvalidInput)

// BlobInfo describes a stored, content-addressed blob scoped to an account.
type BlobInfo struct {
	// SHA256 is the lowercase 64-character hex SHA-256 digest of the blob bytes.
	SHA256 string

	// Size is the exact byte length of the blob.
	Size int64

	// ContentType is the MIME type recorded when the blob was stored.
	ContentType string

	// CreatedAt is the UTC timestamp when the blob was first stored for the account.
	CreatedAt time.Time
}

// SignedUploadRequest describes a client request for a pre-signed blob upload URL.
type SignedUploadRequest struct {
	// SHA256 is the expected lowercase 64-character hex SHA-256 digest of the object.
	SHA256 string

	// Size is the expected byte length of the upload (must be >= 0).
	Size int64

	// ContentType is the MIME type for the upload.
	ContentType string

	// TTL overrides DefaultSignedURLTTL when positive.
	TTL time.Duration
}

// SignedURL is the result of Blobs.SignedUploadURL. When Exists is true the
// account already holds the blob, so URL is empty and the caller skips upload.
type SignedURL struct {
	// Exists is true when the account already stores the requested SHA-256 blob.
	Exists bool

	// URL is the pre-signed upload URL, empty when Exists is true.
	URL string

	// Method is the HTTP method required by URL (typically "PUT"), empty when Exists is true.
	Method string

	// Headers contains any HTTP headers the uploader must send with the request.
	Headers map[string]string

	// ExpiresAt is the UTC time at which URL expires.
	ExpiresAt time.Time
}

// IsValidSHA256 reports whether sha is a valid 64-character lowercase hex
// SHA-256 digest.
func IsValidSHA256(sha string) bool {
	if len(sha) != 64 {
		return false
	}
	for i := 0; i < len(sha); i++ {
		c := sha[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// BlobObjectKey returns the canonical object-storage key for an account's blob:
// "accounts/<accountID>/blobs/<sha256>".
func BlobObjectKey(accountID, sha256 string) string {
	return "accounts/" + accountID + "/blobs/" + sha256
}

// Blobs is the content-addressed object storage port keyed by account ID (from
// context via RequireAccount) and lowercase hex SHA-256 digest.
//
// Implementations MUST enforce account isolation on every method:
//   - Missing account in ctx returns ErrMissingAccount.
//   - Get for an unknown or other-account sha256 MUST return a nil reader and
//     ErrNotFound, and MUST NEVER return a nil reader with a nil error.
//   - Exists for another account's sha256 MUST return (false, nil).
//   - SignedUploadURL for an already-stored sha256 in the caller's account
//     returns SignedURL{Exists: true} with an empty URL.
type Blobs interface {
	Put(ctx context.Context, body io.Reader, contentType string) (BlobInfo, error)
	Get(ctx context.Context, sha256 string) (io.ReadCloser, BlobInfo, error)
	SignedUploadURL(ctx context.Context, req SignedUploadRequest) (SignedURL, error)
	Exists(ctx context.Context, sha256 string) (bool, error)
}
