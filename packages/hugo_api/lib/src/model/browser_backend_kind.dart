//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

enum BrowserBackendKind {
  @JsonValue(r'box-chromedp')
  boxChromedp(r'box-chromedp'),
  @JsonValue(r'playwright-mcp')
  playwrightMcp(r'playwright-mcp'),
  @JsonValue(r'playwright-persistent-mcp')
  playwrightPersistentMcp(r'playwright-persistent-mcp'),
  @JsonValue(r'chrome-devtools-mcp')
  chromeDevtoolsMcp(r'chrome-devtools-mcp'),
  @JsonValue(r'browserbase-mcp')
  browserbaseMcp(r'browserbase-mcp'),
  @JsonValue(r'kernel-mcp')
  kernelMcp(r'kernel-mcp'),
  @JsonValue(r'custom-mcp-browser')
  customMcpBrowser(r'custom-mcp-browser');

  const BrowserBackendKind(this.value);

  final String value;

  @override
  String toString() => value;
}
