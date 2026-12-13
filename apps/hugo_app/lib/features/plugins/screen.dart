import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_chat/hugo_chat.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import 'controller.dart';

/// `S13` Plugins and registry screen (`/plugins`, ticket `FL-PLUGINS`).
///
/// Supports browsing and searching the plugin registry (`registry-search`),
/// inspecting requested permissions and verifying signatures (`plugin-install`),
/// human consent (`install-consent` via [HugoInstallCard]), permission diffs on
/// update (`plugin-update`), and uninstalling (`plugin-remove`) across all five
/// UX states.
class PluginsScreen extends ConsumerStatefulWidget {
  const PluginsScreen({super.key, this.animateSkeleton = false});

  final bool animateSkeleton;

  @override
  ConsumerState<PluginsScreen> createState() => _PluginsScreenState();
}

class _PluginsScreenState extends ConsumerState<PluginsScreen> {
  final TextEditingController _searchController = TextEditingController();

  @override
  void dispose() {
    _searchController.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(pluginsControllerProvider);
    final controller = ref.read(pluginsControllerProvider.notifier);
    final perms = ref
        .watch(shellPermissionsProvider)
        .maybeWhen(data: (p) => p, orElse: ShellPermissions.empty);
    final canManagePlugins = perms.can('plugin', 'admin');

    return KeyedSubtree(
      key: const Key('plugins-page'),
      child: HugoScreenStateView(
        status: state.status,
        title: 'Plugins and registry',
        emptyMessage:
            'No plugins installed and no registry listings match your query.',
        errorMessage: state.errorMessage ?? 'Unable to load plugins.',
        animateSkeleton: widget.animateSkeleton,
        onRetry: controller.load,
        readyChild: _buildBody(
          context,
          state,
          controller,
          canManagePlugins: canManagePlugins,
        ),
      ),
    );
  }

  Widget _buildBody(
    BuildContext context,
    PluginsState state,
    PluginsController controller, {
    required bool canManagePlugins,
  }) {
    final tokens = context.hugoTokens;
    final pending = state.pendingConsent;

    return SingleChildScrollView(
      padding: const EdgeInsets.all(20),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Text(
            'Plugins and registry',
            style: Theme.of(context).textTheme.headlineSmall,
          ),
          const SizedBox(height: 4),
          Text(
            'Search signed plugins, review permission diffs, and manage workspace installs.',
            style: TextStyle(
              fontSize: tokens.typeBodySize,
              color: tokens.inkSecondary,
            ),
          ),
          if (state.feedbackMessage != null) ...<Widget>[
            const SizedBox(height: 12),
            HugoToast(
              key: const Key('plugins-feedback-toast'),
              kind: HugoStatusKind.ok,
              statusLabel: 'Updated',
              message: state.feedbackMessage!,
            ),
          ],
          if (state.errorMessage != null) ...<Widget>[
            const SizedBox(height: 12),
            HugoToast(
              key: const Key('plugins-error-toast'),
              kind: HugoStatusKind.error,
              statusLabel: 'Error',
              message: state.errorMessage!,
            ),
          ],
          const SizedBox(height: 16),
          Row(
            crossAxisAlignment: CrossAxisAlignment.end,
            children: <Widget>[
              Expanded(
                child: HugoTextField(
                  key: const Key('registry-search-input'),
                  controller: _searchController,
                  label: 'Search plugin registry',
                  hintText: 'crm, acme, reporting...',
                  onChanged: controller.setSearchQuery,
                  onSubmitted: controller.searchRegistry,
                ),
              ),
              const SizedBox(width: 10),
              HugoButton(
                key: const Key('registry-search'),
                label: 'Search',
                variant: HugoButtonVariant.secondary,
                loading: state.busyAction == 'search',
                onPressed: state.isBusy
                    ? null
                    : () => controller.searchRegistry(_searchController.text),
              ),
            ],
          ),
          if (pending != null) ...<Widget>[
            const SizedBox(height: 16),
            HugoInstallCard(
              key: ValueKey<String>(
                '${pending.pluginName}@${pending.version}:${pending.isUpdate}',
              ),
              pluginName: pending.pluginName,
              version: pending.isUpdate && pending.previousVersion != null
                  ? '${pending.previousVersion} → ${pending.version}'
                  : pending.version,
              publisher: pending.publisher,
              permissions: pending.permissions,
              isUpdate: pending.isUpdate,
              canInstall: canManagePlugins && !state.isBusy,
              onConsent: controller.confirmPendingConsent,
              onCancel: controller.cancelPendingConsent,
            ),
          ],
          const SizedBox(height: 20),
          Text(
            'Installed plugins (${state.installed.length})',
            style: Theme.of(context).textTheme.titleMedium,
          ),
          const SizedBox(height: 8),
          if (state.installed.isEmpty)
            Text(
              'No plugins installed yet.',
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                color: tokens.inkMuted,
              ),
            )
          else
            Column(
              key: const Key('installed-plugins-list'),
              children: <Widget>[
                for (var i = 0; i < state.installed.length; i++) ...<Widget>[
                  _buildInstalledRow(
                    context,
                    state,
                    controller,
                    state.installed[i],
                    isPrimaryActionTarget: i == 0,
                    canManagePlugins: canManagePlugins,
                  ),
                  const SizedBox(height: 8),
                ],
              ],
            ),
          const SizedBox(height: 20),
          Text(
            'Registry catalog (${state.registryResults.length})',
            style: Theme.of(context).textTheme.titleMedium,
          ),
          const SizedBox(height: 8),
          if (state.registryResults.isEmpty)
            Text(
              'No matching plugins found in registry.',
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                color: tokens.inkMuted,
              ),
            )
          else
            Builder(
              builder: (BuildContext context) {
                String? firstInstallableName;
                for (final item in state.registryResults) {
                  final n = item.name ?? '';
                  if (n.isNotEmpty &&
                      !state.isInstalled(n) &&
                      item.revoked != true) {
                    firstInstallableName = n;
                    break;
                  }
                }
                return Column(
                  key: const Key('registry-plugins-list'),
                  children: <Widget>[
                    for (final item in state.registryResults) ...<Widget>[
                      _buildRegistryRow(
                        context,
                        state,
                        controller,
                        item,
                        isPrimaryInstallTarget:
                            item.name != null &&
                            item.name == firstInstallableName,
                        canManagePlugins: canManagePlugins,
                      ),
                      const SizedBox(height: 8),
                    ],
                  ],
                );
              },
            ),
        ],
      ),
    );
  }

  Widget _buildInstalledRow(
    BuildContext context,
    PluginsState state,
    PluginsController controller,
    PluginInstall plugin, {
    required bool isPrimaryActionTarget,
    required bool canManagePlugins,
  }) {
    final name = plugin.name ?? 'plugin';
    final signed = plugin.signatureOk == true;

    return HugoListRow(
      key: Key('installed-plugin-$name'),
      title: '$name · v${plugin.version ?? '0.0.0'}',
      subtitle:
          'Publisher: ${plugin.publisher ?? 'unknown'} · ${plugin.digest ?? ''}',
      trailing: Wrap(
        spacing: 6,
        crossAxisAlignment: WrapCrossAlignment.center,
        children: <Widget>[
          HugoStatusPill(
            kind: HugoStatusKind.ok,
            label: 'Installed',
          ),
          HugoStatusPill(
            kind: signed ? HugoStatusKind.ok : HugoStatusKind.warn,
            label: signed ? 'Signed' : 'Unverified',
          ),
          if (canManagePlugins) ...<Widget>[
            HugoButton(
              key: isPrimaryActionTarget
                  ? const Key('plugin-update')
                  : Key('plugin-update-$name'),
              label: 'Update',
              size: HugoButtonSize.sm,
              variant: HugoButtonVariant.secondary,
              loading: state.busyAction == 'prepare-update:$name',
              onPressed: state.isBusy
                  ? null
                  : () => controller.openUpdateCard(plugin),
            ),
            HugoButton(
              key: isPrimaryActionTarget
                  ? const Key('plugin-remove')
                  : Key('plugin-remove-$name'),
              label: 'Remove',
              size: HugoButtonSize.sm,
              variant: HugoButtonVariant.danger,
              loading: state.busyAction == 'remove:$name',
              onPressed: state.isBusy
                  ? null
                  : () => controller.removePlugin(plugin),
            ),
          ],
        ],
      ),
    );
  }

  Widget _buildRegistryRow(
    BuildContext context,
    PluginsState state,
    PluginsController controller,
    RegistryPlugin plugin, {
    required bool isPrimaryInstallTarget,
    required bool canManagePlugins,
  }) {
    final name = plugin.name ?? 'plugin';
    final alreadyInstalled = state.isInstalled(name);
    final revoked = plugin.revoked == true;
    final verified = plugin.verified == true;

    return HugoListRow(
      key: Key('registry-plugin-$name'),
      title: '$name · v${plugin.latestVersion ?? plugin.version ?? '1.0.0'}',
      subtitle:
          '${plugin.description ?? ''} · ${plugin.listing ?? 'community'}',
      trailing: Wrap(
        spacing: 6,
        crossAxisAlignment: WrapCrossAlignment.center,
        children: <Widget>[
          if (revoked)
            HugoStatusPill(kind: HugoStatusKind.error, label: 'Revoked')
          else if (verified)
            HugoStatusPill(kind: HugoStatusKind.ok, label: 'Verified')
          else
            HugoStatusPill(kind: HugoStatusKind.idle, label: 'Community'),
          if (alreadyInstalled)
            HugoStatusPill(kind: HugoStatusKind.info, label: 'Installed')
          else if (canManagePlugins && !revoked)
            HugoButton(
              key: isPrimaryInstallTarget
                  ? const Key('plugin-install')
                  : Key('plugin-install-$name'),
              label: 'Install',
              size: HugoButtonSize.sm,
              variant: HugoButtonVariant.primary,
              loading: state.busyAction == 'prepare-install:$name',
              onPressed: state.isBusy
                  ? null
                  : () => controller.openInstallCard(plugin),
            ),
        ],
      ),
    );
  }
}
