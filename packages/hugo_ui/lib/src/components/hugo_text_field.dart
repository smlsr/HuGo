import 'package:material_ui/material_ui.dart';

import '../theme.dart';

/// Tokenized text input supporting labels, helper text, error states, and icons.
class HugoTextField extends StatelessWidget {
  const HugoTextField({
    super.key,
    this.controller,
    this.focusNode,
    this.label,
    this.hintText,
    this.helperText,
    this.errorText,
    this.prefixIcon,
    this.suffix,
    this.obscureText = false,
    this.enabled = true,
    this.maxLines = 1,
    this.onChanged,
    this.onSubmitted,
    this.textInputAction,
  });

  final TextEditingController? controller;
  final FocusNode? focusNode;
  final String? label;
  final String? hintText;
  final String? helperText;
  final String? errorText;
  final IconData? prefixIcon;
  final Widget? suffix;
  final bool obscureText;
  final bool enabled;
  final int maxLines;
  final ValueChanged<String>? onChanged;
  final ValueChanged<String>? onSubmitted;
  final TextInputAction? textInputAction;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;
    final hasError = errorText != null && errorText!.isNotEmpty;
    final borderWidth = hugo.isHighContrast ? 2.0 : 1.0;

    OutlineInputBorder border(Color color, {double? width}) {
      return OutlineInputBorder(
        borderRadius: BorderRadius.circular(tokens.radiusMd),
        borderSide: BorderSide(color: color, width: width ?? borderWidth),
      );
    }

    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      mainAxisSize: MainAxisSize.min,
      children: <Widget>[
        if (label != null) ...<Widget>[
          Text(
            label!,
            style: TextStyle(
              fontSize: tokens.typeCaptionSize,
              height: tokens.typeCaptionLineHeight / tokens.typeCaptionSize,
              fontWeight: hugoFontWeight(tokens.typeTitleWeight),
              color: enabled ? tokens.inkSecondary : tokens.inkMuted,
            ),
          ),
          const SizedBox(height: 6),
        ],
        TextField(
          controller: controller,
          focusNode: focusNode,
          obscureText: obscureText,
          enabled: enabled,
          maxLines: obscureText ? 1 : maxLines,
          onChanged: onChanged,
          onSubmitted: onSubmitted,
          textInputAction: textInputAction,
          style: TextStyle(
            fontSize: tokens.typeBodySize,
            height: tokens.typeBodyLineHeight / tokens.typeBodySize,
            fontWeight: hugoFontWeight(tokens.typeBodyWeight),
            color: enabled ? tokens.inkPrimary : tokens.inkMuted,
          ),
          cursorColor: hugo.accentColor,
          decoration: InputDecoration(
            isDense: true,
            filled: true,
            fillColor: enabled ? tokens.fillControl : tokens.fillMuted,
            hintText: hintText,
            hintStyle: TextStyle(
              fontSize: tokens.typeBodySize,
              color: tokens.inkMuted,
            ),
            contentPadding: EdgeInsets.symmetric(
              horizontal: tokens.controlPaddingXMd,
              vertical: 10,
            ),
            prefixIcon: prefixIcon != null
                ? Icon(
                    prefixIcon,
                    size: tokens.controlIconSm,
                    color: tokens.inkSecondary,
                  )
                : null,
            suffixIcon: suffix,
            enabledBorder: border(
              hasError ? tokens.statusError : tokens.fillBorderStrong,
            ),
            focusedBorder: border(
              hasError ? tokens.statusError : tokens.inkFocusRing,
              width: 2.0,
            ),
            disabledBorder: border(tokens.fillBorder),
            errorBorder: border(tokens.statusError),
            focusedErrorBorder: border(tokens.statusError, width: 2.0),
          ),
        ),
        if (hasError) ...<Widget>[
          const SizedBox(height: 4),
          Text(
            errorText!,
            style: TextStyle(
              fontSize: tokens.typeCaptionSize,
              height: tokens.typeCaptionLineHeight / tokens.typeCaptionSize,
              fontWeight: hugoFontWeight(tokens.typeTitleWeight),
              color: tokens.statusError,
            ),
          ),
        ] else if (helperText != null && helperText!.isNotEmpty) ...<Widget>[
          const SizedBox(height: 4),
          Text(
            helperText!,
            style: TextStyle(
              fontSize: tokens.typeCaptionSize,
              height: tokens.typeCaptionLineHeight / tokens.typeCaptionSize,
              fontWeight: hugoFontWeight(tokens.typeCaptionWeight),
              color: tokens.inkMuted,
            ),
          ),
        ],
      ],
    );
  }
}
