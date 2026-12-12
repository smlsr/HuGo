import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

/// Mandatory five UX states for every HUGO screen (`SCREENS.md`).
enum HugoScreenStatus {
  loading,
  empty,
  error,
  ready,
  offline,
}

/// Reusable five-state container rendering loading, empty, error, ready, and
/// offline states with tokenized surfaces and explicit text status pills.
class HugoScreenStateView extends StatelessWidget {
  const HugoScreenStateView({
    super.key,
    required this.status,
    required this.readyChild,
    this.title,
    this.emptyMessage = 'Nothing here yet.',
    this.errorMessage = 'Unable to load this screen.',
    this.offlineMessage = 'Offline — showing cached data',
    this.onRetry,
    this.emptyAction,
    this.animateSkeleton = true,
  });

  final HugoScreenStatus status;
  final Widget readyChild;
  final String? title;
  final String emptyMessage;
  final String errorMessage;
  final String offlineMessage;
  final VoidCallback? onRetry;
  final Widget? emptyAction;
  final bool animateSkeleton;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;

    switch (status) {
      case HugoScreenStatus.loading:
        return Padding(
          key: const Key('screen-state-loading'),
          padding: const EdgeInsets.all(24),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            mainAxisSize: MainAxisSize.min,
            children: <Widget>[
              HugoStatusPill(
                kind: HugoStatusKind.info,
                label: 'Loading',
              ),
              const SizedBox(height: 16),
              HugoSkeleton(
                width: 240,
                height: 22,
                animate: animateSkeleton,
              ),
              const SizedBox(height: 12),
              HugoSkeleton(
                width: double.infinity,
                height: 56,
                animate: animateSkeleton,
              ),
              const SizedBox(height: 10),
              HugoSkeleton(
                width: double.infinity,
                height: 56,
                animate: animateSkeleton,
              ),
            ],
          ),
        );

      case HugoScreenStatus.empty:
        return Center(
          key: const Key('screen-state-empty'),
          child: Padding(
            padding: const EdgeInsets.all(24),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: <Widget>[
                HugoStatusPill(
                  kind: HugoStatusKind.idle,
                  label: 'Empty',
                ),
                const SizedBox(height: 12),
                if (title != null) ...<Widget>[
                  Text(
                    title!,
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                  const SizedBox(height: 6),
                ],
                Text(
                  emptyMessage,
                  textAlign: TextAlign.center,
                  style: TextStyle(
                    fontSize: tokens.typeBodySize,
                    color: tokens.inkSecondary,
                  ),
                ),
                if (emptyAction != null) ...<Widget>[
                  const SizedBox(height: 16),
                  emptyAction!,
                ],
              ],
            ),
          ),
        );

      case HugoScreenStatus.error:
        return Center(
          key: const Key('screen-state-error'),
          child: Padding(
            padding: const EdgeInsets.all(24),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: <Widget>[
                HugoStatusPill(
                  kind: HugoStatusKind.error,
                  label: 'Error',
                ),
                const SizedBox(height: 12),
                Text(
                  errorMessage,
                  textAlign: TextAlign.center,
                  style: TextStyle(
                    fontSize: tokens.typeBodySize,
                    color: tokens.inkPrimary,
                  ),
                ),
                if (onRetry != null) ...<Widget>[
                  const SizedBox(height: 16),
                  HugoButton(
                    key: const Key('screen-error-retry'),
                    label: 'Retry',
                    variant: HugoButtonVariant.secondary,
                    onPressed: onRetry,
                  ),
                ],
              ],
            ),
          ),
        );

      case HugoScreenStatus.offline:
        return Column(
          key: const Key('screen-state-offline'),
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: <Widget>[
            HugoOfflineBanner(message: offlineMessage),
            Expanded(child: readyChild),
          ],
        );

      case HugoScreenStatus.ready:
        return KeyedSubtree(
          key: const Key('screen-state-ready'),
          child: readyChild,
        );
    }
  }
}

/// Tokenized offline status banner carrying `Key('offline-banner')` and an
/// explicit text status pill (never color alone).
class HugoOfflineBanner extends StatelessWidget {
  const HugoOfflineBanner({
    super.key,
    this.message = 'Offline — showing cached data',
  });

  final String message;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return DecoratedBox(
      key: const Key('offline-banner'),
      decoration: BoxDecoration(
        color: tokens.statusWarnSurface,
        border: Border(
          bottom: BorderSide(color: tokens.statusWarn),
        ),
      ),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 8),
        child: Row(
          children: <Widget>[
            HugoStatusPill(
              kind: HugoStatusKind.warn,
              label: 'Offline',
            ),
            const SizedBox(width: 10),
            Expanded(
              child: Text(
                message,
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
                  color: tokens.inkPrimary,
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

/// Default placeholder view mounted by the shell for `FL-*` screens that have
/// not yet registered a dedicated feature implementation.
class HugoShellPlaceholderScreen extends StatelessWidget {
  const HugoShellPlaceholderScreen({
    super.key,
    required this.screenKey,
    required this.screenId,
    required this.title,
    required this.subtitle,
    this.status = HugoScreenStatus.ready,
    this.actions = const <Widget>[],
  });

  final Key screenKey;
  final String screenId;
  final String title;
  final String subtitle;
  final HugoScreenStatus status;
  final List<Widget> actions;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return HugoScreenStateView(
      status: status,
      title: title,
      animateSkeleton: false,
      readyChild: SingleChildScrollView(
        key: screenKey,
        padding: const EdgeInsets.all(24),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Row(
              children: <Widget>[
                Expanded(
                  child: Text(
                    title,
                    style: Theme.of(context).textTheme.headlineSmall,
                  ),
                ),
                HugoStatusPill(
                  kind: HugoStatusKind.ok,
                  label: screenId,
                ),
              ],
            ),
            const SizedBox(height: 8),
            Text(
              subtitle,
              style: TextStyle(
                fontSize: tokens.typeBodySize,
                color: tokens.inkSecondary,
              ),
            ),
            if (actions.isNotEmpty) ...<Widget>[
              const SizedBox(height: 16),
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: actions,
              ),
            ],
          ],
        ),
      ),
    );
  }
}
