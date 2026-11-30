-- Data fix: template_data rows whose tenancy differs from their template's.
--
-- Before service-notification v1.25.7, TemplateSave found templates by name in any
-- partition. A service saving with another partition's tenancy headers (opportunities'
-- setup) updated the root partition's template, and every body type that template
-- did not have yet was created stamped with the caller's tenancy, sometimes against
-- the caller's own language row. Language rows are per partition, so retagging those
-- rows alone can leave two bodies of the same type and language code on one template
-- (one against root's "en", one against the caller's "en").
--
-- This script makes every live body row carry its template's tenancy, with at most one
-- body per (template, type, language code):
--   1. a stray row is soft-deleted when the template's own partition already has a body
--      of that type and language code (the template partition's content is kept);
--   2. among several stray rows for one (template, type, language code), the most
--      recently modified is kept and the others soft-deleted;
--   3. the remaining stray rows are repointed to the template partition's language row
--      of the same code (when there is one) and retagged to the template's tenancy.
--
-- It is idempotent: a second run changes nothing. Run the report query first and keep
-- its output. Tested by TestTemplateDataTenancyDataFix in
-- apps/default/service/repository.

-- Report (read only): the rows the fix touches.
-- SELECT t.id AS template_id, t.name, t.tenant_id AS template_tenant, t.partition_id AS template_partition,
--        td.id AS data_id, td.type, l.code, td.language_id, td.tenant_id, td.partition_id, td.modified_at
-- FROM template_data td
-- JOIN templates t ON t.id = td.template_id
-- JOIN languages l ON l.id = td.language_id
-- WHERE td.deleted_at IS NULL
--   AND (td.tenant_id, td.partition_id) IS DISTINCT FROM (t.tenant_id, t.partition_id)
-- ORDER BY t.name, td.type, l.code;

BEGIN;

-- 1. Stray rows duplicating a body the template's own partition has.
UPDATE template_data td
SET deleted_at = now(), modified_at = now()
FROM templates t, languages sl
WHERE t.id = td.template_id
  AND sl.id = td.language_id
  AND td.deleted_at IS NULL
  AND (td.tenant_id, td.partition_id) IS DISTINCT FROM (t.tenant_id, t.partition_id)
  AND EXISTS (
      SELECT 1
      FROM template_data keep
      JOIN languages kl ON kl.id = keep.language_id
      WHERE keep.template_id = td.template_id
        AND keep.type = td.type
        AND keep.deleted_at IS NULL
        AND kl.code = sl.code
        AND keep.tenant_id = t.tenant_id
        AND keep.partition_id = t.partition_id);

-- 2. Several stray rows for one (template, type, language code): keep the newest.
UPDATE template_data td
SET deleted_at = now(), modified_at = now()
FROM (
    SELECT s.id,
           row_number() OVER (
               PARTITION BY s.template_id, s.type, l.code
               ORDER BY s.modified_at DESC, s.created_at DESC, s.id DESC
           ) AS rn
    FROM template_data s
    JOIN templates t ON t.id = s.template_id
    JOIN languages l ON l.id = s.language_id
    WHERE s.deleted_at IS NULL
      AND (s.tenant_id, s.partition_id) IS DISTINCT FROM (t.tenant_id, t.partition_id)
) ranked
WHERE td.id = ranked.id
  AND ranked.rn > 1;

-- 3. Repoint the remaining stray rows to the template partition's language row of the
--    same code, when it has one, and retag them to the template's tenancy.
UPDATE template_data td
SET language_id = COALESCE((
        SELECT ol.id
        FROM languages ol
        WHERE ol.code = sl.code
          AND ol.tenant_id = t.tenant_id
          AND ol.partition_id = t.partition_id
          AND ol.deleted_at IS NULL
        ORDER BY ol.created_at, ol.id
        LIMIT 1), td.language_id),
    tenant_id = t.tenant_id,
    partition_id = t.partition_id,
    modified_at = now()
FROM templates t, languages sl
WHERE t.id = td.template_id
  AND sl.id = td.language_id
  AND td.deleted_at IS NULL
  AND (td.tenant_id, td.partition_id) IS DISTINCT FROM (t.tenant_id, t.partition_id);

COMMIT;
