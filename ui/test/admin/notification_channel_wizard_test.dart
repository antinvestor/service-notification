import 'package:material_ui/material_ui.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:antinvestor_ui_core/antinvestor_ui_core.dart';
import 'package:antinvestor_ui_notification/antinvestor_ui_notification.dart';

import 'notification_channel_step_test.dart'
    show
        FakeProbe,
        FakeSettings,
        FakeTemplates,
        ctx,
        emailSecretKeys,
        fillEmail;

void main() {
  testWidgets('the wizard shows the notification pack and applies it', (
    tester,
  ) async {
    final settings = FakeSettings(emailSecretKeys);
    fillEmail(settings);
    final templates = FakeTemplates();
    for (final key in emailTemplateKeys) {
      if (key != 'otp') templates.existing.add('$key:en');
    }
    final step = NotificationChannelStep(
      channel: emailChannel,
      settings: settings,
      templates: templates,
      probe: FakeProbe(),
      testDestination: 'ops@example.com',
    );

    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          userPermissionsProvider.overrideWith(
            (ref) async => {'setting_manage'},
          ),
        ],
        child: MaterialApp(
          home: Scaffold(
            body: PartitionConfigWizard(context: ctx, steps: [step]),
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.text('Email (SMTP) notifications'), findsOneWidget);

    final apply = find.byKey(
      const ValueKey('admin-action-notifications.email_apply'),
    );
    await tester.ensureVisible(apply);
    await tester.tap(apply);
    await tester.pumpAndSettle();

    expect(templates.cloned, contains('otp:en'));
    expect(find.text('OK'), findsWidgets);
  });
}
