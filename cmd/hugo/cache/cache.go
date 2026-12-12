// Package cache implements the `hugo cache` CLI subcommands
// (`status`, `clear`, `pin`, `unpin`, `set-cap`) for CR-009 local cache quota
// inspection and management (CAP-STORAGE-CORE).
package cache

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/core"
	cachemanager "github.com/hugo-ai/hugo/internal/cache/manager"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// NewCommand constructs `hugo cache` with `status`, `clear`, `pin`, `unpin`, and `set-cap`.
func NewCommand(deps *core.Deps) *cobra.Command {
	cacheCmd := &cobra.Command{
		Use:                "cache",
		Short:              "Inspect and manage local cache quota and storage tiering",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo cache: unknown subcommand (valid: status, clear, pin, unpin, set-cap)"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	cacheCmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo cache: invalid flag"}
	})

	cacheCmd.AddCommand(
		newStatusCommand(deps),
		newClearCommand(deps),
		newPinCommand(deps),
		newUnpinCommand(deps),
		newSetCapCommand(deps),
	)
	return cacheCmd
}

func newStatusCommand(deps *core.Deps) *cobra.Command {
	var deviceID string
	cmd := &cobra.Command{
		Use:                "status",
		Short:              "Show storage tiering summary and local cache quota usage",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo cache status: unexpected argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			target, err := deps.ResolveTarget(true, false)
			if err != nil {
				return err
			}
			client, _, err := deps.NewAPIClient(cmd.Context(), target, false)
			if err != nil {
				return err
			}
			params := &gen.GetStorageSummaryParams{}
			if d := strings.TrimSpace(deviceID); d != "" {
				params.DeviceId = &d
			}

			resp, err := client.GetStorageSummaryWithResponse(cmd.Context(), params)
			if err != nil {
				deps.EmitEvent(cmd.Context(), "", "", "", "cache_status_error")
				return fmt.Errorf("cache status: %w", err)
			}
			if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
				deps.EmitEvent(cmd.Context(), "", "", "", "cache_status_failed")
				return core.FormatAPIError("cache status", resp.StatusCode(), resp.Body, nil)
			}
			deps.EmitEvent(cmd.Context(), "", "", "", "cache_status_ok")

			sum := resp.JSON200
			if isJSON(deps) {
				return core.WriteJSON(deps.Stdout, sum)
			}
			return renderSummaryTable(deps, sum)
		},
	}
	cmd.Flags().StringVar(&deviceID, "device", "", "Optional device ULID to inspect")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo cache status: invalid flag"}
	})
	return cmd
}

func newClearCommand(deps *core.Deps) *cobra.Command {
	var (
		deviceID   string
		categories []string
	)
	cmd := &cobra.Command{
		Use:                "clear",
		Short:              "Clear evictable local cache while preserving pinned items and browser auth profiles",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo cache clear: unexpected argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			var normalizedCats []string
			for _, raw := range categories {
				cat := prodcap.StorageCategory(strings.TrimSpace(raw))
				if err := cachemanager.ValidateCategory(cat); err != nil {
					if errors.Is(err, prodcap.ErrProtectedCategory) {
						return &core.UsageError{Msg: "hugo cache clear: browser_auth_profiles is strictly protected and cannot be cleared"}
					}
					return &core.UsageError{Msg: telemetry.ScrubString("hugo cache clear: invalid --category (valid: artifacts, recordings, browser_cache, skill_venvs, offline_db, logs_temp)", true)}
				}
				normalizedCats = append(normalizedCats, string(cat))
			}

			target, err := deps.ResolveTarget(true, false)
			if err != nil {
				return err
			}
			client, _, err := deps.NewAPIClient(cmd.Context(), target, false)
			if err != nil {
				return err
			}

			body := gen.ClearLocalCacheJSONRequestBody{}
			if d := strings.TrimSpace(deviceID); d != "" {
				body.DeviceId = &d
			}
			if len(normalizedCats) > 0 {
				body.Categories = &normalizedCats
			}

			resp, err := client.ClearLocalCacheWithResponse(cmd.Context(), &gen.ClearLocalCacheParams{}, body)
			if err != nil {
				deps.EmitEvent(cmd.Context(), "", "", "", "cache_clear_error")
				return fmt.Errorf("cache clear: %w", err)
			}
			if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
				deps.EmitEvent(cmd.Context(), "", "", "", "cache_clear_failed")
				return core.FormatAPIError("cache clear", resp.StatusCode(), resp.Body, nil)
			}
			deps.EmitEvent(cmd.Context(), "", "", "", "cache_clear_ok")

			res := resp.JSON200
			if isJSON(deps) {
				return core.WriteJSON(deps.Stdout, res)
			}
			return renderClearTable(deps, res)
		},
	}
	cmd.Flags().StringVar(&deviceID, "device", "", "Optional device ULID to clear")
	cmd.Flags().StringSliceVar(&categories, "category", nil, "Optional cache category subset to clear (never browser_auth_profiles)")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo cache clear: invalid flag"}
	})
	return cmd
}

func newPinCommand(deps *core.Deps) *cobra.Command {
	var deviceID string
	cmd := &cobra.Command{
		Use:                "pin <sha>",
		Short:              "Pin a storage object by SHA-256 digest to exempt it from LRU eviction",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return &core.UsageError{Msg: "usage: hugo cache pin <sha>"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			sha := strings.ToLower(strings.TrimSpace(args[0]))
			if !isHexSHA256(sha) {
				return &core.UsageError{Msg: "hugo cache pin: <sha> must be a 64-character lowercase hex SHA-256 digest"}
			}
			target, err := deps.ResolveTarget(true, false)
			if err != nil {
				return err
			}
			client, _, err := deps.NewAPIClient(cmd.Context(), target, false)
			if err != nil {
				return err
			}

			body := gen.PinStorageObjectJSONRequestBody{}
			if d := strings.TrimSpace(deviceID); d != "" {
				body.DeviceId = &d
			}

			resp, err := client.PinStorageObjectWithResponse(cmd.Context(), sha, &gen.PinStorageObjectParams{}, body)
			if err != nil {
				deps.EmitEvent(cmd.Context(), "", "", "", "cache_pin_error")
				return fmt.Errorf("cache pin: %w", err)
			}
			if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
				deps.EmitEvent(cmd.Context(), "", "", "", "cache_pin_failed")
				return core.FormatAPIError("cache pin", resp.StatusCode(), resp.Body, nil)
			}
			deps.EmitEvent(cmd.Context(), "", "", "", "cache_pin_ok")

			obj := resp.JSON200
			if isJSON(deps) {
				return core.WriteJSON(deps.Stdout, obj)
			}
			return renderObjectTable(deps, "PINNED", obj)
		},
	}
	cmd.Flags().StringVar(&deviceID, "device", "", "Optional device ULID owning the object")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo cache pin: invalid flag"}
	})
	return cmd
}

func newUnpinCommand(deps *core.Deps) *cobra.Command {
	var deviceID string
	cmd := &cobra.Command{
		Use:                "unpin <sha>",
		Short:              "Unpin a storage object by SHA-256 digest so LRU eviction may reclaim it",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return &core.UsageError{Msg: "usage: hugo cache unpin <sha>"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			sha := strings.ToLower(strings.TrimSpace(args[0]))
			if !isHexSHA256(sha) {
				return &core.UsageError{Msg: "hugo cache unpin: <sha> must be a 64-character lowercase hex SHA-256 digest"}
			}
			target, err := deps.ResolveTarget(true, false)
			if err != nil {
				return err
			}
			client, _, err := deps.NewAPIClient(cmd.Context(), target, false)
			if err != nil {
				return err
			}

			body := gen.UnpinStorageObjectJSONRequestBody{}
			if d := strings.TrimSpace(deviceID); d != "" {
				body.DeviceId = &d
			}

			resp, err := client.UnpinStorageObjectWithResponse(cmd.Context(), sha, &gen.UnpinStorageObjectParams{}, body)
			if err != nil {
				deps.EmitEvent(cmd.Context(), "", "", "", "cache_unpin_error")
				return fmt.Errorf("cache unpin: %w", err)
			}
			if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
				deps.EmitEvent(cmd.Context(), "", "", "", "cache_unpin_failed")
				return core.FormatAPIError("cache unpin", resp.StatusCode(), resp.Body, nil)
			}
			deps.EmitEvent(cmd.Context(), "", "", "", "cache_unpin_ok")

			obj := resp.JSON200
			if isJSON(deps) {
				return core.WriteJSON(deps.Stdout, obj)
			}
			return renderObjectTable(deps, "UNPINNED", obj)
		},
	}
	cmd.Flags().StringVar(&deviceID, "device", "", "Optional device ULID owning the object")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo cache unpin: invalid flag"}
	})
	return cmd
}

func newSetCapCommand(deps *core.Deps) *cobra.Command {
	var (
		deviceID    string
		defaultTier string
	)
	cmd := &cobra.Command{
		Use:                "set-cap <size>",
		Short:              "Set the local cache quota cap (e.g. 2GB, 10GB, 512MB, or bytes)",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return &core.UsageError{Msg: "usage: hugo cache set-cap <size> (e.g. 2GB, 10GB)"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			capBytes, err := cachemanager.ParseByteSize(args[0])
			if err != nil {
				return &core.UsageError{Msg: telemetry.ScrubString("hugo cache set-cap: invalid size (expected positive byte count or human size such as 2GB, 10GB, 512MB)", true)}
			}
			var tierPtr *gen.StorageTier
			if t := strings.ToLower(strings.TrimSpace(defaultTier)); t != "" {
				if !prodcap.StorageTier(t).ValidDefault() {
					return &core.UsageError{Msg: telemetry.ScrubString("hugo cache set-cap: invalid --default-tier (must be cloud or host)", true)}
				}
				gt := gen.StorageTier(t)
				tierPtr = &gt
			}

			target, err := deps.ResolveTarget(true, false)
			if err != nil {
				return err
			}
			client, _, err := deps.NewAPIClient(cmd.Context(), target, false)
			if err != nil {
				return err
			}

			resolvedDevice := strings.TrimSpace(deviceID)
			if resolvedDevice == "" {
				sumResp, err := client.GetStorageSummaryWithResponse(cmd.Context(), &gen.GetStorageSummaryParams{})
				if err != nil {
					return fmt.Errorf("cache set-cap resolve device: %w", err)
				}
				if sumResp.StatusCode() != http.StatusOK || sumResp.JSON200 == nil {
					return core.FormatAPIError("cache set-cap resolve device", sumResp.StatusCode(), sumResp.Body, nil)
				}
				resolvedDevice = sumResp.JSON200.DeviceId
			}

			protect := true
			body := gen.PutStoragePolicyJSONRequestBody{
				DeviceId:            resolvedDevice,
				DefaultTier:         tierPtr,
				CacheCapBytes:       capBytes,
				ProtectAuthProfiles: &protect,
			}

			resp, err := client.PutStoragePolicyWithResponse(cmd.Context(), &gen.PutStoragePolicyParams{}, body)
			if err != nil {
				deps.EmitEvent(cmd.Context(), "", "", "", "cache_set_cap_error")
				return fmt.Errorf("cache set-cap: %w", err)
			}
			if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
				deps.EmitEvent(cmd.Context(), "", "", "", "cache_set_cap_failed")
				return core.FormatAPIError("cache set-cap", resp.StatusCode(), resp.Body, nil)
			}
			deps.EmitEvent(cmd.Context(), "", "", "", "cache_set_cap_ok")

			pol := resp.JSON200
			if isJSON(deps) {
				return core.WriteJSON(deps.Stdout, pol)
			}
			return renderPolicyTable(deps, pol)
		},
	}
	cmd.Flags().StringVar(&deviceID, "device", "", "Optional device ULID to update (defaults to active device)")
	cmd.Flags().StringVar(&defaultTier, "default-tier", "", "Optional default write storage tier (cloud or host)")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo cache set-cap: invalid flag"}
	})
	return cmd
}

func renderSummaryTable(deps *core.Deps, sum *gen.StorageSummary) error {
	tw := tabwriter.NewWriter(deps.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintf(tw, "DEVICE\t%s\n", sum.DeviceId)
	_, _ = fmt.Fprintf(tw, "DEFAULT_TIER\t%s\n", sum.DefaultTier)
	_, _ = fmt.Fprintf(tw, "CACHE_CAP\t%s (%d B)\n", formatBytes(sum.CacheCapBytes), sum.CacheCapBytes)
	_, _ = fmt.Fprintf(tw, "TOTAL_BYTES\t%s (%d B)\n", formatBytes(sum.TotalBytes), sum.TotalBytes)
	_, _ = fmt.Fprintf(tw, "LOCAL_CACHE\t%s (%d B)\n", formatBytes(sum.LocalCacheBytes), sum.LocalCacheBytes)
	_, _ = fmt.Fprintf(tw, "PINNED\t%s (%d B)\n", formatBytes(sum.PinnedBytes), sum.PinnedBytes)
	_, _ = fmt.Fprintf(tw, "EVICTABLE\t%s (%d B)\n", formatBytes(sum.EvictableBytes), sum.EvictableBytes)
	_, _ = fmt.Fprintf(tw, "AUTH_PROFILES\tprotected=%t\n", sum.ProtectAuthProfiles)
	_, _ = fmt.Fprintln(tw)
	_, _ = fmt.Fprintln(tw, "CATEGORY\tOBJECTS\tTOTAL\tPINNED\tEVICTABLE")
	for _, c := range sum.Categories {
		_, _ = fmt.Fprintf(tw, "%s\t%d\t%s\t%s\t%s\n",
			c.Category,
			c.ObjectCount,
			formatBytes(c.TotalBytes),
			formatBytes(c.PinnedBytes),
			formatBytes(c.EvictableBytes),
		)
	}
	return tw.Flush()
}

func renderClearTable(deps *core.Deps, res *gen.ClearLocalCacheResult) error {
	tw := tabwriter.NewWriter(deps.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "DEVICE\tEVICTED\tFREED\tREMAINING\tSKIPPED_PINNED\tSKIPPED_UNSYNCED\tAUTH_PROFILES")
	authStatus := "kept"
	if !res.ProtectedAuthProfilesKept {
		authStatus = "unknown"
	}
	_, _ = fmt.Fprintf(tw, "%s\t%d\t%s\t%s\t%d\t%d\t%s\n",
		res.DeviceId,
		res.EvictedCount,
		formatBytes(res.FreedBytes),
		formatBytes(res.RemainingBytes),
		res.SkippedPinned,
		res.SkippedUnsynced,
		authStatus,
	)
	return tw.Flush()
}

func renderObjectTable(deps *core.Deps, action string, obj *gen.StorageObject) error {
	tw := tabwriter.NewWriter(deps.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ACTION\tDEVICE\tSHA\tCATEGORY\tTIER\tSIZE\tPINNED")
	_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%t\n",
		action,
		obj.DeviceId,
		obj.BlobSha,
		obj.Category,
		obj.Tier,
		formatBytes(obj.SizeBytes),
		obj.Pinned,
	)
	return tw.Flush()
}

func renderPolicyTable(deps *core.Deps, pol *gen.StoragePolicy) error {
	tw := tabwriter.NewWriter(deps.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "DEVICE\tDEFAULT_TIER\tCACHE_CAP\tEVICTION_POLICY\tAUTH_PROFILES")
	_, _ = fmt.Fprintf(tw, "%s\t%s\t%s (%d B)\t%s\tprotected=%t\n",
		pol.DeviceId,
		pol.DefaultTier,
		formatBytes(pol.CacheCapBytes),
		pol.CacheCapBytes,
		pol.EvictionPolicy,
		pol.ProtectAuthProfiles,
	)
	return tw.Flush()
}

func formatBytes(b int64) string {
	const (
		kiB = 1024
		miB = 1024 * kiB
		giB = 1024 * miB
		tiB = 1024 * giB
	)
	switch {
	case b >= tiB:
		return fmt.Sprintf("%.2f TiB", float64(b)/float64(tiB))
	case b >= giB:
		return fmt.Sprintf("%.2f GiB", float64(b)/float64(giB))
	case b >= miB:
		return fmt.Sprintf("%.2f MiB", float64(b)/float64(miB))
	case b >= kiB:
		return fmt.Sprintf("%.2f KiB", float64(b)/float64(kiB))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func isJSON(deps *core.Deps) bool {
	return deps != nil && deps.Options != nil && deps.Options.JSON
}

func isHexSHA256(s string) bool {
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
