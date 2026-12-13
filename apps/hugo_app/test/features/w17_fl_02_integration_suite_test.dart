// Tickets: FL-APPROVAL-CARDS, FL-APPROVALS-INBOX, FL-LIVE-COMPUTER, FL-TERMINAL-FILES, FL-TEACH
import 'package:flutter_test/flutter_test.dart';

import '../../integration_test/approval_cards_test.dart' as approval_cards;
import '../../integration_test/approvals_inbox_test.dart' as approvals_inbox;
import '../../integration_test/live_computer_test.dart' as live_computer;
import '../../integration_test/teach_test.dart' as teach;
import '../../integration_test/terminal_files_test.dart' as terminal_files;

void main() {
  group('W17-FL-02 full HugoApp route integration suite', () {
    approval_cards.main();
    approvals_inbox.main();
    live_computer.main();
    terminal_files.main();
    teach.main();
  });
}
