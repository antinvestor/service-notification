// This is a generated file - do not edit.
//
// Generated from notification/v1/notification.proto.

// @dart = 3.3

// ignore_for_file: annotate_overrides, camel_case_types, comment_references
// ignore_for_file: constant_identifier_names
// ignore_for_file: curly_braces_in_flow_control_structures
// ignore_for_file: deprecated_member_use_from_same_package, library_prefixes
// ignore_for_file: non_constant_identifier_names, prefer_relative_imports

import 'dart:async' as $async;
import 'dart:core' as $core;

import 'package:fixnum/fixnum.dart' as $fixnum;
import 'package:protobuf/protobuf.dart' as $pb;
import 'package:protobuf/well_known_types/google/protobuf/struct.pb.dart' as $0;

import '../../common/v1/common.pb.dart' as $1;
import 'notification.pbenum.dart';

export 'package:protobuf/protobuf.dart' show GeneratedMessageGenericExtensions;

export 'notification.pbenum.dart';

/// Language represents a supported language for notification templates.
class Language extends $pb.GeneratedMessage {
  factory Language({
    $core.String? id,
    $core.String? code,
    $core.String? name,
    $0.Struct? extra,
  }) {
    final result = Language._();
    if (id != null) result.id = id;
    if (code != null) result.code = code;
    if (name != null) result.name = name;
    if (extra != null) result.extra = extra;
    return result;
  }

  Language._();

  factory Language.fromBuffer($core.List<$core.int> data,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      Language()..mergeFromBuffer(data, registry);
  factory Language.fromJson($core.String json,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      Language()..mergeFromJson(json, registry);

  static final $pb.BuilderInfo _i = $pb.BuilderInfo(
      _omitMessageNames ? '' : 'Language',
      package:
          const $pb.PackageName(_omitMessageNames ? '' : 'notification.v1'),
      createEmptyInstance: Language.$_createMessage)
    ..aOS(1, _omitFieldNames ? '' : 'id')
    ..aOS(2, _omitFieldNames ? '' : 'code')
    ..aOS(3, _omitFieldNames ? '' : 'name')
    ..aOM<$0.Struct>(4, _omitFieldNames ? '' : 'extra',
        subBuilder: $0.Struct.$_createMessage)
    ..hasRequiredFields = false;

  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  Language clone() => deepCopy();
  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  Language copyWith(void Function(Language) updates) =>
      super.copyWith((message) => updates(message as Language)) as Language;

  @$core.override
  $pb.BuilderInfo get info_ => _i;

  @$core.pragma('dart2js:noInline')
  @$core.Deprecated('Use Language() / Language.new instead')
  static Language create() => Language._();
  static $pb.GeneratedMessage $_createMessage() => Language._();
  @$core.override
  Language createEmptyInstance() => Language._();
  @$core.pragma('dart2js:noInline')
  static Language getDefault() => _defaultInstance ??=
      $pb.GeneratedMessage.$_defaultFor<Language>(Language.$_createMessage);
  static Language? _defaultInstance;

  @$pb.TagNumber(1)
  $core.String get id => $_getSZ(0);
  @$pb.TagNumber(1)
  set id($core.String value) => $_setString(0, value);
  @$pb.TagNumber(1)
  $core.bool hasId() => $_has(0);
  @$pb.TagNumber(1)
  void clearId() => $_clearField(1);

  @$pb.TagNumber(2)
  $core.String get code => $_getSZ(1);
  @$pb.TagNumber(2)
  set code($core.String value) => $_setString(1, value);
  @$pb.TagNumber(2)
  $core.bool hasCode() => $_has(1);
  @$pb.TagNumber(2)
  void clearCode() => $_clearField(2);

  @$pb.TagNumber(3)
  $core.String get name => $_getSZ(2);
  @$pb.TagNumber(3)
  set name($core.String value) => $_setString(2, value);
  @$pb.TagNumber(3)
  $core.bool hasName() => $_has(2);
  @$pb.TagNumber(3)
  void clearName() => $_clearField(3);

  @$pb.TagNumber(4)
  $0.Struct get extra => $_getN(3);
  @$pb.TagNumber(4)
  set extra($0.Struct value) => $_setField(4, value);
  @$pb.TagNumber(4)
  $core.bool hasExtra() => $_has(3);
  @$pb.TagNumber(4)
  void clearExtra() => $_clearField(4);
  @$pb.TagNumber(4)
  $0.Struct ensureExtra() => $_ensure(3);
}

/// TemplateData represents localized content for a notification template.
/// Each template can have multiple TemplateData entries for different languages.
class TemplateData extends $pb.GeneratedMessage {
  factory TemplateData({
    $core.String? id,
    $core.String? type,
    $core.String? detail,
    Language? language,
  }) {
    final result = TemplateData._();
    if (id != null) result.id = id;
    if (type != null) result.type = type;
    if (detail != null) result.detail = detail;
    if (language != null) result.language = language;
    return result;
  }

  TemplateData._();

  factory TemplateData.fromBuffer($core.List<$core.int> data,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      TemplateData()..mergeFromBuffer(data, registry);
  factory TemplateData.fromJson($core.String json,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      TemplateData()..mergeFromJson(json, registry);

  static final $pb.BuilderInfo _i = $pb.BuilderInfo(
      _omitMessageNames ? '' : 'TemplateData',
      package:
          const $pb.PackageName(_omitMessageNames ? '' : 'notification.v1'),
      createEmptyInstance: TemplateData.$_createMessage)
    ..aOS(1, _omitFieldNames ? '' : 'id')
    ..aOS(2, _omitFieldNames ? '' : 'type')
    ..aOS(3, _omitFieldNames ? '' : 'detail')
    ..aOM<Language>(4, _omitFieldNames ? '' : 'language',
        subBuilder: Language.$_createMessage)
    ..hasRequiredFields = false;

  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  TemplateData clone() => deepCopy();
  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  TemplateData copyWith(void Function(TemplateData) updates) =>
      super.copyWith((message) => updates(message as TemplateData))
          as TemplateData;

  @$core.override
  $pb.BuilderInfo get info_ => _i;

  @$core.pragma('dart2js:noInline')
  @$core.Deprecated('Use TemplateData() / TemplateData.new instead')
  static TemplateData create() => TemplateData._();
  static $pb.GeneratedMessage $_createMessage() => TemplateData._();
  @$core.override
  TemplateData createEmptyInstance() => TemplateData._();
  @$core.pragma('dart2js:noInline')
  static TemplateData getDefault() =>
      _defaultInstance ??= $pb.GeneratedMessage.$_defaultFor<TemplateData>(
          TemplateData.$_createMessage);
  static TemplateData? _defaultInstance;

  @$pb.TagNumber(1)
  $core.String get id => $_getSZ(0);
  @$pb.TagNumber(1)
  set id($core.String value) => $_setString(0, value);
  @$pb.TagNumber(1)
  $core.bool hasId() => $_has(0);
  @$pb.TagNumber(1)
  void clearId() => $_clearField(1);

  @$pb.TagNumber(2)
  $core.String get type => $_getSZ(1);
  @$pb.TagNumber(2)
  set type($core.String value) => $_setString(1, value);
  @$pb.TagNumber(2)
  $core.bool hasType() => $_has(1);
  @$pb.TagNumber(2)
  void clearType() => $_clearField(2);

  @$pb.TagNumber(3)
  $core.String get detail => $_getSZ(2);
  @$pb.TagNumber(3)
  set detail($core.String value) => $_setString(2, value);
  @$pb.TagNumber(3)
  $core.bool hasDetail() => $_has(2);
  @$pb.TagNumber(3)
  void clearDetail() => $_clearField(3);

  @$pb.TagNumber(4)
  Language get language => $_getN(3);
  @$pb.TagNumber(4)
  set language(Language value) => $_setField(4, value);
  @$pb.TagNumber(4)
  $core.bool hasLanguage() => $_has(3);
  @$pb.TagNumber(4)
  void clearLanguage() => $_clearField(4);
  @$pb.TagNumber(4)
  Language ensureLanguage() => $_ensure(3);
}

/// Template represents a notification template with localized content.
/// Templates enable consistent, reusable notification formatting.
class Template extends $pb.GeneratedMessage {
  factory Template({
    $core.String? id,
    $core.String? name,
    $core.Iterable<TemplateData>? data,
    $0.Struct? extra,
  }) {
    final result = Template._();
    if (id != null) result.id = id;
    if (name != null) result.name = name;
    if (data != null) result.data.addAll(data);
    if (extra != null) result.extra = extra;
    return result;
  }

  Template._();

  factory Template.fromBuffer($core.List<$core.int> data,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      Template()..mergeFromBuffer(data, registry);
  factory Template.fromJson($core.String json,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      Template()..mergeFromJson(json, registry);

  static final $pb.BuilderInfo _i = $pb.BuilderInfo(
      _omitMessageNames ? '' : 'Template',
      package:
          const $pb.PackageName(_omitMessageNames ? '' : 'notification.v1'),
      createEmptyInstance: Template.$_createMessage)
    ..aOS(1, _omitFieldNames ? '' : 'id')
    ..aOS(2, _omitFieldNames ? '' : 'name')
    ..pPM<TemplateData>(4, _omitFieldNames ? '' : 'data',
        subBuilder: TemplateData.$_createMessage)
    ..aOM<$0.Struct>(5, _omitFieldNames ? '' : 'extra',
        subBuilder: $0.Struct.$_createMessage)
    ..hasRequiredFields = false;

  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  Template clone() => deepCopy();
  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  Template copyWith(void Function(Template) updates) =>
      super.copyWith((message) => updates(message as Template)) as Template;

  @$core.override
  $pb.BuilderInfo get info_ => _i;

  @$core.pragma('dart2js:noInline')
  @$core.Deprecated('Use Template() / Template.new instead')
  static Template create() => Template._();
  static $pb.GeneratedMessage $_createMessage() => Template._();
  @$core.override
  Template createEmptyInstance() => Template._();
  @$core.pragma('dart2js:noInline')
  static Template getDefault() => _defaultInstance ??=
      $pb.GeneratedMessage.$_defaultFor<Template>(Template.$_createMessage);
  static Template? _defaultInstance;

  @$pb.TagNumber(1)
  $core.String get id => $_getSZ(0);
  @$pb.TagNumber(1)
  set id($core.String value) => $_setString(0, value);
  @$pb.TagNumber(1)
  $core.bool hasId() => $_has(0);
  @$pb.TagNumber(1)
  void clearId() => $_clearField(1);

  @$pb.TagNumber(2)
  $core.String get name => $_getSZ(1);
  @$pb.TagNumber(2)
  set name($core.String value) => $_setString(1, value);
  @$pb.TagNumber(2)
  $core.bool hasName() => $_has(1);
  @$pb.TagNumber(2)
  void clearName() => $_clearField(2);

  @$pb.TagNumber(4)
  $pb.PbList<TemplateData> get data => $_getList(2);

  @$pb.TagNumber(5)
  $0.Struct get extra => $_getN(3);
  @$pb.TagNumber(5)
  set extra($0.Struct value) => $_setField(5, value);
  @$pb.TagNumber(5)
  $core.bool hasExtra() => $_has(3);
  @$pb.TagNumber(5)
  void clearExtra() => $_clearField(5);
  @$pb.TagNumber(5)
  $0.Struct ensureExtra() => $_ensure(3);
}

/// Notification represents a notification to be sent or received.
/// Supports multi-channel delivery (email, SMS, push, in-app) with templating.
class Notification extends $pb.GeneratedMessage {
  factory Notification({
    $core.String? id,
    $core.String? parentId,
    $1.ContactLink? source,
    $1.ContactLink? recipient,
    $core.String? type,
    $core.String? template,
    $0.Struct? payload,
    $core.String? data,
    $core.String? language,
    $core.bool? outBound,
    $core.bool? autoRelease,
    $core.String? routeId,
    $1.StatusResponse? status,
    $0.Struct? extras,
    PRIORITY? priority,
    $core.Iterable<Attachment>? attachments,
  }) {
    final result = Notification._();
    if (id != null) result.id = id;
    if (parentId != null) result.parentId = parentId;
    if (source != null) result.source = source;
    if (recipient != null) result.recipient = recipient;
    if (type != null) result.type = type;
    if (template != null) result.template = template;
    if (payload != null) result.payload = payload;
    if (data != null) result.data = data;
    if (language != null) result.language = language;
    if (outBound != null) result.outBound = outBound;
    if (autoRelease != null) result.autoRelease = autoRelease;
    if (routeId != null) result.routeId = routeId;
    if (status != null) result.status = status;
    if (extras != null) result.extras = extras;
    if (priority != null) result.priority = priority;
    if (attachments != null) result.attachments.addAll(attachments);
    return result;
  }

  Notification._();

  factory Notification.fromBuffer($core.List<$core.int> data,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      Notification()..mergeFromBuffer(data, registry);
  factory Notification.fromJson($core.String json,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      Notification()..mergeFromJson(json, registry);

  static final $pb.BuilderInfo _i = $pb.BuilderInfo(
      _omitMessageNames ? '' : 'Notification',
      package:
          const $pb.PackageName(_omitMessageNames ? '' : 'notification.v1'),
      createEmptyInstance: Notification.$_createMessage)
    ..aOS(1, _omitFieldNames ? '' : 'id')
    ..aOS(2, _omitFieldNames ? '' : 'parentId')
    ..aOM<$1.ContactLink>(3, _omitFieldNames ? '' : 'source',
        subBuilder: $1.ContactLink.$_createMessage)
    ..aOM<$1.ContactLink>(4, _omitFieldNames ? '' : 'recipient',
        subBuilder: $1.ContactLink.$_createMessage)
    ..aOS(6, _omitFieldNames ? '' : 'type')
    ..aOS(7, _omitFieldNames ? '' : 'template')
    ..aOM<$0.Struct>(8, _omitFieldNames ? '' : 'payload',
        subBuilder: $0.Struct.$_createMessage)
    ..aOS(9, _omitFieldNames ? '' : 'data')
    ..aOS(10, _omitFieldNames ? '' : 'language')
    ..aOB(11, _omitFieldNames ? '' : 'outBound')
    ..aOB(12, _omitFieldNames ? '' : 'autoRelease')
    ..aOS(13, _omitFieldNames ? '' : 'routeId')
    ..aOM<$1.StatusResponse>(14, _omitFieldNames ? '' : 'status',
        subBuilder: $1.StatusResponse.$_createMessage)
    ..aOM<$0.Struct>(15, _omitFieldNames ? '' : 'extras',
        subBuilder: $0.Struct.$_createMessage)
    ..aE<PRIORITY>(16, _omitFieldNames ? '' : 'priority',
        enumValues: PRIORITY.values)
    ..pPM<Attachment>(17, _omitFieldNames ? '' : 'attachments',
        subBuilder: Attachment.$_createMessage)
    ..hasRequiredFields = false;

  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  Notification clone() => deepCopy();
  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  Notification copyWith(void Function(Notification) updates) =>
      super.copyWith((message) => updates(message as Notification))
          as Notification;

  @$core.override
  $pb.BuilderInfo get info_ => _i;

  @$core.pragma('dart2js:noInline')
  @$core.Deprecated('Use Notification() / Notification.new instead')
  static Notification create() => Notification._();
  static $pb.GeneratedMessage $_createMessage() => Notification._();
  @$core.override
  Notification createEmptyInstance() => Notification._();
  @$core.pragma('dart2js:noInline')
  static Notification getDefault() =>
      _defaultInstance ??= $pb.GeneratedMessage.$_defaultFor<Notification>(
          Notification.$_createMessage);
  static Notification? _defaultInstance;

  @$pb.TagNumber(1)
  $core.String get id => $_getSZ(0);
  @$pb.TagNumber(1)
  set id($core.String value) => $_setString(0, value);
  @$pb.TagNumber(1)
  $core.bool hasId() => $_has(0);
  @$pb.TagNumber(1)
  void clearId() => $_clearField(1);

  @$pb.TagNumber(2)
  $core.String get parentId => $_getSZ(1);
  @$pb.TagNumber(2)
  set parentId($core.String value) => $_setString(1, value);
  @$pb.TagNumber(2)
  $core.bool hasParentId() => $_has(1);
  @$pb.TagNumber(2)
  void clearParentId() => $_clearField(2);

  @$pb.TagNumber(3)
  $1.ContactLink get source => $_getN(2);
  @$pb.TagNumber(3)
  set source($1.ContactLink value) => $_setField(3, value);
  @$pb.TagNumber(3)
  $core.bool hasSource() => $_has(2);
  @$pb.TagNumber(3)
  void clearSource() => $_clearField(3);
  @$pb.TagNumber(3)
  $1.ContactLink ensureSource() => $_ensure(2);

  @$pb.TagNumber(4)
  $1.ContactLink get recipient => $_getN(3);
  @$pb.TagNumber(4)
  set recipient($1.ContactLink value) => $_setField(4, value);
  @$pb.TagNumber(4)
  $core.bool hasRecipient() => $_has(3);
  @$pb.TagNumber(4)
  void clearRecipient() => $_clearField(4);
  @$pb.TagNumber(4)
  $1.ContactLink ensureRecipient() => $_ensure(3);

  @$pb.TagNumber(6)
  $core.String get type => $_getSZ(4);
  @$pb.TagNumber(6)
  set type($core.String value) => $_setString(4, value);
  @$pb.TagNumber(6)
  $core.bool hasType() => $_has(4);
  @$pb.TagNumber(6)
  void clearType() => $_clearField(6);

  @$pb.TagNumber(7)
  $core.String get template => $_getSZ(5);
  @$pb.TagNumber(7)
  set template($core.String value) => $_setString(5, value);
  @$pb.TagNumber(7)
  $core.bool hasTemplate() => $_has(5);
  @$pb.TagNumber(7)
  void clearTemplate() => $_clearField(7);

  @$pb.TagNumber(8)
  $0.Struct get payload => $_getN(6);
  @$pb.TagNumber(8)
  set payload($0.Struct value) => $_setField(8, value);
  @$pb.TagNumber(8)
  $core.bool hasPayload() => $_has(6);
  @$pb.TagNumber(8)
  void clearPayload() => $_clearField(8);
  @$pb.TagNumber(8)
  $0.Struct ensurePayload() => $_ensure(6);

  @$pb.TagNumber(9)
  $core.String get data => $_getSZ(7);
  @$pb.TagNumber(9)
  set data($core.String value) => $_setString(7, value);
  @$pb.TagNumber(9)
  $core.bool hasData() => $_has(7);
  @$pb.TagNumber(9)
  void clearData() => $_clearField(9);

  @$pb.TagNumber(10)
  $core.String get language => $_getSZ(8);
  @$pb.TagNumber(10)
  set language($core.String value) => $_setString(8, value);
  @$pb.TagNumber(10)
  $core.bool hasLanguage() => $_has(8);
  @$pb.TagNumber(10)
  void clearLanguage() => $_clearField(10);

  @$pb.TagNumber(11)
  $core.bool get outBound => $_getBF(9);
  @$pb.TagNumber(11)
  set outBound($core.bool value) => $_setBool(9, value);
  @$pb.TagNumber(11)
  $core.bool hasOutBound() => $_has(9);
  @$pb.TagNumber(11)
  void clearOutBound() => $_clearField(11);

  @$pb.TagNumber(12)
  $core.bool get autoRelease => $_getBF(10);
  @$pb.TagNumber(12)
  set autoRelease($core.bool value) => $_setBool(10, value);
  @$pb.TagNumber(12)
  $core.bool hasAutoRelease() => $_has(10);
  @$pb.TagNumber(12)
  void clearAutoRelease() => $_clearField(12);

  @$pb.TagNumber(13)
  $core.String get routeId => $_getSZ(11);
  @$pb.TagNumber(13)
  set routeId($core.String value) => $_setString(11, value);
  @$pb.TagNumber(13)
  $core.bool hasRouteId() => $_has(11);
  @$pb.TagNumber(13)
  void clearRouteId() => $_clearField(13);

  @$pb.TagNumber(14)
  $1.StatusResponse get status => $_getN(12);
  @$pb.TagNumber(14)
  set status($1.StatusResponse value) => $_setField(14, value);
  @$pb.TagNumber(14)
  $core.bool hasStatus() => $_has(12);
  @$pb.TagNumber(14)
  void clearStatus() => $_clearField(14);
  @$pb.TagNumber(14)
  $1.StatusResponse ensureStatus() => $_ensure(12);

  @$pb.TagNumber(15)
  $0.Struct get extras => $_getN(13);
  @$pb.TagNumber(15)
  set extras($0.Struct value) => $_setField(15, value);
  @$pb.TagNumber(15)
  $core.bool hasExtras() => $_has(13);
  @$pb.TagNumber(15)
  void clearExtras() => $_clearField(15);
  @$pb.TagNumber(15)
  $0.Struct ensureExtras() => $_ensure(13);

  @$pb.TagNumber(16)
  PRIORITY get priority => $_getN(14);
  @$pb.TagNumber(16)
  set priority(PRIORITY value) => $_setField(16, value);
  @$pb.TagNumber(16)
  $core.bool hasPriority() => $_has(14);
  @$pb.TagNumber(16)
  void clearPriority() => $_clearField(16);

  /// Files delivered with the notification. Channels that cannot carry files ignore them.
  /// The service also enforces a total size limit across all attachments.
  @$pb.TagNumber(17)
  $pb.PbList<Attachment> get attachments => $_getList(15);
}

/// Attachment is a file delivered with a notification. Email sends each one as a MIME
/// part; a calendar with an iTIP method (content_type "text/calendar; method=REQUEST")
/// is also sent as the message's calendar alternative, so mail clients show an invite.
/// Allowed content types: text/calendar, application/ics, application/pdf, text/plain,
/// text/csv, image/png, image/jpeg, image/gif.
class Attachment extends $pb.GeneratedMessage {
  factory Attachment({
    $core.String? filename,
    $core.String? contentType,
    $core.List<$core.int>? data,
    $core.bool? inline,
    $core.String? contentId,
  }) {
    final result = Attachment._();
    if (filename != null) result.filename = filename;
    if (contentType != null) result.contentType = contentType;
    if (data != null) result.data = data;
    if (inline != null) result.inline = inline;
    if (contentId != null) result.contentId = contentId;
    return result;
  }

  Attachment._();

  factory Attachment.fromBuffer($core.List<$core.int> data,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      Attachment()..mergeFromBuffer(data, registry);
  factory Attachment.fromJson($core.String json,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      Attachment()..mergeFromJson(json, registry);

  static final $pb.BuilderInfo _i = $pb.BuilderInfo(
      _omitMessageNames ? '' : 'Attachment',
      package:
          const $pb.PackageName(_omitMessageNames ? '' : 'notification.v1'),
      createEmptyInstance: Attachment.$_createMessage)
    ..aOS(1, _omitFieldNames ? '' : 'filename')
    ..aOS(2, _omitFieldNames ? '' : 'contentType')
    ..a<$core.List<$core.int>>(
        3, _omitFieldNames ? '' : 'data', $pb.PbFieldType.OY)
    ..aOB(4, _omitFieldNames ? '' : 'inline')
    ..aOS(5, _omitFieldNames ? '' : 'contentId')
    ..hasRequiredFields = false;

  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  Attachment clone() => deepCopy();
  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  Attachment copyWith(void Function(Attachment) updates) =>
      super.copyWith((message) => updates(message as Attachment)) as Attachment;

  @$core.override
  $pb.BuilderInfo get info_ => _i;

  @$core.pragma('dart2js:noInline')
  @$core.Deprecated('Use Attachment() / Attachment.new instead')
  static Attachment create() => Attachment._();
  static $pb.GeneratedMessage $_createMessage() => Attachment._();
  @$core.override
  Attachment createEmptyInstance() => Attachment._();
  @$core.pragma('dart2js:noInline')
  static Attachment getDefault() => _defaultInstance ??=
      $pb.GeneratedMessage.$_defaultFor<Attachment>(Attachment.$_createMessage);
  static Attachment? _defaultInstance;

  /// File name shown to the recipient; a bare name, not a path.
  @$pb.TagNumber(1)
  $core.String get filename => $_getSZ(0);
  @$pb.TagNumber(1)
  set filename($core.String value) => $_setString(0, value);
  @$pb.TagNumber(1)
  $core.bool hasFilename() => $_has(0);
  @$pb.TagNumber(1)
  void clearFilename() => $_clearField(1);

  /// MIME content type, with parameters (e.g. "text/calendar; method=REQUEST").
  @$pb.TagNumber(2)
  $core.String get contentType => $_getSZ(1);
  @$pb.TagNumber(2)
  set contentType($core.String value) => $_setString(1, value);
  @$pb.TagNumber(2)
  $core.bool hasContentType() => $_has(1);
  @$pb.TagNumber(2)
  void clearContentType() => $_clearField(2);

  /// File content, at most 512 KiB.
  @$pb.TagNumber(3)
  $core.List<$core.int> get data => $_getN(2);
  @$pb.TagNumber(3)
  set data($core.List<$core.int> value) => $_setBytes(2, value);
  @$pb.TagNumber(3)
  $core.bool hasData() => $_has(2);
  @$pb.TagNumber(3)
  void clearData() => $_clearField(3);

  /// Embed the file in the message body (referenced from HTML as cid:<content_id>)
  /// instead of offering it as a download.
  @$pb.TagNumber(4)
  $core.bool get inline => $_getBF(3);
  @$pb.TagNumber(4)
  set inline($core.bool value) => $_setBool(3, value);
  @$pb.TagNumber(4)
  $core.bool hasInline() => $_has(3);
  @$pb.TagNumber(4)
  void clearInline() => $_clearField(4);

  /// Content-ID of an inline attachment, without angle brackets. Required when inline.
  @$pb.TagNumber(5)
  $core.String get contentId => $_getSZ(4);
  @$pb.TagNumber(5)
  set contentId($core.String value) => $_setString(4, value);
  @$pb.TagNumber(5)
  $core.bool hasContentId() => $_has(4);
  @$pb.TagNumber(5)
  void clearContentId() => $_clearField(5);
}

/// SearchResponse returns notifications matching search criteria.
class SearchResponse extends $pb.GeneratedMessage {
  factory SearchResponse({
    $core.Iterable<Notification>? data,
  }) {
    final result = SearchResponse._();
    if (data != null) result.data.addAll(data);
    return result;
  }

  SearchResponse._();

  factory SearchResponse.fromBuffer($core.List<$core.int> data,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      SearchResponse()..mergeFromBuffer(data, registry);
  factory SearchResponse.fromJson($core.String json,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      SearchResponse()..mergeFromJson(json, registry);

  static final $pb.BuilderInfo _i = $pb.BuilderInfo(
      _omitMessageNames ? '' : 'SearchResponse',
      package:
          const $pb.PackageName(_omitMessageNames ? '' : 'notification.v1'),
      createEmptyInstance: SearchResponse.$_createMessage)
    ..pPM<Notification>(1, _omitFieldNames ? '' : 'data',
        subBuilder: Notification.$_createMessage)
    ..hasRequiredFields = false;

  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  SearchResponse clone() => deepCopy();
  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  SearchResponse copyWith(void Function(SearchResponse) updates) =>
      super.copyWith((message) => updates(message as SearchResponse))
          as SearchResponse;

  @$core.override
  $pb.BuilderInfo get info_ => _i;

  @$core.pragma('dart2js:noInline')
  @$core.Deprecated('Use SearchResponse() / SearchResponse.new instead')
  static SearchResponse create() => SearchResponse._();
  static $pb.GeneratedMessage $_createMessage() => SearchResponse._();
  @$core.override
  SearchResponse createEmptyInstance() => SearchResponse._();
  @$core.pragma('dart2js:noInline')
  static SearchResponse getDefault() =>
      _defaultInstance ??= $pb.GeneratedMessage.$_defaultFor<SearchResponse>(
          SearchResponse.$_createMessage);
  static SearchResponse? _defaultInstance;

  @$pb.TagNumber(1)
  $pb.PbList<Notification> get data => $_getList(0);
}

/// SendRequest queues one or more notifications for delivery.
class SendRequest extends $pb.GeneratedMessage {
  factory SendRequest({
    $core.Iterable<Notification>? data,
  }) {
    final result = SendRequest._();
    if (data != null) result.data.addAll(data);
    return result;
  }

  SendRequest._();

  factory SendRequest.fromBuffer($core.List<$core.int> data,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      SendRequest()..mergeFromBuffer(data, registry);
  factory SendRequest.fromJson($core.String json,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      SendRequest()..mergeFromJson(json, registry);

  static final $pb.BuilderInfo _i = $pb.BuilderInfo(
      _omitMessageNames ? '' : 'SendRequest',
      package:
          const $pb.PackageName(_omitMessageNames ? '' : 'notification.v1'),
      createEmptyInstance: SendRequest.$_createMessage)
    ..pPM<Notification>(1, _omitFieldNames ? '' : 'data',
        subBuilder: Notification.$_createMessage)
    ..hasRequiredFields = false;

  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  SendRequest clone() => deepCopy();
  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  SendRequest copyWith(void Function(SendRequest) updates) =>
      super.copyWith((message) => updates(message as SendRequest))
          as SendRequest;

  @$core.override
  $pb.BuilderInfo get info_ => _i;

  @$core.pragma('dart2js:noInline')
  @$core.Deprecated('Use SendRequest() / SendRequest.new instead')
  static SendRequest create() => SendRequest._();
  static $pb.GeneratedMessage $_createMessage() => SendRequest._();
  @$core.override
  SendRequest createEmptyInstance() => SendRequest._();
  @$core.pragma('dart2js:noInline')
  static SendRequest getDefault() =>
      _defaultInstance ??= $pb.GeneratedMessage.$_defaultFor<SendRequest>(
          SendRequest.$_createMessage);
  static SendRequest? _defaultInstance;

  @$pb.TagNumber(1)
  $pb.PbList<Notification> get data => $_getList(0);
}

/// SendResponse returns the status of queued notifications.
class SendResponse extends $pb.GeneratedMessage {
  factory SendResponse({
    $core.Iterable<$1.StatusResponse>? data,
  }) {
    final result = SendResponse._();
    if (data != null) result.data.addAll(data);
    return result;
  }

  SendResponse._();

  factory SendResponse.fromBuffer($core.List<$core.int> data,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      SendResponse()..mergeFromBuffer(data, registry);
  factory SendResponse.fromJson($core.String json,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      SendResponse()..mergeFromJson(json, registry);

  static final $pb.BuilderInfo _i = $pb.BuilderInfo(
      _omitMessageNames ? '' : 'SendResponse',
      package:
          const $pb.PackageName(_omitMessageNames ? '' : 'notification.v1'),
      createEmptyInstance: SendResponse.$_createMessage)
    ..pPM<$1.StatusResponse>(1, _omitFieldNames ? '' : 'data',
        subBuilder: $1.StatusResponse.$_createMessage)
    ..hasRequiredFields = false;

  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  SendResponse clone() => deepCopy();
  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  SendResponse copyWith(void Function(SendResponse) updates) =>
      super.copyWith((message) => updates(message as SendResponse))
          as SendResponse;

  @$core.override
  $pb.BuilderInfo get info_ => _i;

  @$core.pragma('dart2js:noInline')
  @$core.Deprecated('Use SendResponse() / SendResponse.new instead')
  static SendResponse create() => SendResponse._();
  static $pb.GeneratedMessage $_createMessage() => SendResponse._();
  @$core.override
  SendResponse createEmptyInstance() => SendResponse._();
  @$core.pragma('dart2js:noInline')
  static SendResponse getDefault() =>
      _defaultInstance ??= $pb.GeneratedMessage.$_defaultFor<SendResponse>(
          SendResponse.$_createMessage);
  static SendResponse? _defaultInstance;

  @$pb.TagNumber(1)
  $pb.PbList<$1.StatusResponse> get data => $_getList(0);
}

/// ReleaseRequest releases queued notifications for immediate delivery.
/// Used for batch processing where notifications are queued first, then released together.
class ReleaseRequest extends $pb.GeneratedMessage {
  factory ReleaseRequest({
    $core.Iterable<$core.String>? id,
    $core.String? comment,
  }) {
    final result = ReleaseRequest._();
    if (id != null) result.id.addAll(id);
    if (comment != null) result.comment = comment;
    return result;
  }

  ReleaseRequest._();

  factory ReleaseRequest.fromBuffer($core.List<$core.int> data,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      ReleaseRequest()..mergeFromBuffer(data, registry);
  factory ReleaseRequest.fromJson($core.String json,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      ReleaseRequest()..mergeFromJson(json, registry);

  static final $pb.BuilderInfo _i = $pb.BuilderInfo(
      _omitMessageNames ? '' : 'ReleaseRequest',
      package:
          const $pb.PackageName(_omitMessageNames ? '' : 'notification.v1'),
      createEmptyInstance: ReleaseRequest.$_createMessage)
    ..pPS(1, _omitFieldNames ? '' : 'id')
    ..aOS(2, _omitFieldNames ? '' : 'comment')
    ..hasRequiredFields = false;

  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  ReleaseRequest clone() => deepCopy();
  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  ReleaseRequest copyWith(void Function(ReleaseRequest) updates) =>
      super.copyWith((message) => updates(message as ReleaseRequest))
          as ReleaseRequest;

  @$core.override
  $pb.BuilderInfo get info_ => _i;

  @$core.pragma('dart2js:noInline')
  @$core.Deprecated('Use ReleaseRequest() / ReleaseRequest.new instead')
  static ReleaseRequest create() => ReleaseRequest._();
  static $pb.GeneratedMessage $_createMessage() => ReleaseRequest._();
  @$core.override
  ReleaseRequest createEmptyInstance() => ReleaseRequest._();
  @$core.pragma('dart2js:noInline')
  static ReleaseRequest getDefault() =>
      _defaultInstance ??= $pb.GeneratedMessage.$_defaultFor<ReleaseRequest>(
          ReleaseRequest.$_createMessage);
  static ReleaseRequest? _defaultInstance;

  @$pb.TagNumber(1)
  $pb.PbList<$core.String> get id => $_getList(0);

  @$pb.TagNumber(2)
  $core.String get comment => $_getSZ(1);
  @$pb.TagNumber(2)
  set comment($core.String value) => $_setString(1, value);
  @$pb.TagNumber(2)
  $core.bool hasComment() => $_has(1);
  @$pb.TagNumber(2)
  void clearComment() => $_clearField(2);
}

/// ReleaseResponse returns the status of released notifications.
class ReleaseResponse extends $pb.GeneratedMessage {
  factory ReleaseResponse({
    $core.Iterable<$1.StatusResponse>? data,
  }) {
    final result = ReleaseResponse._();
    if (data != null) result.data.addAll(data);
    return result;
  }

  ReleaseResponse._();

  factory ReleaseResponse.fromBuffer($core.List<$core.int> data,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      ReleaseResponse()..mergeFromBuffer(data, registry);
  factory ReleaseResponse.fromJson($core.String json,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      ReleaseResponse()..mergeFromJson(json, registry);

  static final $pb.BuilderInfo _i = $pb.BuilderInfo(
      _omitMessageNames ? '' : 'ReleaseResponse',
      package:
          const $pb.PackageName(_omitMessageNames ? '' : 'notification.v1'),
      createEmptyInstance: ReleaseResponse.$_createMessage)
    ..pPM<$1.StatusResponse>(1, _omitFieldNames ? '' : 'data',
        subBuilder: $1.StatusResponse.$_createMessage)
    ..hasRequiredFields = false;

  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  ReleaseResponse clone() => deepCopy();
  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  ReleaseResponse copyWith(void Function(ReleaseResponse) updates) =>
      super.copyWith((message) => updates(message as ReleaseResponse))
          as ReleaseResponse;

  @$core.override
  $pb.BuilderInfo get info_ => _i;

  @$core.pragma('dart2js:noInline')
  @$core.Deprecated('Use ReleaseResponse() / ReleaseResponse.new instead')
  static ReleaseResponse create() => ReleaseResponse._();
  static $pb.GeneratedMessage $_createMessage() => ReleaseResponse._();
  @$core.override
  ReleaseResponse createEmptyInstance() => ReleaseResponse._();
  @$core.pragma('dart2js:noInline')
  static ReleaseResponse getDefault() =>
      _defaultInstance ??= $pb.GeneratedMessage.$_defaultFor<ReleaseResponse>(
          ReleaseResponse.$_createMessage);
  static ReleaseResponse? _defaultInstance;

  @$pb.TagNumber(1)
  $pb.PbList<$1.StatusResponse> get data => $_getList(0);
}

/// ReceiveRequest acknowledges receipt of notifications by the client.
/// Used for tracking delivery confirmation.
class ReceiveRequest extends $pb.GeneratedMessage {
  factory ReceiveRequest({
    $core.Iterable<Notification>? data,
  }) {
    final result = ReceiveRequest._();
    if (data != null) result.data.addAll(data);
    return result;
  }

  ReceiveRequest._();

  factory ReceiveRequest.fromBuffer($core.List<$core.int> data,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      ReceiveRequest()..mergeFromBuffer(data, registry);
  factory ReceiveRequest.fromJson($core.String json,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      ReceiveRequest()..mergeFromJson(json, registry);

  static final $pb.BuilderInfo _i = $pb.BuilderInfo(
      _omitMessageNames ? '' : 'ReceiveRequest',
      package:
          const $pb.PackageName(_omitMessageNames ? '' : 'notification.v1'),
      createEmptyInstance: ReceiveRequest.$_createMessage)
    ..pPM<Notification>(1, _omitFieldNames ? '' : 'data',
        subBuilder: Notification.$_createMessage)
    ..hasRequiredFields = false;

  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  ReceiveRequest clone() => deepCopy();
  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  ReceiveRequest copyWith(void Function(ReceiveRequest) updates) =>
      super.copyWith((message) => updates(message as ReceiveRequest))
          as ReceiveRequest;

  @$core.override
  $pb.BuilderInfo get info_ => _i;

  @$core.pragma('dart2js:noInline')
  @$core.Deprecated('Use ReceiveRequest() / ReceiveRequest.new instead')
  static ReceiveRequest create() => ReceiveRequest._();
  static $pb.GeneratedMessage $_createMessage() => ReceiveRequest._();
  @$core.override
  ReceiveRequest createEmptyInstance() => ReceiveRequest._();
  @$core.pragma('dart2js:noInline')
  static ReceiveRequest getDefault() =>
      _defaultInstance ??= $pb.GeneratedMessage.$_defaultFor<ReceiveRequest>(
          ReceiveRequest.$_createMessage);
  static ReceiveRequest? _defaultInstance;

  @$pb.TagNumber(1)
  $pb.PbList<Notification> get data => $_getList(0);
}

/// ReceiveResponse returns the status of acknowledged notifications.
class ReceiveResponse extends $pb.GeneratedMessage {
  factory ReceiveResponse({
    $core.Iterable<$1.StatusResponse>? data,
  }) {
    final result = ReceiveResponse._();
    if (data != null) result.data.addAll(data);
    return result;
  }

  ReceiveResponse._();

  factory ReceiveResponse.fromBuffer($core.List<$core.int> data,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      ReceiveResponse()..mergeFromBuffer(data, registry);
  factory ReceiveResponse.fromJson($core.String json,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      ReceiveResponse()..mergeFromJson(json, registry);

  static final $pb.BuilderInfo _i = $pb.BuilderInfo(
      _omitMessageNames ? '' : 'ReceiveResponse',
      package:
          const $pb.PackageName(_omitMessageNames ? '' : 'notification.v1'),
      createEmptyInstance: ReceiveResponse.$_createMessage)
    ..pPM<$1.StatusResponse>(1, _omitFieldNames ? '' : 'data',
        subBuilder: $1.StatusResponse.$_createMessage)
    ..hasRequiredFields = false;

  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  ReceiveResponse clone() => deepCopy();
  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  ReceiveResponse copyWith(void Function(ReceiveResponse) updates) =>
      super.copyWith((message) => updates(message as ReceiveResponse))
          as ReceiveResponse;

  @$core.override
  $pb.BuilderInfo get info_ => _i;

  @$core.pragma('dart2js:noInline')
  @$core.Deprecated('Use ReceiveResponse() / ReceiveResponse.new instead')
  static ReceiveResponse create() => ReceiveResponse._();
  static $pb.GeneratedMessage $_createMessage() => ReceiveResponse._();
  @$core.override
  ReceiveResponse createEmptyInstance() => ReceiveResponse._();
  @$core.pragma('dart2js:noInline')
  static ReceiveResponse getDefault() =>
      _defaultInstance ??= $pb.GeneratedMessage.$_defaultFor<ReceiveResponse>(
          ReceiveResponse.$_createMessage);
  static ReceiveResponse? _defaultInstance;

  @$pb.TagNumber(1)
  $pb.PbList<$1.StatusResponse> get data => $_getList(0);
}

/// TemplateSearchRequest searches for notification templates.
class TemplateSearchRequest extends $pb.GeneratedMessage {
  factory TemplateSearchRequest({
    $core.String? query,
    $core.String? languageCode,
    $fixnum.Int64? page,
    $core.int? count,
  }) {
    final result = TemplateSearchRequest._();
    if (query != null) result.query = query;
    if (languageCode != null) result.languageCode = languageCode;
    if (page != null) result.page = page;
    if (count != null) result.count = count;
    return result;
  }

  TemplateSearchRequest._();

  factory TemplateSearchRequest.fromBuffer($core.List<$core.int> data,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      TemplateSearchRequest()..mergeFromBuffer(data, registry);
  factory TemplateSearchRequest.fromJson($core.String json,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      TemplateSearchRequest()..mergeFromJson(json, registry);

  static final $pb.BuilderInfo _i = $pb.BuilderInfo(
      _omitMessageNames ? '' : 'TemplateSearchRequest',
      package:
          const $pb.PackageName(_omitMessageNames ? '' : 'notification.v1'),
      createEmptyInstance: TemplateSearchRequest.$_createMessage)
    ..aOS(1, _omitFieldNames ? '' : 'query')
    ..aOS(2, _omitFieldNames ? '' : 'languageCode')
    ..aInt64(3, _omitFieldNames ? '' : 'page')
    ..aI(4, _omitFieldNames ? '' : 'count')
    ..hasRequiredFields = false;

  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  TemplateSearchRequest clone() => deepCopy();
  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  TemplateSearchRequest copyWith(
          void Function(TemplateSearchRequest) updates) =>
      super.copyWith((message) => updates(message as TemplateSearchRequest))
          as TemplateSearchRequest;

  @$core.override
  $pb.BuilderInfo get info_ => _i;

  @$core.pragma('dart2js:noInline')
  @$core.Deprecated(
      'Use TemplateSearchRequest() / TemplateSearchRequest.new instead')
  static TemplateSearchRequest create() => TemplateSearchRequest._();
  static $pb.GeneratedMessage $_createMessage() => TemplateSearchRequest._();
  @$core.override
  TemplateSearchRequest createEmptyInstance() => TemplateSearchRequest._();
  @$core.pragma('dart2js:noInline')
  static TemplateSearchRequest getDefault() => _defaultInstance ??=
      $pb.GeneratedMessage.$_defaultFor<TemplateSearchRequest>(
          TemplateSearchRequest.$_createMessage);
  static TemplateSearchRequest? _defaultInstance;

  @$pb.TagNumber(1)
  $core.String get query => $_getSZ(0);
  @$pb.TagNumber(1)
  set query($core.String value) => $_setString(0, value);
  @$pb.TagNumber(1)
  $core.bool hasQuery() => $_has(0);
  @$pb.TagNumber(1)
  void clearQuery() => $_clearField(1);

  @$pb.TagNumber(2)
  $core.String get languageCode => $_getSZ(1);
  @$pb.TagNumber(2)
  set languageCode($core.String value) => $_setString(1, value);
  @$pb.TagNumber(2)
  $core.bool hasLanguageCode() => $_has(1);
  @$pb.TagNumber(2)
  void clearLanguageCode() => $_clearField(2);

  @$pb.TagNumber(3)
  $fixnum.Int64 get page => $_getI64(2);
  @$pb.TagNumber(3)
  set page($fixnum.Int64 value) => $_setInt64(2, value);
  @$pb.TagNumber(3)
  $core.bool hasPage() => $_has(2);
  @$pb.TagNumber(3)
  void clearPage() => $_clearField(3);

  @$pb.TagNumber(4)
  $core.int get count => $_getIZ(3);
  @$pb.TagNumber(4)
  set count($core.int value) => $_setSignedInt32(3, value);
  @$pb.TagNumber(4)
  $core.bool hasCount() => $_has(3);
  @$pb.TagNumber(4)
  void clearCount() => $_clearField(4);
}

/// TemplateSearchResponse returns matching templates.
class TemplateSearchResponse extends $pb.GeneratedMessage {
  factory TemplateSearchResponse({
    $core.Iterable<Template>? data,
  }) {
    final result = TemplateSearchResponse._();
    if (data != null) result.data.addAll(data);
    return result;
  }

  TemplateSearchResponse._();

  factory TemplateSearchResponse.fromBuffer($core.List<$core.int> data,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      TemplateSearchResponse()..mergeFromBuffer(data, registry);
  factory TemplateSearchResponse.fromJson($core.String json,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      TemplateSearchResponse()..mergeFromJson(json, registry);

  static final $pb.BuilderInfo _i = $pb.BuilderInfo(
      _omitMessageNames ? '' : 'TemplateSearchResponse',
      package:
          const $pb.PackageName(_omitMessageNames ? '' : 'notification.v1'),
      createEmptyInstance: TemplateSearchResponse.$_createMessage)
    ..pPM<Template>(1, _omitFieldNames ? '' : 'data',
        subBuilder: Template.$_createMessage)
    ..hasRequiredFields = false;

  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  TemplateSearchResponse clone() => deepCopy();
  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  TemplateSearchResponse copyWith(
          void Function(TemplateSearchResponse) updates) =>
      super.copyWith((message) => updates(message as TemplateSearchResponse))
          as TemplateSearchResponse;

  @$core.override
  $pb.BuilderInfo get info_ => _i;

  @$core.pragma('dart2js:noInline')
  @$core.Deprecated(
      'Use TemplateSearchResponse() / TemplateSearchResponse.new instead')
  static TemplateSearchResponse create() => TemplateSearchResponse._();
  static $pb.GeneratedMessage $_createMessage() => TemplateSearchResponse._();
  @$core.override
  TemplateSearchResponse createEmptyInstance() => TemplateSearchResponse._();
  @$core.pragma('dart2js:noInline')
  static TemplateSearchResponse getDefault() => _defaultInstance ??=
      $pb.GeneratedMessage.$_defaultFor<TemplateSearchResponse>(
          TemplateSearchResponse.$_createMessage);
  static TemplateSearchResponse? _defaultInstance;

  @$pb.TagNumber(1)
  $pb.PbList<Template> get data => $_getList(0);
}

/// TemplateSaveRequest creates or updates a notification template.
class TemplateSaveRequest extends $pb.GeneratedMessage {
  factory TemplateSaveRequest({
    $core.String? name,
    $core.String? languageCode,
    $0.Struct? data,
    $0.Struct? extra,
  }) {
    final result = TemplateSaveRequest._();
    if (name != null) result.name = name;
    if (languageCode != null) result.languageCode = languageCode;
    if (data != null) result.data = data;
    if (extra != null) result.extra = extra;
    return result;
  }

  TemplateSaveRequest._();

  factory TemplateSaveRequest.fromBuffer($core.List<$core.int> data,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      TemplateSaveRequest()..mergeFromBuffer(data, registry);
  factory TemplateSaveRequest.fromJson($core.String json,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      TemplateSaveRequest()..mergeFromJson(json, registry);

  static final $pb.BuilderInfo _i = $pb.BuilderInfo(
      _omitMessageNames ? '' : 'TemplateSaveRequest',
      package:
          const $pb.PackageName(_omitMessageNames ? '' : 'notification.v1'),
      createEmptyInstance: TemplateSaveRequest.$_createMessage)
    ..aOS(1, _omitFieldNames ? '' : 'name')
    ..aOS(2, _omitFieldNames ? '' : 'languageCode')
    ..aOM<$0.Struct>(3, _omitFieldNames ? '' : 'data',
        subBuilder: $0.Struct.$_createMessage)
    ..aOM<$0.Struct>(4, _omitFieldNames ? '' : 'extra',
        subBuilder: $0.Struct.$_createMessage)
    ..hasRequiredFields = false;

  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  TemplateSaveRequest clone() => deepCopy();
  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  TemplateSaveRequest copyWith(void Function(TemplateSaveRequest) updates) =>
      super.copyWith((message) => updates(message as TemplateSaveRequest))
          as TemplateSaveRequest;

  @$core.override
  $pb.BuilderInfo get info_ => _i;

  @$core.pragma('dart2js:noInline')
  @$core
      .Deprecated('Use TemplateSaveRequest() / TemplateSaveRequest.new instead')
  static TemplateSaveRequest create() => TemplateSaveRequest._();
  static $pb.GeneratedMessage $_createMessage() => TemplateSaveRequest._();
  @$core.override
  TemplateSaveRequest createEmptyInstance() => TemplateSaveRequest._();
  @$core.pragma('dart2js:noInline')
  static TemplateSaveRequest getDefault() => _defaultInstance ??=
      $pb.GeneratedMessage.$_defaultFor<TemplateSaveRequest>(
          TemplateSaveRequest.$_createMessage);
  static TemplateSaveRequest? _defaultInstance;

  @$pb.TagNumber(1)
  $core.String get name => $_getSZ(0);
  @$pb.TagNumber(1)
  set name($core.String value) => $_setString(0, value);
  @$pb.TagNumber(1)
  $core.bool hasName() => $_has(0);
  @$pb.TagNumber(1)
  void clearName() => $_clearField(1);

  @$pb.TagNumber(2)
  $core.String get languageCode => $_getSZ(1);
  @$pb.TagNumber(2)
  set languageCode($core.String value) => $_setString(1, value);
  @$pb.TagNumber(2)
  $core.bool hasLanguageCode() => $_has(1);
  @$pb.TagNumber(2)
  void clearLanguageCode() => $_clearField(2);

  @$pb.TagNumber(3)
  $0.Struct get data => $_getN(2);
  @$pb.TagNumber(3)
  set data($0.Struct value) => $_setField(3, value);
  @$pb.TagNumber(3)
  $core.bool hasData() => $_has(2);
  @$pb.TagNumber(3)
  void clearData() => $_clearField(3);
  @$pb.TagNumber(3)
  $0.Struct ensureData() => $_ensure(2);

  @$pb.TagNumber(4)
  $0.Struct get extra => $_getN(3);
  @$pb.TagNumber(4)
  set extra($0.Struct value) => $_setField(4, value);
  @$pb.TagNumber(4)
  $core.bool hasExtra() => $_has(3);
  @$pb.TagNumber(4)
  void clearExtra() => $_clearField(4);
  @$pb.TagNumber(4)
  $0.Struct ensureExtra() => $_ensure(3);
}

/// TemplateSaveResponse returns the saved template.
class TemplateSaveResponse extends $pb.GeneratedMessage {
  factory TemplateSaveResponse({
    Template? data,
  }) {
    final result = TemplateSaveResponse._();
    if (data != null) result.data = data;
    return result;
  }

  TemplateSaveResponse._();

  factory TemplateSaveResponse.fromBuffer($core.List<$core.int> data,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      TemplateSaveResponse()..mergeFromBuffer(data, registry);
  factory TemplateSaveResponse.fromJson($core.String json,
          [$pb.ExtensionRegistry registry = $pb.ExtensionRegistry.EMPTY]) =>
      TemplateSaveResponse()..mergeFromJson(json, registry);

  static final $pb.BuilderInfo _i = $pb.BuilderInfo(
      _omitMessageNames ? '' : 'TemplateSaveResponse',
      package:
          const $pb.PackageName(_omitMessageNames ? '' : 'notification.v1'),
      createEmptyInstance: TemplateSaveResponse.$_createMessage)
    ..aOM<Template>(1, _omitFieldNames ? '' : 'data',
        subBuilder: Template.$_createMessage)
    ..hasRequiredFields = false;

  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  TemplateSaveResponse clone() => deepCopy();
  @$core.Deprecated('See https://github.com/google/protobuf.dart/issues/998.')
  TemplateSaveResponse copyWith(void Function(TemplateSaveResponse) updates) =>
      super.copyWith((message) => updates(message as TemplateSaveResponse))
          as TemplateSaveResponse;

  @$core.override
  $pb.BuilderInfo get info_ => _i;

  @$core.pragma('dart2js:noInline')
  @$core.Deprecated(
      'Use TemplateSaveResponse() / TemplateSaveResponse.new instead')
  static TemplateSaveResponse create() => TemplateSaveResponse._();
  static $pb.GeneratedMessage $_createMessage() => TemplateSaveResponse._();
  @$core.override
  TemplateSaveResponse createEmptyInstance() => TemplateSaveResponse._();
  @$core.pragma('dart2js:noInline')
  static TemplateSaveResponse getDefault() => _defaultInstance ??=
      $pb.GeneratedMessage.$_defaultFor<TemplateSaveResponse>(
          TemplateSaveResponse.$_createMessage);
  static TemplateSaveResponse? _defaultInstance;

  @$pb.TagNumber(1)
  Template get data => $_getN(0);
  @$pb.TagNumber(1)
  set data(Template value) => $_setField(1, value);
  @$pb.TagNumber(1)
  $core.bool hasData() => $_has(0);
  @$pb.TagNumber(1)
  void clearData() => $_clearField(1);
  @$pb.TagNumber(1)
  Template ensureData() => $_ensure(0);
}

/// NotificationService provides multi-channel notification delivery.
/// All RPCs require authentication via Bearer token unless otherwise specified.
class NotificationServiceApi {
  final $pb.RpcClient _client;

  NotificationServiceApi(this._client);

  /// Send queues one or more notifications for delivery.
  /// Notifications can be auto-released or manually released via the Release RPC.
  $async.Future<SendResponse> send(
          $pb.ClientContext? ctx, SendRequest request) =>
      _client.invoke<SendResponse>(
          ctx, 'NotificationService', 'Send', request, SendResponse());

  /// Release triggers delivery of queued notifications.
  /// Used for batch processing where notifications are queued first, then released together.
  $async.Future<ReleaseResponse> release(
          $pb.ClientContext? ctx, ReleaseRequest request) =>
      _client.invoke<ReleaseResponse>(
          ctx, 'NotificationService', 'Release', request, ReleaseResponse());

  /// Receive acknowledges receipt of notifications by the client.
  /// Used for tracking delivery confirmation and read receipts.
  $async.Future<ReceiveResponse> receive(
          $pb.ClientContext? ctx, ReceiveRequest request) =>
      _client.invoke<ReceiveResponse>(
          ctx, 'NotificationService', 'Receive', request, ReceiveResponse());

  /// Search finds notifications matching specified criteria.
  /// Supports filtering by date range, type, status, and custom properties.
  $async.Future<SearchResponse> search(
          $pb.ClientContext? ctx, $1.SearchRequest request) =>
      _client.invoke<SearchResponse>(
          ctx, 'NotificationService', 'Search', request, SearchResponse());

  /// Status retrieves the current status of a notification.
  /// Returns delivery status, timestamps, and error information if applicable.
  $async.Future<$1.StatusResponse> status(
          $pb.ClientContext? ctx, $1.StatusRequest request) =>
      _client.invoke<$1.StatusResponse>(
          ctx, 'NotificationService', 'Status', request, $1.StatusResponse());

  /// StatusUpdate updates the status of a notification.
  /// Used by delivery workers to update notification state during processing.
  $async.Future<$1.StatusUpdateResponse> statusUpdate(
          $pb.ClientContext? ctx, $1.StatusUpdateRequest request) =>
      _client.invoke<$1.StatusUpdateResponse>(ctx, 'NotificationService',
          'StatusUpdate', request, $1.StatusUpdateResponse());

  /// TemplateSearch finds notification templates matching specified criteria.
  /// Supports filtering by language and template name.
  $async.Future<TemplateSearchResponse> templateSearch(
          $pb.ClientContext? ctx, TemplateSearchRequest request) =>
      _client.invoke<TemplateSearchResponse>(ctx, 'NotificationService',
          'TemplateSearch', request, TemplateSearchResponse());

  /// TemplateSave creates or updates a notification template.
  /// Templates enable consistent, reusable notification formatting with localization.
  $async.Future<TemplateSaveResponse> templateSave(
          $pb.ClientContext? ctx, TemplateSaveRequest request) =>
      _client.invoke<TemplateSaveResponse>(ctx, 'NotificationService',
          'TemplateSave', request, TemplateSaveResponse());
}

const $core.bool _omitFieldNames =
    $core.bool.fromEnvironment('protobuf.omit_field_names');
const $core.bool _omitMessageNames =
    $core.bool.fromEnvironment('protobuf.omit_message_names');
