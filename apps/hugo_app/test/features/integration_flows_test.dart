// Wave 17 W17-FL-01 end-to-end Flutter navigation flow harness.
// Executes all five integration_test/*_test.dart suites inside `flutter test`
// alongside standalone `flutter test integration_test/...` execution.
import 'package:flutter_test/flutter_test.dart';

import '../../integration_test/bot_panel_test.dart' as bot_panel_it;
import '../../integration_test/chat_test.dart' as chat_it;
import '../../integration_test/create_bot_test.dart' as create_bot_it;
import '../../integration_test/login_test.dart' as login_it;
import '../../integration_test/roster_test.dart' as roster_it;

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  group('W17-FL-01 integration flows', () {
    login_it.main();
    roster_it.main();
    chat_it.main();
    bot_panel_it.main();
    create_bot_it.main();
  });
}
