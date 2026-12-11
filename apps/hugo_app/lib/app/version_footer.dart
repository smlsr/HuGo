import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../platform/build_info.dart';

/// App shell footer displaying the stamped 5-part version on every screen.
class VersionFooter extends ConsumerWidget {
  const VersionFooter({super.key, this.buildInfo});

  final UiBuildInfo? buildInfo;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final UiBuildInfo info = buildInfo ?? ref.watch(buildInfoProvider);
    final theme = Theme.of(context);

    return DecoratedBox(
      decoration: BoxDecoration(
        border: Border(
          top: BorderSide(color: theme.dividerColor),
        ),
      ),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 8),
        child: Row(
          mainAxisAlignment: MainAxisAlignment.end,
          children: <Widget>[
            InkWell(
              onTap: () => GoRouter.maybeOf(context)?.go('/health'),
              child: Text(
                'v${info.version}',
                key: const Key('ui-version'),
                style: theme.textTheme.bodySmall,
              ),
            ),
          ],
        ),
      ),
    );
  }
}
