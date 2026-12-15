package password

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/mail"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	ssooidc "github.com/ttec-digital-humanify/ssokit/oidc"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	authzgrants "github.com/hugo-ai/hugo/internal/authz/grants"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// EnvSignupSecret is the fallback environment variable carrying the signup secret
	// (populated in cloud from GCP Secret Manager `hugo-signup-secret` or set in local tests).
	EnvSignupSecret = "HUGO_SIGNUP_SECRET"

	// EnvSignupSecretGSM optionally overrides the default GSM secret reference (`gsm:hugo-signup-secret`).
	EnvSignupSecretGSM = "HUGO_SIGNUP_SECRET_GSM"

	// GSMSignupSecretID is the canonical GCP Secret Manager secret ID gating public sign-up (`CR-026`).
	GSMSignupSecretID = "hugo-signup-secret"

	// HeaderSignupSecret is the optional HTTP request header fallback carrying the signup secret.
	HeaderSignupSecret = "X-Hugo-Signup-Secret"

	// CodeSignupDisabled is the RFC 7807 problem code returned when no GCP signup secret is configured.
	CodeSignupDisabled = "signup_disabled"

	auditActionSignedUp      = "user_signed_up"
	auditActionInviteClaimed = "user_invite_claimed"
	signupDefaultPlanID      = "free"
	signupGrantedBy          = "signup"
	maxDisplayNameLen        = 128
	maxProfileNameLen        = 80
	maxSignupSecretLen       = 512
)

var (
	// ErrEmailConflict indicates an account with the normalized email already exists.
	ErrEmailConflict = errors.New("password: email already registered")

	// ErrUsernameConflict indicates an account with the normalized username already exists.
	ErrUsernameConflict = errors.New("password: username already taken")

	validUsernameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}[a-z0-9]$`)
	slugCleanRe     = regexp.MustCompile(`[^a-z0-9-]+`)
	userSlugCleanRe = regexp.MustCompile(`[^a-z0-9._-]+`)
)

// SignupInput carries validated, normalized fields for atomic user + personal account provisioning.
type SignupInput struct {
	Email            string
	Username         string
	ExplicitUsername bool
	DisplayName      string
	FirstName        string
	LastName         string
	Age              *int
	PhoneNumber      string
	PasswordHash     string
}

// SignupResult captures the newly provisioned user and personal workspace records.
type SignupResult struct {
	UserID        string
	Email         string
	Username      string
	DisplayName   string
	AccountID     string
	AccountSlug   string
	MembershipID  string
	PlanID        string
	InviteClaimed bool
}

// SignUp implements `POST /api/v1/auth/signup` (`gen.ServerInterface`).
//
// Enforces fail-closed GCP Secret Manager gating (`hugo-signup-secret` /
// `HUGO_SIGNUP_SECRET`), constant-time secret verification, Argon2id password
// hashing, atomic account + Casbin owner grant + audit provisioning, and
// issues an authenticated session (`201 Created`) with an HttpOnly refresh cookie.
func (h *Handler) SignUp(w http.ResponseWriter, r *http.Request, params gen.SignUpParams) {
	ctx := r.Context()
	writeNoStoreHeaders(w)

	if h == nil || h.store == nil || h.sessions == nil {
		kit.WriteError(w, r, ssooidc.ErrProviderUnavailable)
		return
	}

	clientIP := extractClientIP(r, h.trustedProxyCIDRs)
	ipKey := hashRateKey("signup_ip", clientIP)
	ipOK, ipRem := h.ipLimiter.Allow(ipKey)
	w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(ipRem))
	if !ipOK {
		h.logOutcome(ctx, slog.LevelInfo, "", "signup", "rate_limited")
		httpx.ErrorContext(w, ctx, http.StatusTooManyRequests, httpx.CodeRateLimited, httpx.Problem{
			Status: http.StatusTooManyRequests,
			Code:   httpx.CodeRateLimited,
			Detail: "too many sign-up attempts; please try again later",
		})
		return
	}

	// Fail-closed gate: if no GCP Secret / env secret is configured, reject all
	// sign-up calls immediately before decoding or touching the database.
	expectedSecret, configured := h.resolveSignupSecret(ctx)
	if !configured {
		h.logOutcome(ctx, slog.LevelInfo, "", "signup", "signup_disabled")
		httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeSignupDisabled, httpx.Problem{
			Status: http.StatusForbidden,
			Code:   CodeSignupDisabled,
			Detail: "sign-up is disabled",
		})
		return
	}

	var req gen.SignupRequest
	if err := decodeJSONBody(r.Body, &req); err != nil {
		h.logOutcome(ctx, slog.LevelInfo, "", "signup", "invalid_request")
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		return
	}

	suppliedSecret := extractSuppliedSignupSecret(req, params, r)
	if suppliedSecret == "" || len(suppliedSecret) > maxSignupSecretLen ||
		subtle.ConstantTimeCompare([]byte(suppliedSecret), []byte(expectedSecret)) != 1 {
		h.logOutcome(ctx, slog.LevelInfo, "", "signup", "invalid_signup_secret")
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, httpx.Problem{
			Status: http.StatusForbidden,
			Code:   httpx.CodeForbidden,
			Detail: "invalid signup secret",
		})
		return
	}

	email, err := normalizeAndValidateEmail(string(req.Email))
	if err != nil {
		h.logOutcome(ctx, slog.LevelInfo, "", "signup", "validation_failed")
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeValidationFailed, &httpx.FieldError{
			Field:   "/email",
			Message: err.Error(),
		})
		return
	}

	if err := ValidateNewPassword(req.Password); err != nil {
		h.logOutcome(ctx, slog.LevelInfo, "", "signup", "validation_failed")
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeValidationFailed, &httpx.FieldError{
			Field:   "/password",
			Message: err.Error(),
		})
		return
	}

	var username string
	explicitUsername := false
	if req.Username != nil && strings.TrimSpace(*req.Username) != "" {
		explicitUsername = true
		u, uErr := normalizeAndValidateUsername(*req.Username)
		if uErr != nil {
			h.logOutcome(ctx, slog.LevelInfo, "", "signup", "validation_failed")
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeValidationFailed, &httpx.FieldError{
				Field:   "/username",
				Message: uErr.Error(),
			})
			return
		}
		username = u
	}

	displayName := ""
	if req.DisplayName != nil {
		trimmed := strings.TrimSpace(*req.DisplayName)
		if !utf8.ValidString(trimmed) || utf8.RuneCountInString(trimmed) > maxDisplayNameLen {
			h.logOutcome(ctx, slog.LevelInfo, "", "signup", "validation_failed")
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeValidationFailed, &httpx.FieldError{
				Field:   "/displayName",
				Message: "displayName must be valid UTF-8 of at most 128 characters",
			})
			return
		}
		displayName = trimmed
	}

	firstName := ""
	if req.FirstName != nil {
		trimmed := strings.TrimSpace(*req.FirstName)
		if !utf8.ValidString(trimmed) || utf8.RuneCountInString(trimmed) > maxProfileNameLen {
			h.logOutcome(ctx, slog.LevelInfo, "", "signup", "validation_failed")
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeValidationFailed, &httpx.FieldError{
				Field:   "/firstName",
				Message: "firstName must be valid UTF-8 of at most 80 characters",
			})
			return
		}
		firstName = trimmed
	}

	lastName := ""
	if req.LastName != nil {
		trimmed := strings.TrimSpace(*req.LastName)
		if !utf8.ValidString(trimmed) || utf8.RuneCountInString(trimmed) > maxProfileNameLen {
			h.logOutcome(ctx, slog.LevelInfo, "", "signup", "validation_failed")
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeValidationFailed, &httpx.FieldError{
				Field:   "/lastName",
				Message: "lastName must be valid UTF-8 of at most 80 characters",
			})
			return
		}
		lastName = trimmed
	}

	var agePtr *int
	if req.Age != nil {
		if err := corestore.ValidateProfileAge(*req.Age); err != nil {
			h.logOutcome(ctx, slog.LevelInfo, "", "signup", "validation_failed")
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeValidationFailed, &httpx.FieldError{
				Field:   "/age",
				Message: err.Error(),
			})
			return
		}
		v := *req.Age
		agePtr = &v
	}

	phoneNumber := ""
	if req.PhoneNumber != nil && strings.TrimSpace(*req.PhoneNumber) != "" {
		normPhone, phoneErr := corestore.NormalizePhoneNumber(*req.PhoneNumber)
		if phoneErr != nil {
			h.logOutcome(ctx, slog.LevelInfo, "", "signup", "validation_failed")
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeValidationFailed, &httpx.FieldError{
				Field:   "/phoneNumber",
				Message: phoneErr.Error(),
			})
			return
		}
		phoneNumber = normPhone
	}

	emailKey := hashRateKey("signup_email", email)
	emailOK, emailRem := h.idLimiter.Allow(emailKey)
	if emailRem < ipRem {
		w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(emailRem))
	}
	if !emailOK {
		h.logOutcome(ctx, slog.LevelInfo, "", "signup", "rate_limited")
		httpx.ErrorContext(w, ctx, http.StatusTooManyRequests, httpx.CodeRateLimited, httpx.Problem{
			Status: http.StatusTooManyRequests,
			Code:   httpx.CodeRateLimited,
			Detail: "too many sign-up attempts; please try again later",
		})
		return
	}

	passwordHash, err := HashPassword(req.Password)
	if err != nil {
		h.logOutcome(ctx, slog.LevelError, "", "signup", "hash_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "failed to process password",
		})
		return
	}

	res, err := h.store.CreateSignupUser(ctx, SignupInput{
		Email:            email,
		Username:         username,
		ExplicitUsername: explicitUsername,
		DisplayName:      displayName,
		FirstName:        firstName,
		LastName:         lastName,
		Age:              agePtr,
		PhoneNumber:      phoneNumber,
		PasswordHash:     passwordHash,
	}, h.grantSyncer, h.clock.Now())
	if err != nil {
		switch {
		case errors.Is(err, ErrEmailConflict):
			h.logOutcome(ctx, slog.LevelInfo, "", "signup", "email_conflict")
			httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, httpx.Problem{
				Status: http.StatusConflict,
				Code:   httpx.CodeConflict,
				Detail: "an account with that email already exists",
			})
			return
		case errors.Is(err, ErrUsernameConflict):
			h.logOutcome(ctx, slog.LevelInfo, "", "signup", "username_conflict")
			httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, httpx.Problem{
				Status: http.StatusConflict,
				Code:   httpx.CodeConflict,
				Detail: "that username is already taken",
			})
			return
		default:
			h.logOutcome(ctx, slog.LevelError, "", "signup", "create_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
				Status: http.StatusInternalServerError,
				Code:   httpx.CodeInternal,
				Detail: "failed to create account",
			})
			return
		}
	}

	if h.grantSyncer != nil {
		_ = h.grantSyncer.Notify(ctx)
	}

	sess, err := h.sessions.IssueSession(ctx, authweb.AccountIdentity{
		MembershipID: res.MembershipID,
		AccountID:    res.AccountID,
		AccountSlug:  res.AccountSlug,
		UserID:       res.UserID,
		Email:        res.Email,
		DisplayName:  res.DisplayName,
	})
	if err != nil {
		h.logOutcome(ctx, slog.LevelError, res.AccountID, "signup", "session_issue_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "account created but failed to issue session",
		})
		return
	}

	setRefreshCookie(w, r, derefString(sess.RefreshToken), authweb.DefaultRefreshTTL)
	h.logOutcome(ctx, slog.LevelInfo, res.AccountID, "signup", "account_created")
	_ = httpx.WriteJSON(w, http.StatusCreated, sess)
}

func (h *Handler) resolveSignupSecret(ctx context.Context) (string, bool) {
	if h == nil {
		return "", false
	}

	// 1. Explicit GSM reference override (`HUGO_SIGNUP_SECRET_GSM`) fails closed
	// when set: never silently falls back to another secret source, and rejects
	// non-`gsm:` schemes.
	if h.lookupEnv != nil {
		if rawRef, ok := h.lookupEnv(EnvSignupSecretGSM); ok {
			ref := strings.TrimSpace(rawRef)
			if ref != "" {
				if h.secrets == nil {
					return "", false
				}
				if strings.Contains(ref, ":") {
					if !strings.HasPrefix(strings.ToLower(ref), "gsm:") {
						return "", false
					}
				} else {
					ref = "gsm:" + ref
				}
				val, err := h.secrets.Get(ctx, ref)
				if err != nil {
					return "", false
				}
				return usableSignupSecret(val)
			}
		}
	}

	// 2. Dynamic GCP Secret Manager lookup (`gsm:hugo-signup-secret`) when a
	// Secrets store is wired (cloud GKE Workload Identity or test fake).
	if h.secrets != nil {
		refs := []string{"gsm:" + GSMSignupSecretID}
		if proj := strings.TrimSpace(h.gcpProject); proj != "" {
			refs = append(refs, fmt.Sprintf("gsm:projects/%s/secrets/%s/versions/latest", proj, GSMSignupSecretID))
		}
		for _, ref := range refs {
			if val, err := h.secrets.Get(ctx, ref); err == nil {
				if secret, ok := usableSignupSecret(val); ok {
					return secret, true
				}
			}
		}
	}

	// 3. Fallback to `HUGO_SIGNUP_SECRET` env var (populated from GSM into the
	// optional K8s secret or local dev/test env). Empty/whitespace/placeholder
	// values and unresolved secret references (`gsm:`, `env:`, `keychain:`)
	// never enable sign-up.
	if h.lookupEnv != nil {
		if val, ok := h.lookupEnv(EnvSignupSecret); ok {
			trimmed := strings.TrimSpace(val)
			if hasSecretRefPrefix(strings.ToLower(trimmed)) {
				if h.secrets == nil {
					return "", false
				}
				scheme, key, _ := strings.Cut(trimmed, ":")
				parsed, err := ports.ParseSecretRef(strings.ToLower(scheme) + ":" + key)
				if err != nil || (parsed.Scheme == ports.SecretSchemeEnv && parsed.Key == EnvSignupSecret) {
					return "", false
				}
				resolved, err := h.secrets.Get(ctx, parsed.String())
				if err != nil {
					return "", false
				}
				return usableSignupSecret(resolved)
			}
			return usableSignupSecret(trimmed)
		}
	}

	return "", false
}

func hasSecretRefPrefix(lower string) bool {
	return strings.HasPrefix(lower, "gsm:") ||
		strings.HasPrefix(lower, "env:") ||
		strings.HasPrefix(lower, "keychain:")
}

func usableSignupSecret(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !utf8.ValidString(trimmed) {
		return "", false
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "__generate") || hasSecretRefPrefix(lower) {
		return "", false
	}
	switch lower {
	case "placeholder", "changeme", "replace-me", "todo", "your-signup-secret":
		return "", false
	}
	return trimmed, true
}

func extractSuppliedSignupSecret(req gen.SignupRequest, params gen.SignUpParams, r *http.Request) string {
	if req.SignupSecret != nil {
		if v := strings.TrimSpace(*req.SignupSecret); v != "" {
			return v
		}
	}
	if params.XHugoSignupSecret != nil {
		if v := strings.TrimSpace(*params.XHugoSignupSecret); v != "" {
			return v
		}
	}
	if r != nil {
		if v := strings.TrimSpace(r.Header.Get(HeaderSignupSecret)); v != "" {
			return v
		}
	}
	return ""
}

func normalizeAndValidateEmail(raw string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" || len(trimmed) > maxIdentifierLen || !utf8.ValidString(trimmed) {
		return "", errors.New("valid email address is required")
	}
	if strings.ContainsAny(trimmed, " \t\r\n<>") {
		return "", errors.New("valid email address is required")
	}
	addr, err := mail.ParseAddress(trimmed)
	if err != nil || !strings.EqualFold(addr.Address, trimmed) {
		return "", errors.New("valid email address is required")
	}
	local, domain, ok := strings.Cut(trimmed, "@")
	if !ok || local == "" || domain == "" || !strings.Contains(domain, ".") ||
		strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") || strings.Contains(domain, "..") {
		return "", errors.New("valid email address is required")
	}
	return trimmed, nil
}

func normalizeAndValidateUsername(raw string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if !utf8.ValidString(trimmed) || !validUsernameRe.MatchString(trimmed) {
		return "", errors.New("username must be 2 to 64 lowercase letters, digits, '.', '_' or '-' starting and ending with a letter or digit")
	}
	return trimmed, nil
}

func deriveBaseUsername(email string) string {
	local, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(email)), "@")
	cleaned := userSlugCleanRe.ReplaceAllString(local, "-")
	cleaned = strings.Trim(cleaned, "._-")
	if len(cleaned) > 48 {
		cleaned = strings.TrimRight(cleaned[:48], "._-")
	}
	if len(cleaned) < 2 {
		cleaned = "user"
	}
	return cleaned
}

func deriveDisplayName(email, username string) string {
	if strings.TrimSpace(username) != "" {
		return username
	}
	local, _, _ := strings.Cut(strings.TrimSpace(email), "@")
	if local != "" {
		return local
	}
	return "HuGo User"
}

func personalAccountSlug(email, accountID string) string {
	local, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(email)), "@")
	base := slugCleanRe.ReplaceAllString(local, "-")
	base = strings.Trim(base, "-")
	if base == "" {
		base = "workspace"
	}
	if len(base) > 36 {
		base = strings.TrimRight(base[:36], "-")
	}
	suffix := strings.ToLower(accountID)
	if len(suffix) > 8 {
		suffix = suffix[len(suffix)-8:]
	}
	return base + "-" + suffix
}

func isUniqueConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "duplicate key") ||
		strings.Contains(msg, "sqlstate 23505")
}

// CreateSignupUser atomically provisions a new password-authenticated user,
// personal workspace account, membership, owner grant (synced to Casbin),
// Argon2id credential, and hash-chained audit event.
func (s *Store) CreateSignupUser(
	ctx context.Context,
	in SignupInput,
	grantSyncer *authzgrants.Syncer,
	now time.Time,
) (SignupResult, error) {
	if s == nil || s.db == nil {
		return SignupResult{}, errors.New("password: store is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !s.isPostgres {
		s.sqliteMu.Lock()
		defer s.sqliteMu.Unlock()
	}

	ts := now.UTC().Truncate(time.Microsecond)
	userID := corestore.NewULID()
	accountID := corestore.NewULID()
	membershipID := corestore.NewULID()
	grantID := corestore.NewULID()

	var result SignupResult
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if s.isPostgres {
			if err := tx.Exec(
				"SELECT pg_advisory_xact_lock(hashtextextended(?, 0))",
				"hugo:signup:email:"+in.Email,
			).Error; err != nil {
				return fmt.Errorf("password: signup advisory lock: %w", err)
			}
		}

		// 1. Check existing email (case-insensitive). Allow claiming a pending
		//    email-tracked INVITED user (`CR-049`, `D-110`), overriding global
		//    default signup plan with the invite's explicit `plan_id`.
		type existingUserRow struct {
			ID          string  `gorm:"column:id"`
			Status      string  `gorm:"column:status"`
			DisplayName *string `gorm:"column:display_name"`
		}
		var existingUser existingUserRow
		findErr := tx.Table("users").
			Select("id, status, display_name").
			Where("LOWER(email) = ?", in.Email).
			Take(&existingUser).Error

		var claimedInvite *corestore.UserInvite
		planID := signupDefaultPlanID
		switch {
		case findErr == nil:
			if !strings.EqualFold(strings.TrimSpace(existingUser.Status), corestore.UserStatusInvited) {
				return ErrEmailConflict
			}
			inv, foundInv, invErr := corestore.LookupPendingInviteByEmailTx(tx, in.Email)
			if invErr != nil {
				return fmt.Errorf("password: lookup pending invite: %w", invErr)
			}
			if !foundInv || inv == nil {
				return ErrEmailConflict
			}
			userID = strings.TrimSpace(existingUser.ID)
			claimedInvite = inv
			if p := strings.ToLower(strings.TrimSpace(inv.PlanID)); p != "" {
				planID = p
			}
		case errors.Is(findErr, gorm.ErrRecordNotFound):
			planID = corestore.ResolveDefaultSignupPlanIDTx(tx)
		default:
			return fmt.Errorf("password: check email uniqueness: %w", findErr)
		}

		// 2. Resolve username: lock username namespace for both explicit and
		// derived usernames (strict disjoint order: email -> username) so
		// concurrent sign-ups never race on the unique username index.
		usernameLockKey := in.Username
		if !in.ExplicitUsername {
			usernameLockKey = deriveBaseUsername(in.Email)
		}
		if s.isPostgres && usernameLockKey != "" {
			if err := tx.Exec(
				"SELECT pg_advisory_xact_lock(hashtextextended(?, 0))",
				"hugo:signup:username:"+usernameLockKey,
			).Error; err != nil {
				return fmt.Errorf("password: signup username advisory lock: %w", err)
			}
		}

		chosenUsername := in.Username
		if in.ExplicitUsername {
			var userCount int64
			if err := tx.Table(credentialsTable).Where("LOWER(username) = ?", chosenUsername).Count(&userCount).Error; err != nil {
				return fmt.Errorf("password: check username uniqueness: %w", err)
			}
			if userCount > 0 {
				return ErrUsernameConflict
			}
		} else {
			base := usernameLockKey
			chosenUsername = base
			for attempt := 0; attempt < 5; attempt++ {
				var cnt int64
				if err := tx.Table(credentialsTable).Where("LOWER(username) = ?", chosenUsername).Count(&cnt).Error; err != nil {
					return fmt.Errorf("password: check derived username: %w", err)
				}
				if cnt == 0 {
					break
				}
				suffixSrc := userID
				if attempt > 0 {
					suffixSrc = corestore.NewULID()
				}
				suffix := strings.ToLower(suffixSrc)
				if len(suffix) > 6 {
					suffix = suffix[len(suffix)-6:]
				}
				chosenUsername = base + "-" + suffix
			}
		}

		displayName := in.DisplayName
		if displayName == "" && existingUser.DisplayName != nil {
			displayName = strings.TrimSpace(*existingUser.DisplayName)
		}
		if displayName == "" && in.FirstName != "" {
			displayName = strings.TrimSpace(in.FirstName + " " + in.LastName)
		}
		if displayName == "" {
			displayName = deriveDisplayName(in.Email, chosenUsername)
		}

		hasProfileCols := corestore.HasColumn(tx, "users", "first_name")

		// 3. Insert or activate user row.
		if claimedInvite != nil {
			updates := map[string]any{
				"display_name": displayName,
				"auth_type":    passwordIDPMarker,
				"status":       corestore.UserStatusActive,
			}
			if hasProfileCols {
				if in.FirstName != "" {
					updates["first_name"] = in.FirstName
				}
				if in.LastName != "" {
					updates["last_name"] = in.LastName
				}
				if in.Age != nil {
					updates["age"] = *in.Age
				}
				if in.PhoneNumber != "" {
					updates["phone_number"] = in.PhoneNumber
				}
			}
			if corestore.HasColumn(tx, "users", "updated_at") {
				updates["updated_at"] = ts
			}
			res := tx.Table("users").
				Where("id = ? AND LOWER(status) = ?", userID, corestore.UserStatusInvited).
				Updates(updates)
			if res.Error != nil {
				return fmt.Errorf("password: activate invited user: %w", res.Error)
			}
			if res.RowsAffected == 0 {
				return ErrEmailConflict
			}
		} else {
			userRow := map[string]any{
				"id":           userID,
				"email":        in.Email,
				"display_name": displayName,
				"auth_type":    passwordIDPMarker,
				"status":       corestore.UserStatusActive,
				"created_at":   ts,
			}
			if hasProfileCols {
				if in.FirstName != "" {
					userRow["first_name"] = in.FirstName
				}
				if in.LastName != "" {
					userRow["last_name"] = in.LastName
				}
				if in.Age != nil {
					userRow["age"] = *in.Age
				}
				if in.PhoneNumber != "" {
					userRow["phone_number"] = in.PhoneNumber
				}
			}
			if err := tx.Table("users").Create(userRow).Error; err != nil {
				if isUniqueConstraintErr(err) {
					return ErrEmailConflict
				}
				return fmt.Errorf("password: insert signup user: %w", err)
			}
		}

		// 4. Insert personal account with resolved plan (invite override > onboarding default > free).
		acctSlug := personalAccountSlug(in.Email, accountID)
		acctName := displayName + "'s Workspace"
		acct := corestore.Account{
			ID:        accountID,
			Name:      acctName,
			Slug:      acctSlug,
			PlanID:    planID,
			CreatedAt: ts,
		}
		if err := tx.Create(&acct).Error; err != nil {
			return fmt.Errorf("password: insert signup account: %w", err)
		}

		// 5. Insert membership.
		mem := corestore.Membership{
			ID:        membershipID,
			AccountID: accountID,
			UserID:    userID,
			CreatedAt: ts,
		}
		if err := tx.Create(&mem).Error; err != nil {
			return fmt.Errorf("password: insert signup membership: %w", err)
		}

		// 6. Insert owner grant and sync Casbin `g` row when casbin_rule exists.
		grant := corestore.Grant{
			ID:        grantID,
			AccountID: accountID,
			UserID:    userID,
			Role:      "owner",
			ScopeType: authzgrants.ScopeTypeAccount,
			ScopeID:   accountID,
			GrantedBy: signupGrantedBy,
			CreatedAt: ts,
		}
		hasCasbin, tblErr := hasTable(tx, s.isPostgres, "casbin_rule")
		if tblErr != nil {
			return tblErr
		}
		if hasCasbin && grantSyncer != nil {
			if _, err := grantSyncer.Apply(tx, authzgrants.Change{
				Grant:  grant,
				Action: authzgrants.ActionGrant,
			}); err != nil {
				return fmt.Errorf("password: apply signup owner grant: %w", err)
			}
		} else {
			if err := tx.Create(&grant).Error; err != nil {
				return fmt.Errorf("password: insert signup owner grant: %w", err)
			}
		}

		// 7. Insert Argon2id password credential.
		uname := chosenUsername
		cred := Credential{
			UserID:             userID,
			Username:           &uname,
			PasswordHash:       in.PasswordHash,
			MustChangePassword: false,
			CreatedAt:          ts,
			UpdatedAt:          ts,
		}
		if err := tx.Table(credentialsTable).Create(&cred).Error; err != nil {
			if isUniqueConstraintErr(err) {
				return ErrUsernameConflict
			}
			return fmt.Errorf("password: insert signup credential: %w", err)
		}

		if claimedInvite != nil {
			if err := corestore.MarkInviteClaimedTx(tx, claimedInvite.ID, userID, ts); err != nil {
				return err
			}
		}

		// 8. Append hash-chained audit event when audit_events exists.
		hasAudit, auditTblErr := hasTable(tx, s.isPostgres, "audit_events")
		if auditTblErr != nil {
			return auditTblErr
		}
		if hasAudit {
			action := auditActionSignedUp
			if claimedInvite != nil {
				action = auditActionInviteClaimed
			}
			if err := s.appendAuditActionTx(tx, accountID, "user:"+userID, userID, action, ts); err != nil {
				return err
			}
		}

		result = SignupResult{
			UserID:        userID,
			Email:         in.Email,
			Username:      chosenUsername,
			DisplayName:   displayName,
			AccountID:     accountID,
			AccountSlug:   acctSlug,
			MembershipID:  membershipID,
			PlanID:        planID,
			InviteClaimed: claimedInvite != nil,
		}
		return nil
	})
	if err != nil {
		return SignupResult{}, err
	}
	return result, nil
}
