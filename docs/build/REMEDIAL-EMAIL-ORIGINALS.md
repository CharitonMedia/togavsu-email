# Proposed module assignment: Email original preservation

Task ID: `b3-remedial-email-originals`.

Planning only. No product code until the exact task contract is locked and approved.

## Scope

Retain original raw MIME bytes as a core matter-folder file in addition to the readable HTML rendition and linked attachments; align filed email with the single Share with Client control.

## Acceptance

1. Filing stores the original raw MIME/.eml bytes in the core file store; a SHA-256 and size alone do not satisfy this criterion.
2. The readable HTML rendition remains available as a companion, and each attachment remains a separate core file linked to the original email document. Sender, recipients, subject, direction, sent/received timestamp, Message-ID and filing destination are preserved.
3. Replaying the same source message does not create duplicate originals, renditions or attachments; hashes and readback are verified.
4. New filed email documents default to Share with Client OFF. Remove `AttorneyOnly` as a second client-visibility control; staff use the core per-document switch.
5. Synthetic tests verify original MIME byte-for-byte readback, attachment links, message metadata, duplicate-safe retry and private default.

## Non-goals

No email provider redesign, mailbox migration execution, live client mail, release publication or deployment.
