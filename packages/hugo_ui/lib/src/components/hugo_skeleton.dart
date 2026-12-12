import 'package:flutter/widgets.dart';

import '../motion.dart';
import '../theme.dart';

/// Loading placeholder skeleton that pulses gently when motion is enabled and
/// stays completely static when OS reduce-motion is active or [animate] is false.
class HugoSkeleton extends StatefulWidget {
  const HugoSkeleton({
    super.key,
    this.width = double.infinity,
    this.height = 16,
    this.borderRadius,
    this.animate = true,
  });

  final double width;
  final double height;
  final double? borderRadius;
  final bool animate;

  @override
  State<HugoSkeleton> createState() => _HugoSkeletonState();
}

class _HugoSkeletonState extends State<HugoSkeleton>
    with SingleTickerProviderStateMixin {
  AnimationController? _controller;

  bool get _shouldAnimate =>
      widget.animate && !HugoMotion.prefersReducedMotion(context);

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    _syncAnimation();
  }

  @override
  void didUpdateWidget(HugoSkeleton oldWidget) {
    super.didUpdateWidget(oldWidget);
    _syncAnimation();
  }

  void _syncAnimation() {
    if (_shouldAnimate) {
      _controller ??= AnimationController(
        vsync: this,
        duration: const Duration(milliseconds: 1100),
      );
      if (!_controller!.isAnimating) {
        _controller!.repeat(reverse: true);
      }
    } else {
      _controller?.stop();
      _controller?.dispose();
      _controller = null;
    }
  }

  @override
  void dispose() {
    _controller?.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;
    final radius = widget.borderRadius ?? tokens.radiusSm;
    final controller = _controller;

    Widget buildBox(Color color) {
      return Semantics(
        label: 'Loading',
        child: Container(
          width: widget.width,
          height: widget.height,
          decoration: BoxDecoration(
            color: color,
            borderRadius: BorderRadius.circular(radius),
            border: hugo.isHighContrast
                ? Border.all(color: tokens.fillBorderStrong, width: 1.0)
                : null,
          ),
        ),
      );
    }

    if (controller == null) {
      return buildBox(tokens.fillMuted);
    }

    return AnimatedBuilder(
      animation: controller,
      builder: (BuildContext ctx, _) {
        final color =
            Color.lerp(tokens.fillSubtle, tokens.fillMuted, controller.value) ??
            tokens.fillMuted;
        return buildBox(color);
      },
    );
  }
}
