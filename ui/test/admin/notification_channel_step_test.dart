import 'package:flutter_test/flutter_test.dart';

import 'package:antinvestor_ui_core/antinvestor_ui_core.dart';
import 'package:antinvestor_ui_notification/antinvestor_ui_notification.dart';

class FakeSettings implements NotificationSettingsStore {
  FakeSettings(this.secretKeys);

  final Set<String> secretKeys;
  final values = <String, SettingValue>{};
  final writes = <String, String>{};

  @override
  Future<Map<String, SettingValue>> read(
    PartitionConfigContext context,
    List<String> keys,
  ) async => {for (final key in keys) key: values[key] ?? const SettingValue()};

  @override
  Future<void> write(
    PartitionConfigContext context,
    Map<String, String> values,
  ) async {
    writes.addAll(values);
    for (final entry in values.entries) {
      this.values[entry.key] = secretKeys.contains(entry.key)
          ? const SettingValue(fingerprint: 'sha256:ab')
          : SettingValue(value: entry.value);
    }
  }
}

class FakeTemplates implements NotificationTemplateStore {
  final existing = <String>{};
  final cloned = <String>[];
  bool rendersEmpty = false;

  @override
  Future<Set<String>> present(
    PartitionConfigContext context,
    List<String> languages,
  ) async => existing;

  @override
  Future<void> clone(
    PartitionConfigContext context,
    String key,
    String language,
  ) async {
    cloned.add('$key:$language');
    existing.add('$key:$language');
  }

  @override
  Future<String> render(
    PartitionConfigContext context,
    String key,
    String language,
  ) async => rendersEmpty ? '' : 'Hello';
}

class FakeProbe implements NotificationChannelProbe {
  bool connection = true;
  bool send = true;
  bool inbound = true;
  bool inboundOk = true;
  int sends = 0;
  int posts = 0;

  @override
  Future<bool> testConnection(
    PartitionConfigContext context,
    String channelId,
  ) async => connection;

  @override
  Future<bool> sendTest(
    PartitionConfigContext context,
    String channelId,
    String destination,
  ) async {
    sends++;
    return send;
  }

  @override
  Future<bool> inboundRegistered(
    PartitionConfigContext context,
    String channelId,
  ) async => inbound;

  @override
  Future<bool> postInbound(
    PartitionConfigContext context,
    String channelId,
  ) async {
    posts++;
    return inboundOk;
  }
}

const ctx = PartitionConfigContext(tenantId: 't1', partitionId: 'p1');

final emailSecretKeys = {
  for (final r in emailChannel.settings)
    if (r.secret) r.key,
};

void fillEmail(FakeSettings settings) {
  for (final r in emailChannel.settings) {
    settings.values[r.key] = r.secret
        ? const SettingValue(fingerprint: 'sha256:ab')
        : SettingValue(value: 'x');
  }
}

void main() {
  late FakeSettings settings;
  late FakeTemplates templates;
  late FakeProbe probe;

  setUp(() {
    settings = FakeSettings(emailSecretKeys);
    templates = FakeTemplates();
    probe = FakeProbe();
  });

  NotificationChannelStep step({String destination = 'ops@example.com'}) =>
      NotificationChannelStep(
        channel: emailChannel,
        settings: settings,
        templates: templates,
        probe: probe,
        testDestination: destination,
      );

  test('check reports every missing setting and template', () async {
    final check = await step().check(ctx);
    final missing = check.findings
        .where((f) => f.status == PartitionConfigStatus.missing)
        .toList();
    expect(
      missing.where((f) => f.resource.startsWith('setting:')),
      hasLength(emailChannel.settings.length),
    );
    expect(
      missing.where((f) => f.resource.startsWith('template:')),
      hasLength(emailTemplateKeys.length),
    );
    expect(check.ok, isFalse);
  });

  test('check is ok when settings and templates exist', () async {
    fillEmail(settings);
    for (final key in emailTemplateKeys) {
      templates.existing.add('$key:en');
    }
    final check = await step().check(ctx);
    expect(
      check.findings.where((f) => f.status != PartitionConfigStatus.ok),
      isEmpty,
    );
    expect(check.ok, isTrue);
  });

  test('a missing secret without a value needs input', () async {
    final plan = await step().plan(ctx, const PartitionConfigInput());
    expect(plan.items.where((i) => i.action == 'needs-input'), isNotEmpty);
    final check = await step().check(ctx);
    expect(
      check.findings.where(
        (f) => f.status == PartitionConfigStatus.needsAttention,
      ),
      isNotEmpty,
    );
  });

  test('apply writes provided settings and clones templates', () async {
    final s = step();
    final input = PartitionConfigInput(
      values: {
        'settings': {
          'smtp_host': 'mail.example.com',
          'smtp_password': 's3cret',
        },
      },
    );
    final result = await s.apply(ctx, await s.plan(ctx, input));

    expect(result.failed, isEmpty);
    expect(settings.writes['smtp_host'], 'mail.example.com');
    expect(settings.writes['smtp_password'], 's3cret');
    expect(
      settings.values['smtp_password']!.value,
      isNull,
      reason: 'stored as a secret',
    );
    expect(templates.cloned, hasLength(emailTemplateKeys.length * 1));
    expect(result.applied, contains('template:otp:en'));
  });

  test('verify exercises render, connection and a real test send', () async {
    fillEmail(settings);
    for (final key in emailTemplateKeys) {
      templates.existing.add('$key:en');
    }
    final ok = await step().verify(ctx);
    expect(
      ok.passed,
      isTrue,
      reason: ok.checks.map((c) => '${c.resource}:${c.status}').join(', '),
    );
    expect(probe.sends, 1);

    probe.send = false;
    final failedSend = await step().verify(ctx);
    expect(failedSend.passed, isFalse);

    templates.rendersEmpty = true;
    final emptyRender = await step().verify(ctx);
    expect(emptyRender.passed, isFalse);
  });

  test('an inbound channel verifies its webhook too', () async {
    final wa = NotificationChannelStep(
      channel: whatsappChannel,
      settings: settings,
      templates: templates,
      probe: probe,
      testDestination: '254700000000',
    );
    final check = await wa.check(ctx);
    expect(
      check.findings.where((f) => f.resource == 'inbound:whatsapp'),
      isNotEmpty,
    );

    probe.inbound = false;
    final noRoute = await wa.check(ctx);
    expect(
      noRoute.findings
          .singleWhere((f) => f.resource == 'inbound:whatsapp')
          .status,
      PartitionConfigStatus.missing,
    );

    probe.inbound = true;
    final ok = await wa.verify(ctx);
    expect(probe.posts, 1);
    expect(ok.passed, isFalse, reason: 'whatsapp settings are still missing');
  });
}
