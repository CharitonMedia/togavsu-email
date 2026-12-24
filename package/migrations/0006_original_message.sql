-- The original message (.eml), saved on the matter as a core file beside the HTML copy.
-- Null for a message filed before originals were saved, and for one filed without
-- attachments because it was gone from the mailbox. The filed_messages view is unchanged.
ALTER TABLE filings ADD COLUMN eml_file_id TEXT NULL REFERENCES core.files (id) ON DELETE RESTRICT;
