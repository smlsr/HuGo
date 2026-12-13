// Tickets: FL-AUDIT, FL-HEALTH, FL-ACCOUNT-SETTINGS, CAP-A2A-FL, CAP-VAULT-FL
// Executes the five full-stack HugoApp + real HugoApi wire integration tests
// under `apps/hugo_app/integration_test/` as part of `flutter test`.
import 'package:flutter_test/flutter_test.dart';

import '../../integration_test/account_settings_test.dart'
    as account_settings_int;
import '../../integration_test/assignments_test.dart' as assignments_int;
import '../../integration_test/audit_test.dart' as audit_int;
import '../../integration_test/credentials_test.dart' as credentials_int;
import '../../integration_test/health_test.dart' as health_int;

void main() {
  group('W17-FL-05 end-to-end HugoApp + HugoApi integration tests', () {
    audit_int.registerAuditIntegrationTests();
    health_int.registerHealthIntegrationTests();
    account_settings_int.registerAccountSettingsIntegrationTests();
    assignments_int.registerAssignmentsIntegrationTests();
    credentials_int.registerCredentialsIntegrationTests();
  });
}
