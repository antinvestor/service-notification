-- Copyright 2023-2026 Ant Investor Ltd
-- WhatsApp Meta templates are English only.
--
-- 20261203_whatsapp_login_code_template seeded stawi_login_code on the contact
-- verification template (template.profilev1.contact.verification) with English and
-- Swahili. Only the English template is submitted to Meta, so a Swahili contact must
-- be sent the en template rather than ask Meta for an unapproved sw one. Narrow the
-- definition to English, but only while it still holds exactly the seeded languages:
-- a definition an operator has since changed is kept.
UPDATE templates
SET extra = jsonb_set(
        jsonb_set(extra, '{whatsapp,languages}', jsonb_build_object('en', 'en')),
        '{whatsapp,language}', to_jsonb('en'::text)),
    modified_at = now()
WHERE id = '9bsv0s23l8og00vgjq90'
  AND extra -> 'whatsapp' ->> 'name' = 'stawi_login_code'
  AND extra -> 'whatsapp' -> 'languages' = jsonb_build_object('en', 'en', 'sw', 'sw');
