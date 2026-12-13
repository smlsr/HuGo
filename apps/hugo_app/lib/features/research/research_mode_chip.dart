import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

/// Composable Research Mode toggle chip (`D-054`, `S02`/`S35`) designed to mount
/// inside chat surfaces without modifying `FL-CHAT`.
class ResearchModeLaunchChip extends StatelessWidget {
  const ResearchModeLaunchChip({
    super.key,
    required this.active,
    required this.onToggle,
    this.enabled = true,
  });

  final bool active;
  final ValueChanged<bool> onToggle;
  final bool enabled;

  @override
  Widget build(BuildContext context) {
    return HugoChip(
      key: const ValueKey<String>('chat-mode-research-toggle'),
      label: active ? 'Research Mode: On' : 'Research Mode',
      selected: active,
      enabled: enabled,
      icon: Icons.travel_explore_outlined,
      onTap: enabled ? () => onToggle(!active) : null,
    );
  }
}
