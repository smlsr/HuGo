import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import 'controller.dart';

/// `S36 Storage & Local Cache Manager` (`/storage`).
///
/// Displays Cloud vs. Host vs. Local Cache usage across all 6 categories
/// (`artifacts`, `recordings`, `browser_cache`, `skill_venvs`, `offline_db`,
/// `logs_temp`), protects `browser_auth_profiles` from cache eviction with an
/// explicit badge, allows `storage:admin` policy updates, and supports
/// object pinning and safe LRU cache clearing (`CR-009`, `D-057`).
class StorageScreen extends ConsumerStatefulWidget {
  const StorageScreen({super.key});

  @override
  ConsumerState<StorageScreen> createState() => _StorageScreenState();
}

class _StorageScreenState extends ConsumerState<StorageScreen> {
  final TextEditingController _capGbController = TextEditingController(
    text: '10',
  );
  int? _syncedCapGb;

  @override
  void dispose() {
    _capGbController.dispose();
    super.dispose();
  }

  Future<void> _confirmAndClearCache({List<StorageCategory>? categories}) async {
    final confirmed = await showHugoDialog<bool>(
      context: context,
      builder: (BuildContext dialogContext) => HugoDialog(
        title: categories == null
            ? 'Clear unpinned local cache?'
            : 'Clear ${categories.first.value} cache?',
        description:
            'Only cloud-synced, unpinned local-cache objects are evicted. Pinned objects and browser_auth_profiles remain Protected from Clear Cache.',
        actions: <Widget>[
          HugoButton(
            key: const ValueKey<String>('storage-clear-cancel'),
            label: 'Cancel',
            variant: HugoButtonVariant.ghost,
            onPressed: () => Navigator.of(dialogContext).pop(false),
          ),
          HugoButton(
            key: const ValueKey<String>('storage-clear-confirm'),
            label: 'Clear cache',
            variant: HugoButtonVariant.danger,
            onPressed: () => Navigator.of(dialogContext).pop(true),
          ),
        ],
      ),
    );
    if (confirmed == true) {
      await ref
          .read(storageControllerProvider.notifier)
          .clearLocalCache(categories: categories);
    }
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(storageControllerProvider);
    final controller = ref.read(storageControllerProvider.notifier);
    final perms = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions p) => p,
          orElse: ShellPermissions.empty,
        );
    final canWrite = perms.can('storage', 'write');
    final canAdmin = perms.can('storage', 'admin');
    final tokens = context.hugoTokens;

    if (_syncedCapGb != state.draftCacheCapGb) {
      _syncedCapGb = state.draftCacheCapGb;
      _capGbController.text = '${state.draftCacheCapGb}';
    }

    final summary = state.summary;
    final hasActiveDevice = state.activeDeviceId != null;

    return HugoScreenStateView(
      status: state.status,
      title: 'Storage & Local Cache Manager',
      emptyMessage: 'No cached artifacts or storage objects on this device.',
      errorMessage:
          state.errorMessage ?? 'Unable to load storage summary and objects.',
      offlineMessage:
          'Offline — showing cached local disk breakdown. Policy changes require reconnection.',
      onRetry: controller.load,
      animateSkeleton: false,
      readyChild: SingleChildScrollView(
        key: const ValueKey<String>('storage-page'),
        padding: const EdgeInsets.all(20),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Row(
              children: <Widget>[
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: <Widget>[
                      Text(
                        'Storage & Local Cache Manager',
                        style: Theme.of(context).textTheme.headlineSmall,
                      ),
                      const SizedBox(height: 4),
                      Text(
                        'Inspect Cloud vs. Host vs. Local Cache usage, pin critical artifacts, and clear evictable cache safely.',
                        style: TextStyle(
                          fontSize: tokens.typeBodySize,
                          color: tokens.inkSecondary,
                        ),
                      ),
                    ],
                  ),
                ),
                HugoStatusPill(
                  kind: HugoStatusKind.info,
                  label: summary != null
                      ? 'Used: ${formatBytes(summary.localCacheBytes)} / ${formatBytes(summary.cacheCapBytes)}'
                      : 'Local cache',
                ),
              ],
            ),
            const SizedBox(height: 12),
            // Protected browser_auth_profiles callout (CR-009 D-057).
            DecoratedBox(
              key: const ValueKey<String>('storage-protected-auth-card'),
              decoration: BoxDecoration(
                color: tokens.surfaceElevated,
                borderRadius: BorderRadius.circular(tokens.radiusMd),
                border: Border.all(color: tokens.fillBorderStrong),
              ),
              child: Padding(
                padding:
                    const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
                child: Row(
                  children: <Widget>[
                    HugoStatusPill(
                      kind: HugoStatusKind.ok,
                      label: 'Protected from Clear Cache',
                    ),
                    const SizedBox(width: 10),
                    Expanded(
                      child: Text(
                        'browser_auth_profiles (saved persistent login profiles & cookies) are never evicted by LRU or Clear Cache.',
                        style: TextStyle(
                          fontSize: tokens.typeBodySize,
                          color: tokens.inkPrimary,
                        ),
                      ),
                    ),
                  ],
                ),
              ),
            ),
            if (state.errorMessage != null) ...<Widget>[
              const SizedBox(height: 12),
              DecoratedBox(
                key: const ValueKey<String>('storage-error-banner'),
                decoration: BoxDecoration(
                  color: tokens.surfaceElevated,
                  borderRadius: BorderRadius.circular(tokens.radiusMd),
                  border: Border.all(color: tokens.fillBorderStrong),
                ),
                child: Padding(
                  padding:
                      const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
                  child: Row(
                    children: <Widget>[
                      HugoStatusPill(kind: HugoStatusKind.error, label: 'Error'),
                      const SizedBox(width: 10),
                      Expanded(
                        child: Text(
                          state.errorMessage!,
                          style: TextStyle(
                            fontSize: tokens.typeBodySize,
                            color: tokens.inkPrimary,
                          ),
                        ),
                      ),
                    ],
                  ),
                ),
              ),
            ],
            if (state.statusMessage != null) ...<Widget>[
              const SizedBox(height: 12),
              DecoratedBox(
                key: const ValueKey<String>('storage-status-banner'),
                decoration: BoxDecoration(
                  color: tokens.surfaceElevated,
                  borderRadius: BorderRadius.circular(tokens.radiusMd),
                  border: Border.all(color: tokens.fillBorderStrong),
                ),
                child: Padding(
                  padding:
                      const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
                  child: Row(
                    children: <Widget>[
                      HugoStatusPill(kind: HugoStatusKind.ok, label: 'Updated'),
                      const SizedBox(width: 10),
                      Expanded(
                        child: Text(
                          state.statusMessage!,
                          style: TextStyle(
                            fontSize: tokens.typeBodySize,
                            color: tokens.inkPrimary,
                          ),
                        ),
                      ),
                    ],
                  ),
                ),
              ),
            ],
            if (canAdmin) ...<Widget>[
              const SizedBox(height: 16),
              DecoratedBox(
                key: const ValueKey<String>('storage-policy-card'),
                decoration: BoxDecoration(
                  color: tokens.surfaceCard,
                  borderRadius: BorderRadius.circular(tokens.radiusLg),
                  border: Border.all(color: tokens.fillBorder),
                ),
                child: Padding(
                  padding: const EdgeInsets.all(16),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: <Widget>[
                      Text(
                        'Device Storage Policy',
                        style: Theme.of(context).textTheme.titleMedium,
                      ),
                      if (!hasActiveDevice) ...<Widget>[
                        const SizedBox(height: 6),
                        Text(
                          'No host device connected — storage policy updates require an active device.',
                          style: TextStyle(
                            fontSize: tokens.typeCaptionSize,
                            color: tokens.statusWarn,
                          ),
                        ),
                      ],
                      const SizedBox(height: 10),
                      Wrap(
                        spacing: 8,
                        runSpacing: 8,
                        children: <Widget>[
                          HugoButton(
                            key: const ValueKey<String>(
                              'storage-tier-default-select',
                            ),
                            label:
                                'Default tier: ${state.draftDefaultTier.value}',
                            variant: HugoButtonVariant.secondary,
                            onPressed: hasActiveDevice
                                ? () {
                                    final next = state.draftDefaultTier ==
                                            StorageTier.cloud
                                        ? StorageTier.host
                                        : StorageTier.cloud;
                                    controller.setDraftDefaultTier(next);
                                  }
                                : null,
                          ),
                        ],
                      ),
                      const SizedBox(height: 10),
                      HugoTextField(
                        key: const ValueKey<String>('storage-cache-cap-input'),
                        controller: _capGbController,
                        label: 'Local cache cap (GB)',
                        hintText: '10',
                        enabled: hasActiveDevice && !state.isMutating,
                      ),
                      const SizedBox(height: 12),
                      HugoButton(
                        key: const ValueKey<String>('storage-cache-save-btn'),
                        label: 'Save storage policy',
                        loading: state.isMutating,
                        onPressed: (state.isMutating || !hasActiveDevice)
                            ? null
                            : () {
                                final parsed = int.tryParse(
                                      _capGbController.text.trim(),
                                    ) ??
                                    state.draftCacheCapGb;
                                controller.savePolicy(cacheCapGb: parsed);
                              },
                      ),
                    ],
                  ),
                ),
              ),
            ],
            const SizedBox(height: 16),
            Text(
              'Cache Categories (6)',
              style: Theme.of(context).textTheme.titleMedium,
            ),
            const SizedBox(height: 8),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: <Widget>[
                for (final category in StorageCategory.values)
                  HugoChip(
                    key: ValueKey<String>(
                      'storage-category-filter-${category.value}',
                    ),
                    label:
                        '${_categoryLabel(category)} (${_categorySize(summary, category)})',
                    selected: state.selectedCategory == category,
                    onTap: () => controller.toggleCategoryFilter(category),
                  ),
              ],
            ),
            const SizedBox(height: 14),
            if (canWrite)
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: <Widget>[
                  HugoButton(
                    key: const ValueKey<String>('storage-clear-cache-btn'),
                    label: 'Clear Cache',
                    variant: HugoButtonVariant.danger,
                    onPressed:
                        state.isMutating ? null : () => _confirmAndClearCache(),
                  ),
                  if (state.selectedCategory != null)
                    HugoButton(
                      key: const ValueKey<String>('storage-clear-category'),
                      label:
                          'Clear ${state.selectedCategory!.value} cache',
                      variant: HugoButtonVariant.secondary,
                      onPressed: state.isMutating
                          ? null
                          : () => _confirmAndClearCache(
                                categories: <StorageCategory>[
                                  state.selectedCategory!,
                                ],
                              ),
                    ),
                ],
              ),
            const SizedBox(height: 16),
            Text(
              'Cached Objects (${state.filteredObjects.length})',
              style: Theme.of(context).textTheme.titleMedium,
            ),
            const SizedBox(height: 8),
            for (final obj in state.filteredObjects) ...<Widget>[
              HugoListRow(
                key: ValueKey<String>('storage-object-row-${obj.blobSha}'),
                title: '${obj.blobSha} · ${_categoryLabel(obj.category)}',
                subtitle:
                    'Tier: ${obj.tier.value} · ${formatBytes(obj.sizeBytes)} · '
                    '${obj.cloudSynced ? "Cloud synced" : "Local only"}',
                trailing: Wrap(
                  spacing: 6,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: <Widget>[
                    HugoStatusPill(
                      kind: obj.pinned
                          ? HugoStatusKind.ok
                          : HugoStatusKind.idle,
                      label: obj.pinned ? 'Pinned' : 'Evictable',
                    ),
                    if (canWrite)
                      HugoButton(
                        key: ValueKey<String>(
                          'storage-object-pin-${obj.blobSha}',
                        ),
                        label: obj.pinned ? 'Unpin' : 'Pin',
                        size: HugoButtonSize.sm,
                        variant: HugoButtonVariant.secondary,
                        onPressed: state.isMutating
                            ? null
                            : () => controller.togglePin(obj),
                      ),
                  ],
                ),
              ),
              const SizedBox(height: 8),
            ],
          ],
        ),
      ),
    );
  }

  static String _categoryLabel(StorageCategory c) => switch (c) {
        StorageCategory.artifacts => 'Artifacts',
        StorageCategory.recordings => 'Recordings',
        StorageCategory.browserCache => 'Browser cache',
        StorageCategory.skillVenvs => 'Skill venvs',
        StorageCategory.offlineDb => 'Offline DB',
        StorageCategory.logsTemp => 'Logs & temp',
      };

  static String _categorySize(StorageSummary? summary, StorageCategory cat) {
    if (summary == null) return '0 B';
    for (final row in summary.categories) {
      if (row.category == cat) return formatBytes(row.totalBytes);
    }
    return '0 B';
  }
}
