import 'package:flutter_test/flutter_test.dart';

import '../../integration_test/channels_test.dart' as channels_integration;
import '../../integration_test/mcp_servers_test.dart' as mcp_integration;
import '../../integration_test/plugins_test.dart' as plugins_integration;
import '../../integration_test/routines_test.dart' as routines_integration;
import '../../integration_test/skills_test.dart' as skills_integration;

void main() {
  group('W17-FL-03 full-app GoRouter integration suite', () {
    routines_integration.main();
    skills_integration.main();
    plugins_integration.main();
    mcp_integration.main();
    channels_integration.main();
  });
}
