# Togavsu Email

A Togavsu module that connects the firm's existing mail (Gmail through the Gmail API,
Microsoft 365 and Outlook.com through Microsoft Graph, and any IMAP/SMTP server), reads
it, sends it and files it to matters. The spec is [docs/SPEC.md](docs/SPEC.md) (from the
core repo's `docs/modules/email/SPEC.md`), under section 7 of the initial modules PRD.
Listed free, by Chariton Media.

The module runs in its own container and reaches core records only through the core
API, with its module token, the viewer's context token, and the match tokens and filing
grants the core issues for background filing, so walls, roles and attorney-only rules
come from the core. It keeps its own rows in the `mod_email` schema through its own
database login and never stores raw mail: a message's bytes are fetched again from the
mailbox at filing time and checked against the stored SHA-256.

Mail credentials are never settings, files or columns. Admins (firm and court accounts)
and mailbox owners (personal accounts) enter them at runtime on the Mail accounts tab;
each IMAP password or OAuth token set goes straight to the core's module secret store
under `account/<account id>/<kind>`.

## What it does

- **Accounts:** personal, filing and court accounts, with an after-filing action each
  (label, move, delete on filing accounts only), pause, resume and remove. Gmail and
  Microsoft connect by OAuth with PKCE in a top-level window; IMAP takes host, ports,
  security and login.
- **Sync:** a polling loop per account, one run at a time under an advisory lock, with
  IMAP UID resume and UIDVALIDITY resets, Gmail history ids and Graph delta links.
  Reading never marks mail read. Trash, Junk, Drafts, Filed and Review-Later are never
  read.
- **Matching** (spec 8.3): plus-address token, thread, address, court case number with
  party corroboration, court caption names, and an optional model pick for court
  notices through the core's AI calls.
- **Filing:** an HTML copy with the body sanitized and links kept, each real attachment
  as its own file linked to the copy, one note, and the account's after-filing action
  once the note is written. Every step carries an idempotency key, so an interrupted
  filing resumes without duplicates.
- **Unfiled queue** with suggestions, file, defer, restore, dismiss with a reason, retry,
  and File without attachments when the mailbox no longer holds the message.
- **Compose:** quick email, reply, reply all and forward from a matter, with matter
  files attached and the sent copy filed back to the matter.
- **System mail:** the core's system mail through the account marked for it (CC-1).
- **Outlook add-in** (`outlook-addin/`) with device grants: suggest, file and plus
  addresses.
- **Search, Inbox and Unfiled widgets, the matter Mail tab and Recent mail panel, and the
  filing summary.**

Every action is a JSON endpoint under `/m/email/api/`, listed in
`/m/email/api/openapi.json`; the pages' forms post to the same endpoints.

## Layout

```
cmd/email/                 serve and package subcommands
email.go                   wiring: Config, New, Handler, Run, package files
internal/server/           pages, JSON API, queue, accounts, OAuth, hooks, add-in API
internal/syncer/           the polling loop, processing, re-match, notices, summary
internal/match/            the matching rules over the core's matchMail answer
internal/filing/           filing a message to a matter
internal/send/             MIME building, quick email, replies, system mail
internal/provider/         the adapter interface; gmail/, graph/, imapsmtp/, fake/
internal/smtpsend/         context-bound SMTP that requires TLS
internal/mailparse/        MIME parsing; internal/render/ the HTML sanitizer
internal/oauth/            PKCE, token exchange and refresh
internal/coreapi/          core API client
internal/store/            mod_email reads and writes
internal/packaging/        packaging and signing on the core's pkg/modulekit
internal/bootstrap/        the only environment reads
internal/kittest/          the installable package files and throwaway test keys
coresuite/                 acceptance suite on the real core (pkg/modulekit/coretest)
internal/fakecore/         in-memory core for tests
internal/pgtest/           scratch Postgres schema for tests
internal/testmail/         synthetic messages, a test SMTP listener and test certs
outlook-addin/             the add-in manifest template and task pane
package/                   togavsu-module.yaml, pending.yaml and migrations 0001 to 0005
```

## Build and test

```
gofmt -l .
go vet ./...
TOGAVSU_TEST_DATABASE_URL='postgres://postgres:pg@127.0.0.1:5432/postgres?sslmode=disable' go test -race -timeout 0 ./...
docker build -t togavsu-email .
```

The module requires the core (`github.com/CharitonMedia/togavsu`, pinned in go.mod) for
`pkg/modulekit` and `pkg/modulekit/coretest`; no replace directive or go.work is used.

The source passes the core's settings source check (`modulekit.CheckSource`, AC-030),
test-support packages included, and `internal/packaging` holds it to that. Only
`internal/bootstrap` reads the environment. Every fixed number (a spec rule, a protocol
or format limit, a UUID offset, a strconv base) is a named constant in its package's
`fixed.go`, spelled from `zero` and `one` as the core's matter-clock example does, and
HTTP codes are `http.Status*`. What a firm adjusts is a setting in the manifest, read
from the core with no default of the module's own.

The unit Postgres tests use one scratch `mod_email_<random>` schema per test in the
`togavsu_email` database. `coresuite/` composes the real core with coretest: it installs
the signed package (trusted key, install, approval on the Modules tab), serves the module
in process with the token, webhook secret and database login the core handed over, and
drives the acceptance criteria through it: accounts connected through the core's secret
store, sync, matching, filing, the queue, compose, the Outlook add-in with device grants
minted and revoked by the core, system mail routed by the core, notices, the summary,
and the court model pick against a local stand-in model. coretest makes and drops its
own databases and roles. The one criterion part the core can't carry yet (a refused hard
delete of a matter, for which the core has no operation) is written out and skipped with
the reason. Without `TOGAVSU_TEST_DATABASE_URL` the database tests skip.

No test reaches a real mail server or the network: mail comes from the fake mailbox set,
the go-imap v2 in-memory server, a local SMTP listener and `httptest` stand-ins of the
Gmail and Graph APIs, all on 127.0.0.1, with keys, certificates and tokens made at
runtime. The acceptance tests at the repo root still run on the fake core.

## Packaging and signing

```sh
email package -key <seed file> -out email.signed.json
```

The key file holds a base64 Ed25519 seed; the command prints the public key the admin
adds as a trusted signing key. The image digest in the manifest stays a placeholder.

`package/` keeps the whole package as the spec defines it, including the parts the
spec's core changes add. `package/pending.yaml` lists any such part with the CORE item it
waits on and one line on what it does. The pinned core now accepts every part that used
to wait there (`container.system_mail` and scope `mail:system`, CORE-05; scope
`module_secrets:write`, CORE-06; `notifications`, CORE-03; the `sidebar` section, icon,
order and badge, CORE-08; `device_connect`, CORE-28), so the list is empty.

The manifest's `network:` list names every outside address the module uses: Google's and
Microsoft's sign-in and mail APIs, and the firm's own mail server through the admin-only
**IMAP server** (`imap_host`, ports 993 and 143) and **SMTP server** (`smtp_host`, ports
587, 465 and 25) settings. IMAP/SMTP accounts must use those servers; the accounts API
defaults to them and refuses any other host. All outside traffic goes through the core's
proxy: HTTPS with `modulekit.HTTPClient`, IMAP and SMTP with `modulekit.DialProxy`.

The package command builds with the kit's `modulekit.BuildInstallable`: it holds back the
pending parts the pinned core refuses, runs the core's install checks on the rest, signs
it, and prints one line per held-back part with its CORE item (and one per pending entry
that held nothing back). A part the core accepts is never held back, so each returns on
its own when its CORE item lands, with no edit here. The command refuses to sign while the
core refuses anything `pending.yaml` doesn't cover; `pending.yaml` itself never ships. No
migration is held back: every statement installs on the pinned core.

`internal/packaging` builds and signs the package with a key made at runtime on every
test run, verifies the signature, and runs `modulekit.Check` on the signed files. It fails
when Build errors, when the core refuses a part `pending.yaml` misses, and when a pending
entry holds nothing back (take that entry out). CI also runs
`go run github.com/CharitonMedia/togavsu/cmd/togavsu-module check -installable package`.
Don't sign a release with `togavsu-module package -dir package`: that command reads every
file in the directory and would ship `package/files.go`, the Go file that embeds it. Use
`email package`, which packs the embedded files.

## License

Same as Togavsu: source-available terms modeled on the Business Source License 1.1. See
[LICENSE](LICENSE).
