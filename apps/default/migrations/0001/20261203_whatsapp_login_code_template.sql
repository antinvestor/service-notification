-- Copyright 2023-2026 Ant Investor Ltd
-- Sign-in codes over WhatsApp use the Meta authentication template stawi_login_code.
--
-- Outside WhatsApp's 24-hour window only an approved template is delivered, and the
-- platform has no SMS provider to fall back to, so the contact verification template
-- (template.profilev1.contact.verification) names the Meta authentication template:
-- body {{1}} = the code, copy-code button = the code, English and Swahili. Only added
-- when the template has no WhatsApp definition yet (an operator's own is kept).
UPDATE templates
SET extra = COALESCE(extra, '{}'::jsonb) || jsonb_build_object('whatsapp', jsonb_build_object(
        'name', 'stawi_login_code',
        'language', 'en',
        'languages', jsonb_build_object('en', 'en', 'sw', 'sw'),
        'params', jsonb_build_array('code'),
        'button_params', jsonb_build_array('code'))),
    modified_at = now()
WHERE id = '9bsv0s23l8og00vgjq90'
  AND NOT (COALESCE(extra, '{}'::jsonb) ? 'whatsapp');
