// Copyright 2023-2026 Ant Investor Ltd
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

import 'package:antinvestor_ui_core/antinvestor_ui_core.dart';

/// One required setting of a notification channel.
class ChannelSettingRequirement {
  const ChannelSettingRequirement({
    required this.key,
    required this.label,
    this.secret = false,
  });

  final String key;
  final String label;
  final bool secret;
}

/// A notification channel a partition can enable.
class NotificationChannel {
  const NotificationChannel({
    required this.id,
    required this.label,
    required this.settings,
    this.inbound = false,
    this.templateKeys = const [],
  });

  final String id;
  final String label;
  final List<ChannelSettingRequirement> settings;

  /// Needs an inbound webhook route (WhatsApp, SMS callbacks).
  final bool inbound;

  /// Template keys the channel sends.
  final List<String> templateKeys;
}

const emailTemplateKeys = ['otp', 'welcome', 'receipt', 'invoice'];

/// SMTP email.
const emailChannel = NotificationChannel(
  id: 'email',
  label: 'Email (SMTP)',
  templateKeys: emailTemplateKeys,
  settings: [
    ChannelSettingRequirement(key: 'smtp_host', label: 'SMTP host'),
    ChannelSettingRequirement(key: 'smtp_port', label: 'SMTP port'),
    ChannelSettingRequirement(key: 'smtp_tls_mode', label: 'TLS mode'),
    ChannelSettingRequirement(
      key: 'smtp_from_address',
      label: 'Sender address',
    ),
    ChannelSettingRequirement(key: 'smtp_from_name', label: 'Sender name'),
    ChannelSettingRequirement(key: 'smtp_username', label: 'Username'),
    ChannelSettingRequirement(
      key: 'smtp_password',
      label: 'Password',
      secret: true,
    ),
  ],
);

/// WhatsApp Cloud API.
const whatsappChannel = NotificationChannel(
  id: 'whatsapp',
  label: 'WhatsApp',
  inbound: true,
  templateKeys: emailTemplateKeys,
  settings: [
    ChannelSettingRequirement(
      key: 'whatsapp_app_secret',
      label: 'App secret',
      secret: true,
    ),
    ChannelSettingRequirement(
      key: 'whatsapp_verify_token',
      label: 'Verify token',
      secret: true,
    ),
    ChannelSettingRequirement(
      key: 'whatsapp_access_token',
      label: 'Access token',
      secret: true,
    ),
    ChannelSettingRequirement(
      key: 'whatsapp_phone_number_id',
      label: 'Phone number id',
    ),
    ChannelSettingRequirement(key: 'whatsapp_waba_id', label: 'WABA id'),
    ChannelSettingRequirement(
      key: 'whatsapp_business_id',
      label: 'Business id',
    ),
  ],
);

/// A setting as the admin may see it: the value for non-secrets, a
/// fingerprint for secrets, nothing for unset.
class SettingValue {
  const SettingValue({this.value, this.fingerprint});

  final String? value;
  final String? fingerprint;

  bool get present =>
      (value?.trim().isNotEmpty ?? false) || (fingerprint?.isNotEmpty ?? false);

  String get display {
    if (value?.trim().isNotEmpty ?? false) return value!;
    if (fingerprint?.isNotEmpty ?? false) return 'set ($fingerprint)';
    return 'not set';
  }
}

/// Reads and writes the channel's settings in service-settings.
abstract class NotificationSettingsStore {
  Future<Map<String, SettingValue>> read(
    PartitionConfigContext context,
    List<String> keys,
  );

  /// Writes only the values given; a secret is never cleared by omission.
  Future<void> write(
    PartitionConfigContext context,
    Map<String, String> values,
  );
}

/// The partition's notification templates.
abstract class NotificationTemplateStore {
  /// Existing entries as `key:language`.
  Future<Set<String>> present(
    PartitionConfigContext context,
    List<String> languages,
  );

  /// Copies the platform base template into this partition.
  Future<void> clone(
    PartitionConfigContext context,
    String key,
    String language,
  );

  /// Renders the partition's template with sample variables.
  Future<String> render(
    PartitionConfigContext context,
    String key,
    String language,
  );
}

/// Proves the channel works.
abstract class NotificationChannelProbe {
  Future<bool> testConnection(PartitionConfigContext context, String channelId);

  Future<bool> sendTest(
    PartitionConfigContext context,
    String channelId,
    String destination,
  );

  /// Whether the inbound webhook route is registered.
  Future<bool> inboundRegistered(
    PartitionConfigContext context,
    String channelId,
  );

  /// Posts a signed sample inbound message.
  Future<bool> postInbound(PartitionConfigContext context, String channelId);
}

/// Configures one notification channel on an existing partition: required
/// settings (secrets write-only), the base templates per language, the
/// inbound route, and a real delivery test.
class NotificationChannelStep extends PartitionConfigStep {
  NotificationChannelStep({
    required this.channel,
    required this.settings,
    required this.templates,
    required this.probe,
    this.languages = const ['en'],
    this.testDestination = '',
  });

  final NotificationChannel channel;
  final NotificationSettingsStore settings;
  final NotificationTemplateStore templates;
  final NotificationChannelProbe probe;
  final List<String> languages;

  /// Where a test message goes; empty means the step asks for one.
  final String testDestination;

  /// The last plan input: apply never carries secrets in a plan, so it reads
  /// the operator's values from the plan call that preceded it.
  PartitionConfigInput _lastInput = const PartitionConfigInput();

  @override
  String get id => 'notifications.${channel.id}';

  @override
  String get title => '${channel.label} notifications';

  @override
  String get description =>
      'Required credentials, base templates and a delivery test for ${channel.label}.';

  @override
  Set<String> get permissions => const {'setting_manage'};

  @override
  List<String> get auditEvents => const [
    'notification.channel.changed',
    'notification.template.saved',
  ];

  Map<String, String> _provided(PartitionConfigInput input) {
    final raw = input.values['settings'];
    if (raw is! Map) return const {};
    return {
      for (final entry in raw.entries)
        entry.key.toString(): entry.value.toString(),
    };
  }

  Future<_Resolved> _resolve(
    PartitionConfigContext context,
    PartitionConfigInput input,
  ) async {
    final values = await settings.read(context, [
      for (final r in channel.settings) r.key,
    ]);
    final present = await templates.present(context, languages);
    final inbound =
        channel.inbound && await probe.inboundRegistered(context, channel.id);
    return _Resolved(
      values: values,
      templates: present,
      inbound: inbound,
      provided: _provided(input),
    );
  }

  @override
  Future<PartitionConfigCheck> check(PartitionConfigContext context) async {
    final res = await _resolve(context, const PartitionConfigInput());
    return PartitionConfigCheck(findings: _findings(res));
  }

  List<PartitionConfigFinding> _findings(_Resolved res) {
    final findings = <PartitionConfigFinding>[];
    for (final req in channel.settings) {
      final value = res.values[req.key] ?? const SettingValue();
      findings.add(
        PartitionConfigFinding(
          resource: 'setting:${req.key}',
          status: value.present
              ? PartitionConfigStatus.ok
              : PartitionConfigStatus.missing,
          detail: value.present ? '' : req.label,
        ),
      );
    }
    for (final language in languages) {
      for (final key in channel.templateKeys) {
        final id = '$key:$language';
        findings.add(
          PartitionConfigFinding(
            resource: 'template:$id',
            status: res.templates.contains(id)
                ? PartitionConfigStatus.ok
                : PartitionConfigStatus.missing,
          ),
        );
      }
    }
    if (channel.inbound) {
      findings.add(
        PartitionConfigFinding(
          resource: 'inbound:${channel.id}',
          status: res.inbound
              ? PartitionConfigStatus.ok
              : PartitionConfigStatus.missing,
          detail: 'webhook route',
        ),
      );
    }
    final missingSecret = channel.settings.any(
      (r) =>
          r.secret &&
          !(res.values[r.key]?.present ?? false) &&
          !res.provided.containsKey(r.key),
    );
    if (missingSecret) {
      findings.add(
        const PartitionConfigFinding(
          resource: 'credentials',
          status: PartitionConfigStatus.needsAttention,
          detail: 'a secret must be entered',
        ),
      );
    }
    return findings;
  }

  @override
  Future<PartitionConfigPlan> plan(
    PartitionConfigContext context,
    PartitionConfigInput input,
  ) async {
    _lastInput = input;
    final res = await _resolve(context, input);
    final items = <PartitionConfigPlanItem>[];
    for (final req in channel.settings) {
      if (res.values[req.key]?.present ?? false) continue;
      final provided = res.provided.containsKey(req.key);
      items.add(
        PartitionConfigPlanItem(
          action: provided ? 'update' : 'needs-input',
          resource: 'setting:${req.key}',
          detail: provided ? '' : req.label,
        ),
      );
    }
    for (final language in languages) {
      for (final key in channel.templateKeys) {
        if (!res.templates.contains('$key:$language')) {
          items.add(
            PartitionConfigPlanItem(
              action: 'create',
              resource: 'template:$key:$language',
            ),
          );
        }
      }
    }
    return PartitionConfigPlan(items: items);
  }

  @override
  Future<PartitionConfigResult> apply(
    PartitionConfigContext context,
    PartitionConfigPlan plan,
  ) async {
    final applied = <String>[];
    final failed = <PartitionConfigFailure>[];
    final res = await _resolve(context, _lastInput);

    // Credentials first: a template is useless if the channel cannot send.
    final toWrite = <String, String>{
      for (final entry in res.provided.entries)
        if (channel.settings.any((r) => r.key == entry.key) &&
            !(res.values[entry.key]?.present ?? false) &&
            entry.value.trim().isNotEmpty)
          entry.key: entry.value.trim(),
    };
    if (toWrite.isNotEmpty) {
      try {
        await settings.write(context, toWrite);
        applied.addAll(toWrite.keys.map((k) => 'setting:$k'));
      } catch (e) {
        failed.add(
          PartitionConfigFailure(resource: 'settings', message: e.toString()),
        );
      }
    }
    if (failed.isEmpty) {
      for (final language in languages) {
        for (final key in channel.templateKeys) {
          if (res.templates.contains('$key:$language')) continue;
          try {
            await templates.clone(context, key, language);
            applied.add('template:$key:$language');
          } catch (e) {
            failed.add(
              PartitionConfigFailure(
                resource: 'template:$key:$language',
                message: e.toString(),
              ),
            );
          }
        }
      }
    }
    return PartitionConfigResult(applied: applied, failed: failed);
  }

  @override
  Future<PartitionConfigVerification> verify(
    PartitionConfigContext context,
  ) async {
    final res = await _resolve(context, const PartitionConfigInput());
    final checks = <PartitionConfigFinding>[
      ..._findings(
        res,
      ).where((f) => f.status != PartitionConfigStatus.needsAttention),
    ];
    Future<void> probeCheck(
      String resource,
      Future<bool> Function() run,
    ) async {
      try {
        final ok = await run();
        checks.add(
          PartitionConfigFinding(
            resource: resource,
            status: ok
                ? PartitionConfigStatus.ok
                : PartitionConfigStatus.needsAttention,
          ),
        );
      } catch (e) {
        checks.add(
          PartitionConfigFinding(
            resource: resource,
            status: PartitionConfigStatus.needsAttention,
            detail: e.toString(),
          ),
        );
      }
    }

    for (final language in languages) {
      for (final key in channel.templateKeys) {
        await probeCheck('render:$key:$language', () async {
          final out = await templates.render(context, key, language);
          return out.trim().isNotEmpty;
        });
      }
    }
    await probeCheck(
      'connection:${channel.id}',
      () => probe.testConnection(context, channel.id),
    );
    if (testDestination.isNotEmpty) {
      await probeCheck(
        'test-send:${channel.id}',
        () => probe.sendTest(context, channel.id, testDestination),
      );
    } else {
      checks.add(
        const PartitionConfigFinding(
          resource: 'test-send',
          status: PartitionConfigStatus.needsAttention,
          detail: 'no test destination is configured',
        ),
      );
    }
    if (channel.inbound) {
      await probeCheck(
        'inbound:${channel.id}',
        () => probe.postInbound(context, channel.id),
      );
    }
    return PartitionConfigVerification(
      passed: checks.every((c) => c.status == PartitionConfigStatus.ok),
      checks: checks,
    );
  }
}

class _Resolved {
  const _Resolved({
    required this.values,
    required this.templates,
    required this.inbound,
    required this.provided,
  });

  final Map<String, SettingValue> values;
  final Set<String> templates;
  final bool inbound;
  final Map<String, String> provided;
}
