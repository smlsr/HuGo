package core

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
)

const (
	defaultLoginPollInterval = 2 * time.Second
	defaultLoginTimeout      = 5 * time.Minute
	defaultLinkTimeout       = 10 * time.Minute
)

// NewLoginCommand constructs `hugo login`, running a browser-assisted
// device-code flow against the cloud control plane and persisting the issued
// session token into ports.Secrets without ever printing secret material.
func NewLoginCommand(deps *Deps) *cobra.Command {
	var (
		idp          string
		noBrowser    bool
		deviceName   string
		pollInterval time.Duration
		timeout      time.Duration
	)

	cmd := &cobra.Command{
		Use:                "login",
		Short:              "Sign in through the browser using a device-code flow",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &UsageError{Msg: "hugo login: unexpected argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if pollInterval <= 0 {
				return &UsageError{Msg: "hugo login: --poll-interval must be positive"}
			}
			if timeout <= 0 {
				return &UsageError{Msg: "hugo login: --timeout must be positive"}
			}
			return runLogin(cmd.Context(), deps, loginParams{
				idp:          strings.TrimSpace(idp),
				noBrowser:    noBrowser,
				deviceName:   strings.TrimSpace(deviceName),
				pollInterval: pollInterval,
				timeout:      timeout,
			})
		},
	}

	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &UsageError{Msg: "hugo login: invalid flag"}
	})
	cmd.Flags().StringVar(&idp, "idp", "", "Identity provider slug to pre-select")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "Do not attempt to open the browser automatically")
	cmd.Flags().StringVar(&deviceName, "name", "", "Display name for this CLI session (default: hostname)")
	cmd.Flags().DurationVar(&pollInterval, "poll-interval", defaultLoginPollInterval, "Polling interval while waiting for browser approval")
	cmd.Flags().DurationVar(&timeout, "timeout", defaultLoginTimeout, "Maximum time to wait for browser approval")
	return cmd
}

type loginParams struct {
	idp          string
	noBrowser    bool
	deviceName   string
	pollInterval time.Duration
	timeout      time.Duration
}

func runLogin(ctx context.Context, deps *Deps, p loginParams) error {
	target, err := deps.ResolveTarget(true, true)
	if err != nil {
		return err
	}
	client, _, err := deps.NewAPIClient(ctx, target, false)
	if err != nil {
		return err
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return fmt.Errorf("generate ephemeral login key: %w", err)
	}
	pubB64 := base64.RawURLEncoding.EncodeToString(pub)

	name := p.deviceName
	if name == "" {
		name = deps.hostname()
	}

	startBody := gen.StartDeviceLinkJSONRequestBody{
		"kind":       "cli",
		"name":       name,
		"public_key": pubB64,
		"version":    buildinfo.FullVersion(),
	}
	if p.idp != "" {
		startBody["idp"] = p.idp
	}

	startKey := deps.nextIdempotencyKey()
	startResp, err := client.StartDeviceLinkWithResponse(ctx, &gen.StartDeviceLinkParams{
		IdempotencyKey: &startKey,
	}, startBody)
	if err != nil {
		deps.EmitEvent(ctx, "", "", "", "login_start_error")
		return fmt.Errorf("start login: %w", err)
	}
	if startResp.StatusCode() < 200 || startResp.StatusCode() >= 300 {
		deps.EmitEvent(ctx, "", "", "", "login_start_failed")
		return FormatAPIError("login start", startResp.StatusCode(), startResp.Body, nil)
	}

	startFields := decodeJSONMap(startResp.Body)
	deviceCode := firstStringField(startFields, "device_code", "code", "id")
	userCode := firstStringField(startFields, "user_code", "short_code")
	verifyURL := firstStringField(startFields, "verification_url", "verification_uri", "url")
	if deviceCode == "" || verifyURL == "" {
		return errors.New("login start response missing device_code or verification_url")
	}

	if userCode != "" {
		_, _ = fmt.Fprintf(deps.errOut(), "Open %s and enter code: %s\n", verifyURL, userCode)
	} else {
		_, _ = fmt.Fprintf(deps.errOut(), "Open %s to finish signing in.\n", verifyURL)
	}
	if !p.noBrowser {
		if bErr := deps.openBrowser(ctx, verifyURL); bErr != nil {
			_, _ = fmt.Fprintf(deps.errOut(), "Could not open browser automatically; open the URL above manually.\n")
		}
	}

	pollResult, err := pollForApproval(ctx, deps, client, deviceCode, pubB64, priv, p.pollInterval, p.timeout)
	if err != nil {
		deps.EmitEvent(ctx, "", "", "", "login_poll_failed")
		return err
	}

	token := firstStringField(pollResult, "access_token", "token", "session_token", "credential")
	if token == "" {
		return errors.New("login completed without an access token")
	}
	if err := deps.secrets().Put(ctx, SessionTokenSecretRef, token); err != nil {
		return fmt.Errorf("store session token: %w", err)
	}
	if refresh := firstStringField(pollResult, "refresh_token"); refresh != "" {
		if err := deps.secrets().Put(ctx, RefreshTokenSecretRef, refresh); err != nil {
			return fmt.Errorf("store refresh token: %w", err)
		}
	}

	accountID := firstStringField(pollResult, "account_id")
	deviceID := firstStringField(pollResult, "device_id", "id")
	deps.EmitEvent(ctx, accountID, "", "", "login_ok")

	if deps.opts().JSON {
		return WriteJSON(deps.out(), map[string]any{
			"status":     "authenticated",
			"account_id": accountID,
			"device_id":  deviceID,
			"target":     target.BaseURL,
		})
	}
	_, err = fmt.Fprintf(deps.out(), "Signed in to %s\n", target.BaseURL)
	return err
}

// NewLinkCommand constructs `hugo link`, generating an Ed25519 device keypair,
// linking this host to the cloud account through browser approval, and storing
// the private key and issued device credential in ports.Secrets.
func NewLinkCommand(deps *Deps) *cobra.Command {
	var (
		name         string
		kind         string
		noBrowser    bool
		pollInterval time.Duration
		timeout      time.Duration
	)

	cmd := &cobra.Command{
		Use:                "link",
		Short:              "Link this device to your HUGO cloud account",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &UsageError{Msg: "hugo link: unexpected argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			k := strings.TrimSpace(kind)
			if k != "host" && k != "companion" {
				return &UsageError{Msg: "hugo link: --kind must be host or companion"}
			}
			if pollInterval <= 0 {
				return &UsageError{Msg: "hugo link: --poll-interval must be positive"}
			}
			if timeout <= 0 {
				return &UsageError{Msg: "hugo link: --timeout must be positive"}
			}
			return runLink(cmd.Context(), deps, linkParams{
				name:         strings.TrimSpace(name),
				kind:         k,
				noBrowser:    noBrowser,
				pollInterval: pollInterval,
				timeout:      timeout,
			})
		},
	}

	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &UsageError{Msg: "hugo link: invalid flag"}
	})
	cmd.Flags().StringVar(&name, "name", "", "Device name shown in the HUGO console (default: hostname)")
	cmd.Flags().StringVar(&kind, "kind", "host", "Device kind: host or companion")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "Do not attempt to open the browser automatically")
	cmd.Flags().DurationVar(&pollInterval, "poll-interval", defaultLoginPollInterval, "Polling interval while waiting for browser approval")
	cmd.Flags().DurationVar(&timeout, "timeout", defaultLinkTimeout, "Maximum time to wait for browser approval")
	return cmd
}

type linkParams struct {
	name         string
	kind         string
	noBrowser    bool
	pollInterval time.Duration
	timeout      time.Duration
}

func runLink(ctx context.Context, deps *Deps, p linkParams) error {
	target, err := deps.ResolveTarget(true, true)
	if err != nil {
		return err
	}
	client, _, err := deps.NewAPIClient(ctx, target, false)
	if err != nil {
		return err
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return fmt.Errorf("generate device key: %w", err)
	}
	pubB64 := base64.RawURLEncoding.EncodeToString(pub)
	seedB64 := base64.RawURLEncoding.EncodeToString(priv.Seed())
	if err := deps.secrets().Put(ctx, DevicePrivateKeySecretRef, seedB64); err != nil {
		return fmt.Errorf("store device key: %w", err)
	}

	name := p.name
	if name == "" {
		name = deps.hostname()
	}

	startKey := deps.nextIdempotencyKey()
	startResp, err := client.StartDeviceLinkWithResponse(ctx, &gen.StartDeviceLinkParams{
		IdempotencyKey: &startKey,
	}, gen.StartDeviceLinkJSONRequestBody{
		"kind":       p.kind,
		"name":       name,
		"public_key": pubB64,
		"version":    buildinfo.FullVersion(),
	})
	if err != nil {
		deps.EmitEvent(ctx, "", "", "", "link_start_error")
		return fmt.Errorf("start device link: %w", err)
	}
	if startResp.StatusCode() < 200 || startResp.StatusCode() >= 300 {
		deps.EmitEvent(ctx, "", "", "", "link_start_failed")
		return FormatAPIError("device link start", startResp.StatusCode(), startResp.Body, nil)
	}

	startFields := decodeJSONMap(startResp.Body)
	deviceCode := firstStringField(startFields, "device_code", "code", "id")
	userCode := firstStringField(startFields, "user_code", "short_code")
	verifyURL := firstStringField(startFields, "verification_url", "verification_uri", "url")
	if deviceCode == "" || verifyURL == "" {
		return errors.New("device link start response missing device_code or verification_url")
	}

	if userCode != "" {
		_, _ = fmt.Fprintf(deps.errOut(), "Open %s and enter code: %s\n", verifyURL, userCode)
	} else {
		_, _ = fmt.Fprintf(deps.errOut(), "Open %s to approve linking this device.\n", verifyURL)
	}
	if !p.noBrowser {
		if bErr := deps.openBrowser(ctx, verifyURL); bErr != nil {
			_, _ = fmt.Fprintf(deps.errOut(), "Could not open browser automatically; open the URL above manually.\n")
		}
	}

	pollResult, err := pollForApproval(ctx, deps, client, deviceCode, pubB64, priv, p.pollInterval, p.timeout)
	if err != nil {
		deps.EmitEvent(ctx, "", "", "", "link_poll_failed")
		return err
	}

	cred := firstStringField(pollResult, "credential", "device_token", "access_token", "token")
	if cred == "" {
		return errors.New("device link completed without a device credential")
	}
	if err := deps.secrets().Put(ctx, DeviceCredentialSecretRef, cred); err != nil {
		return fmt.Errorf("store device credential: %w", err)
	}

	deviceID := firstStringField(pollResult, "device_id", "id")
	linkedName := firstStringField(pollResult, "name")
	if linkedName == "" {
		linkedName = name
	}
	linkedKind := firstStringField(pollResult, "kind")
	if linkedKind == "" {
		linkedKind = p.kind
	}
	accountID := firstStringField(pollResult, "account_id")
	deps.EmitEvent(ctx, accountID, "", "", "link_ok")

	if deps.opts().JSON {
		return WriteJSON(deps.out(), map[string]any{
			"status":     "linked",
			"id":         deviceID,
			"name":       linkedName,
			"kind":       linkedKind,
			"account_id": accountID,
			"target":     target.BaseURL,
		})
	}
	_, err = fmt.Fprintf(deps.out(), "Linked device %s (%s, id=%s)\n", linkedName, linkedKind, deviceID)
	return err
}

// NewLogoutCommand constructs `hugo logout`, revoking the remote session when
// present and clearing local CLI credentials from ports.Secrets.
func NewLogoutCommand(deps *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:                "logout",
		Short:              "Revoke the current CLI session and clear local credentials",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &UsageError{Msg: "hugo logout: unexpected argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runLogout(cmd.Context(), deps)
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &UsageError{Msg: "hugo logout: invalid flag"}
	})
	return cmd
}

func runLogout(ctx context.Context, deps *Deps) error {
	target, err := deps.ResolveTarget(true, true)
	if err != nil {
		return err
	}

	token := deps.ResolveBearerToken(ctx, target)
	var remoteErr error
	if token != "" {
		client, _, cErr := deps.NewAPIClient(ctx, target, false)
		if cErr != nil {
			return cErr
		}
		body := gen.LogoutJSONRequestBody{}
		if refresh, ok := deps.getSecret(ctx, RefreshTokenSecretRef); ok {
			body["refresh_token"] = refresh
		}
		idemKey := deps.nextIdempotencyKey()
		resp, err := client.LogoutWithResponse(ctx, &gen.LogoutParams{
			IdempotencyKey: &idemKey,
		}, body)
		if err != nil {
			remoteErr = fmt.Errorf("logout request: %w", err)
		} else if resp.StatusCode() >= 300 && resp.StatusCode() != http.StatusUnauthorized {
			remoteErr = FormatAPIError("logout", resp.StatusCode(), resp.Body, nil)
		}
	}

	_ = deps.deleteSecret(ctx, SessionTokenSecretRef)
	_ = deps.deleteSecret(ctx, RefreshTokenSecretRef)

	if remoteErr != nil {
		deps.EmitEvent(ctx, "", "", "", "logout_remote_error")
		return remoteErr
	}
	deps.EmitEvent(ctx, "", "", "", "logout_ok")

	if deps.opts().JSON {
		return WriteJSON(deps.out(), map[string]any{
			"status": "logged_out",
		})
	}
	_, err = fmt.Fprintln(deps.out(), "Logged out.")
	return err
}

func pollForApproval(
	ctx context.Context,
	deps *Deps,
	client *gen.ClientWithResponses,
	deviceCode, pubB64 string,
	priv ed25519.PrivateKey,
	interval, timeout time.Duration,
) (map[string]any, error) {
	clk := deps.clock()
	deadline := clk.Now().Add(timeout)
	proof := base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, []byte(deviceCode)))
	currentInterval := interval

	for {
		idemKey := deps.nextIdempotencyKey()
		resp, err := client.PollDeviceLinkWithResponse(ctx, &gen.PollDeviceLinkParams{
			IdempotencyKey: &idemKey,
		}, gen.PollDeviceLinkJSONRequestBody{
			"device_code": deviceCode,
			"public_key":  pubB64,
			"proof":       proof,
		})
		if err != nil {
			return nil, fmt.Errorf("poll approval: %w", err)
		}

		status := resp.StatusCode()
		fields := decodeJSONMap(resp.Body)
		state := strings.ToLower(firstStringField(fields, "status", "state", "code"))

		if status == http.StatusOK && state != "pending" && state != "authorization_pending" {
			return fields, nil
		}

		if status == http.StatusAccepted || status == http.StatusPreconditionRequired ||
			state == "pending" || state == "authorization_pending" || state == "slow_down" {
			if state == "slow_down" {
				currentInterval += interval
			}
			if !clk.Now().Before(deadline) {
				return nil, errors.New("timed out waiting for browser approval")
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-clk.After(currentInterval):
				continue
			}
		}

		return nil, FormatAPIError("poll approval", status, resp.Body, nil)
	}
}

func decodeJSONMap(body []byte) map[string]any {
	if len(body) == 0 {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return nil
	}
	return m
}

func firstStringField(m map[string]any, keys ...string) string {
	if m == nil {
		return ""
	}
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}
