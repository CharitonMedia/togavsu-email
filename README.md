# Togavsu Email

Every 5 minutes by default, Togavsu reads the firm's Gmail, Microsoft 365, Outlook.com, and IMAP mailboxes and files client mail and court notices to the right matter. Mail it can't place waits in the **Unfiled email** queue with the reason.

A filed message lands on the matter as an HTML copy, the original message as an `.eml` file with every header, and each attachment as its own file, with one note recording the filing; Doc Tender names and folders the files. Mail sent from a matter files its sent copy back there.

The module stores each message's cleaned-up text and a fingerprint of the original. At filing time it fetches the original from the mailbox again, checks that it still matches, and saves it on the matter unchanged. Reading a message in Togavsu never marks it read in the mailbox.

## Three kinds of account

| Account | Who connects it | After a clean filing, by default |
| --- | --- | --- |
| **Personal** | Anyone but an accountant or client, for their own mailbox; an admin can connect one for someone else | Gets a Filed label and stays put |
| **Filing** (for example clients@) | An admin | Deleted from the mailbox once the original is saved on the matter and the note is written |
| **Court** (the e-filing notice mailbox) | An admin | Marked read and moved to a Filed folder, the one choice a court account has. Sending starts off |

Personal mail shows only to its owner; admins can pause or remove any account. Filing accounts take plus addresses: mail to `filing+2026-0042@yourfirm.com` files to matter 2026-0042.

## How mail finds its matter

The module stops at the first test that decides:

1. **Already filed.** A message already on a matter is marked a duplicate.
2. **Plus address** (filing accounts). A matter number, a case number, or the last name of a client with exactly one matter that's open or on hold.
3. **Thread.** A reply follows a filed message to its matter while that matter is open or on hold.
4. **Court notice** (court accounts). First the full case number, checked against the client's last name in the caption; then the client's full name in the caption. Last, with **Let the model pick** on, the firm's AI provider picks among matters whose client shares the caption's surname.
5. **Address** (filing and personal accounts). The sender's or recipient's address has to belong to exactly one contact who is a party on exactly one open or on-hold matter. Firm addresses never count.

By default the case number patterns are Missouri's trial format (`26AB-CV00123-01`) and appellate format (`SC101234`, `ED112345`). A firm in another state changes them in settings. [docs/SPEC.md](docs/SPEC.md) has every rule, down to the reason each unplaced message records.

Unfiled mail gets matched again every hour, and whenever a matter or contact changes. Personal mail from a non-contact stays in the inbox, out of the queue.

## What it leaves alone

Mailbox rules, shared mailboxes opened by delegation, and the mailbox's own calendar and contacts stay outside the module. A filed court notice keeps its e-filing links live; the module doesn't download the documents behind them.

## Before you install

Get only what the firm's services need:

- **Gmail:** an OAuth client in your Google Cloud project, with its client ID and secret, for the `gmail.modify` scope.
- **Microsoft 365 or Outlook.com:** an app registration in Microsoft Entra, with its client ID and a client secret, for `Mail.ReadWrite`, `Mail.Send`, and `offline_access`.
- **IMAP/SMTP:** your mail server's name or address.

Register `https://<your Togavsu address>/m/email/oauth/callback` as the redirect URI in the Google client and the Microsoft app registration.

## Install and connect

1. Install **Email** from **Administrative > Modules and marketplace** with an admin sign-in. The signed file, `email.signed.json`, is also on this repository's release page for **Install from a file**.
2. Approve the permissions and outside addresses. Declining a required permission cancels the install.
3. In the Email card's **Settings**, enter the client IDs and secrets you have and any IMAP and SMTP servers.
4. Open **Communications > Mail**, then **Mail accounts**. **Connect Gmail** and **Connect Microsoft** open the provider's sign-in in its own window. **Connect IMAP/SMTP** asks for the port, the encryption type (TLS or STARTTLS), the login, and the password, and accepts only the servers named in settings.

Togavsu keeps passwords and sign-in tokens encrypted, out of the module's own records and logs. If you find a way to read stored passwords or someone else's mail, tell Chariton Media in private, as Togavsu's [SECURITY.md](https://github.com/CharitonMedia/togavsu/blob/main/SECURITY.md) explains.

A new account is read back 30 days by default. When a sign-in stops working, the status reads `needs_reauth` beside **Reconnect**, and one notice goes to the owner (for a firm or court account, the admin who connected it).

### Permissions and outside addresses

Of the eleven permissions, these three are optional:

| Permission | Declined, you lose |
| --- | --- |
| `ai:use` | The AI pick for court notices; those notices go to the queue |
| `modules:read` | The Outlook add-in |
| `mail:system` | Sending Togavsu's own mail through a connected account; SMTP keeps doing it |

Every outside address is optional; decline the Google or Microsoft hosts the firm doesn't use. Your own server is reached only at the **IMAP server** (ports 993 and 143) and **SMTP server** (ports 587, 465, and 25) in settings. Every connection is encrypted, by TLS from the start or by STARTTLS.

### Settings

Besides the values above, the card sets the Microsoft tenant (`organizations` by default). **Firm mail domains** can stay empty unless the firm sends from a domain no connected account uses. People named in **Filing summary recipients** get a summary of what was filed, at most one every 60 minutes by default.

**Record every send and deliver none** is for a staging copy of Togavsu; leave it off on the firm's real install.

### Taking Email out

An admin types `email` under **Remove** on the Email card to remove it. A reinstall finds the accounts and filings where removal left them. **Delete data** erases them instead, stored passwords and tokens included, once Togavsu has taken a fresh backup. Messages already filed on a matter aren't touched either way.

## Day to day

Unfiled mail waits under **Communications > Unfiled email**. **File** shows a preview beside a matter picker with suggestions first. To put a message off, **Defer** moves it to a Review-Later folder in the mailbox. **Dismiss** asks for a reason and, on a filing account, deletes the message. If the mailbox lost a message, **File without attachments** files the stored text and names the missing attachments in the note. The original message can't be saved in that case, and the note says so.

Send from **Quick create > New email** or **Email the client** on a matter. Attachments come from the matter's files, up to 20 MB in all.

## Togavsu's own mail

Password resets and notices go by the SMTP settings in **Administrative > Notifications and mail**. To route them through a connected account, mark it **System mail** on the Mail accounts tab, then turn on **Send Through Email Module** on that admin tab. If the marked account loses its connection, Togavsu falls back to SMTP, which works only while the SMTP settings stay filled in.

## The Outlook add-in

An admin downloads `manifest.xml` from the Mail accounts tab, with your Togavsu address already in it, and deploys it to the Microsoft 365 tenant or sideloads it. Outlook needs mailbox requirement set 1.14.

In Outlook, choose **Sign in** in the add-in and approve the device in Togavsu. The add-in suggests a matter for the open message; pick or confirm one and press **File**. In a reply, **File sent copy to matter** files what you send, as long as a filing account has plus addressing.

## Building and testing

The JSON API behind every Email screen lives under `/m/email/api/`; `/m/email/api/openapi.json` describes it.

```
gofmt -l .
go vet ./...
TOGAVSU_TEST_DATABASE_URL='postgres://postgres:pg@127.0.0.1:5432/postgres?sslmode=disable' go test -race -timeout 0 ./...
docker build -t togavsu-email .
```

The Postgres tests make a `togavsu_email` database and give each test its own schema. The `coresuite/` tests use coretest, which opens the real core on a fresh database, installs the signed package, and runs every acceptance criterion through that core. The one part the core can't carry yet, refusing a hard delete of a matter, is written out and skipped with the reason; the core has no operation for it. For what the URL needs, see the [module kit's testing section](https://github.com/CharitonMedia/togavsu/blob/main/docs/modules/MODULE-KIT.md#testing-with-coretest). A fake provider stands in for Gmail, Microsoft, and IMAP; no test reaches a real mail server.

Build the signed package with `email package -key <seed file> -out email.signed.json`. Make the seed file first; the [module kit](https://github.com/CharitonMedia/togavsu/blob/main/docs/modules/MODULE-KIT.md#cmdtogavsu-module) gives the `openssl` line. When a bug involves a message, describe it in your [issue](https://github.com/CharitonMedia/togavsu-email/issues) instead of pasting it.
