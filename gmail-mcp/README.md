# gmail-mcp

One Gmail account as a remote MCP server for claude.ai, with the one thing the
hosted Gmail connector cannot do: **send from a verified "Send mail as" alias.**

The hosted connector always sends from the account's default address. Gmail's
API will send from any alias in `users.settings.sendAs` if the `From` header
names it, so this server exists to set that header, and to refuse every
address Gmail would otherwise silently replace.

- **Seven tools**: search, read, list aliases, draft, send, and two for
  uploading attachments. Bodies are plain text.
- **No telemetry, by construction.** Every outbound request goes through an
  allow list of four hosts ([`egress.go`](egress.go)). There is nowhere for
  telemetry to go.
- **Same shape as [`vault-mcp`](../vault-mcp/)**: Go, a WorkOS AuthKit resource
  server, Tailscale Funnel, no published ports.

## Tools

| Tool | Does | Notes |
|---|---|---|
| `search_threads` | Gmail search syntax; subject, last sender, date, snippet, unread | 1 to 25 results, paged |
| `read_thread` | Every message: headers, plain-text body, attachment names | Falls back to the HTML when the plain-text part is missing or empty. HTML is flattened with `golang.org/x/net/html`'s tokenizer: comments and hidden elements (`script`, `style`, `title`, `template`, `noscript`, frames) dropped, `<pre>` keeps its lines, and a table row holding no nested table goes on one line with cells joined by ` \| `; 20,000 characters a message (counted after flattening) and 100,000 a thread, with older messages cut to a snippet first |
| `list_send_as` | Aliases, which is default, and whether each is verified | Read-only |
| `create_draft` | A plain-text draft, optionally a reply, optionally `from` an alias, optionally with attachments | Sends nothing |
| `send_message` | The same, sent now | Cannot be undone |
| `create_upload` | A one-time URL to PUT a file to, for use as an attachment | Sends nothing; the URL lasts 10 minutes, a filled upload 30 or until a send uses it |
| `append_upload_chunk` | Fills an upload over MCP, in base64 chunks, for a client that cannot reach the URL | Sends nothing; one call at a time, at most 256 KB a chunk; chunk 0 gives the size, the last the SHA-256 |

`to`, `cc` and `bcc` take bare ASCII addresses only (`a@example.com`, not
`Alice <a@example.com>`, a quoted local part or `a@[10.0.0.1]`). A display
name is where header injection hides, a non-ASCII address is where a lookalike
hides, and a bare address is all a recipient field needs. Replies take
`reply_to_message_id`; the server sets `In-Reply-To`, `References`, the thread
id and a `Re:` subject from the original, so the reply lands in the thread.
Only well-formed message ids are carried over from the original, and
`References` is trimmed to the thread's root plus the nine most recent.

No labels, archive or delete. The hosted Gmail connector already does those;
this server adds only what it cannot. Attachments are here because the hosted
connector cannot send one from an alias.

### Attachments

`create_draft` and `send_message` take up to 10 attachments, 25 MB in all
(Gmail's limit), each one of:

- **`{"upload_id": "up_…", "filename": "…", "size": …, "sha256": "…"}`**, for
  any file that exists somewhere. Call `create_upload` with the filename (and
  optionally the type), PUT the file's bytes to the `upload_url` it returns,
  then name the id with the file's name, size and SHA-256. From an agent's
  shell:

  ```sh
  curl --fail-with-body -T orvis-waist-snap.jpeg 'https://gmail-mcp.<tailnet>.ts.net/uploads/…'
  sha256sum orvis-waist-snap.jpeg
  ```

  The PUT answers with a receipt: the size, the SHA-256 and the type the bytes
  look like. The rest is restated in the draft or send, and refused unless it
  matches the upload:
  - **filename** (required) and **size** put what is attached in the call's
    own arguments, which is what a person approving `send_message` sees. An id
    alone would show nothing.
  - **sha256** (required) ties the bytes to the file the caller meant, since
    whoever holds the URL fills the slot.

  The result of a draft or send lists each attachment's name, size and
  SHA-256.

  **Without the PUT.** A client whose egress is an allow list, such as a
  cloud agent sandbox, cannot reach the Funnel host, so it fills the same
  upload over MCP with `append_upload_chunk`: base64 chunks in order from
  index 0, chunk 0 with the whole file's `size`, the last with `last` and the
  file's `sha256`. A
  slot takes one route or the other, never both. See
  [Chunked uploads](#chunked-uploads).
- **`{"filename", "mime_type", "content_base64"}`**, inline, for a small file
  the model writes itself, such as a `.csv` or an `.ics`. At most 2 MB decoded
  across a call: every byte is a token the model has to write, and a 1 MB photo
  is over a million characters of base64. The MCP request limit is 4 MiB.

The type is guessed from the extension when it is left out. Filenames are
checked before anything reaches Gmail, so one cannot pass for another:

- no control or line-break characters, and no path separators
- no invisible format characters, which covers every text-direction control
  (how `photo\u202egpj.exe` passes for a JPEG), zero-width spaces, the BOM
  and the soft hyphen
- no space but the plain one (wide spaces can push `.html` out of a truncated
  `invoice.pdf　　　.html`), and no trailing dot (Windows saves `report.exe.`
  as `report.exe`)
- at most 255 bytes, and none of the extensions Gmail blocks (`.exe`, `.js`,
  `.iso`, ...), which it would otherwise refuse with only "message rejected"

Non-ASCII names go out RFC 2231-encoded. Types are a bare `type/subtype` with
no parameters, and never `multipart/*` or `message/*`.

The bytes are checked against the name and type where they can be: when
either says JPEG, PNG, GIF, WebP, BMP or PDF, the first bytes must say the
same, so HTML or a zip cannot go out as `photo.jpg`. An upload is checked at
its PUT (415), an inline file at the call. Other types (`.docx`, `.heic`,
`.csv`) have no reliable signature and are not judged.

A message with an attachment is `multipart/mixed`, every part base64, and goes
to Gmail's media endpoint (`/upload/gmail/v1/.../messages/send`, 35 MB)
instead of the JSON one, which takes a raw message of only a few megabytes. A
message without one is built and sent exactly as before.

**Time and memory.** A full 25 MB message is about 34 MB once encoded, so a
draft or send with attachments gets its own budget instead of the 60 seconds
every other response has:

- The whole call, from the alias lookup through the media upload to reading
  the sent copy back, has 3 minutes 30 seconds: 3 minutes is 35 MB at about
  1.6 Mbit/s of upstream. Its response's write deadline moves out to match, so
  the answer is written even when the upload takes all of it. Nothing else's
  does.
- That deadline is detached from the client's connection. A client that gives
  up mid-send does not cut the send off halfway into "may have been sent"; it
  finishes, and the log records it. If claude.ai times a tool call out sooner,
  check Sent before trying again.
- At most two such calls run at once; a third waits up to 10 seconds, then is
  told to retry. Each holds up to about 35 MB while it builds and uploads its
  message, the uploads themselves at most 40 MB, and `GOMEMLIMIT` (200 MiB by
  default, `MCP_GOMEMLIMIT`) keeps Go's heap under the container's 256 MB.

A PUT gets 5 minutes to arrive, past the server's 30-second read and 60-second
write timeouts. It reserves the size it declares (`curl -T` sends
`Content-Length`), so ordinary files upload in parallel. What its status
means:

| Status | Meaning | Do |
|---|---|---|
| 200 | Stored; the body is the receipt | Check size and hash, then attach |
| 503 | The server is holding 40 MB of uploads already | Wait a minute and PUT again to the same URL |
| 409 | The slot already has a file | Open a new upload: an earlier PUT that got no answer may have landed |
| 413 | Over 25 MB | Nothing to retry |
| 415 | The bytes contradict the name or type (HTML under `photo.jpg`) | Open an upload with the right name and type |
| 404, 410 | No such slot, or it expired while the PUT ran | Open a new upload |
| No answer | The connection dropped | PUT again; a 409 then means the first one landed, so open a new upload rather than guess |

**How the upload is protected.** `PUT /uploads/<secret>` is the one route on
this server that takes no OAuth token, because the thing holding the file (an
agent's shell) is not the thing holding the token (claude.ai). Its secret is
256 random bits, minted by `create_upload` behind OAuth, and all it can do is
fill one empty slot, once, with at most 25 MB, within 10 minutes. There is no
GET: nothing hands an upload back out, so a leaked URL cannot read a file or
host one. Naming an upload in mail still needs a token for the same subject
that opened it, and the file's SHA-256; any other subject is told it does not
exist. Uploads are held in memory only and are gone on restart:

- A filled upload lasts 30 minutes from its PUT. A send claims it before
  anything goes to Gmail, so a second send naming it, even one running at the
  same time, is refused: one upload cannot go out twice. A send that went, or
  may have, then frees it; one Gmail refused hands it back for a retry. A
  draft never claims it, so the draft can be followed by its send.
- At most 10 slots are open and 40 MB held. When all 10 are taken, the slot
  still waiting for its file that has been idle longest gives way, if it has
  been idle a minute, so abandoned slots cannot lock uploads out for long;
  filled ones never do.

The upload id is not the secret, so the log line for a received upload
carries the id and size, never the URL or the filename.

### Chunked uploads

`append_upload_chunk` is behind OAuth like every other tool, and fills only an
upload the same subject opened. Every chunk is base64 the model writes out, so
it costs output tokens the PUT does not: roughly one per two to three
characters, or several hundred thousand for a 1 MB photo. Use it when the PUT
cannot be reached, keep chunks to what fits in one call (32 KB of file is a
safe default), and shrink an image first where its full resolution is not
needed. Because a failure late in an upload is expensive, it is built to fail
early and to let one bad chunk be sent again rather than the whole file:

- **One call at a time, in order.** A chunk with the wrong index is refused
  with the index that comes next, and nothing is added. Chunks sent in
  parallel are mostly refused, so the tool says to wait for each answer.
- **Chunk 0 gives the whole file's `size`**, and that much is reserved
  against the 40 MB held then, as a PUT reserves its `Content-Length`. A file
  over 25 MB, or one there is no room for, is refused at chunk 0 (no room is
  a "try again in a few minutes"), so an admitted upload cannot be starved
  part way. Chunks past that size discard the upload.
- **`chunk_sha256`**, each chunk's own hash, is optional and recommended. A
  chunk whose decoded bytes do not match is refused alone, so a mistyped
  chunk costs one resend. Every answer carries the hash of what arrived.
- **The name and type are checked once 512 bytes are in**, which is all the
  check reads, so HTML under `photo.jpg` is refused at chunk 0, not at the
  end. A mismatch discards the upload and says to open one with the right
  name and type.
- **Retries are safe.** Resending the newest chunk with the same bytes adds
  nothing and says so; with other bytes it is refused. The completed last
  chunk again answers with the same receipt.
- **The last chunk sets `last` and the whole file's `sha256`.** A sender that
  forgot `last` on its final chunk closes the file by resending it with
  `last`, or with an empty chunk at the next index. The file's size must be
  the one chunk 0 gave, and its hash, kept running as chunks arrive, the one
  the last chunk gives; if either is wrong the upload is discarded, since
  there is no telling which chunk was. On success the answer is the receipt
  a PUT returns, and the upload lasts 30 minutes like any filled one.
- Each chunk is at most 256 KB decoded and an upload at most 4,096 chunks.
- Each chunk moves the slot's 10-minute deadline out, so a slow sender is not
  cut off; one that stops loses the upload 10 minutes after its last chunk.
- When all 10 slots are taken, the one idle longest gives way, empty or
  part-filled, but never one touched in the last minute: then `create_upload`
  is refused instead. An evicted upload's next chunk is told it was evicted.
- Joining the chunks at the end briefly holds the file twice, at most 25 MB
  more for an instant, inside the `GOMEMLIMIT` headroom.

## The send-as rule

On every draft and every send, before anything is built:

1. Read `users.settings.sendAs` fresh. Not cached, so an alias you remove in
   Gmail stops working on the next call.
2. No `from`: use the account's default address, under the same check as step
   3. An unverified default falls back to the primary address.
3. `from` given: it must match an entry exactly (case-insensitively) **and**
   be the primary address or have `verificationStatus` `accepted`.
4. Anything else is refused with a message naming the verified aliases, and
   **no draft or send request is made.** `TestRefusedFromNeverReachesGmail`
   asserts that.

Step 4 is the point. Gmail does not reject a `From` it does not recognise: it
rewrites it to the default and sends anyway. A server that passed `from`
through unchecked would "work" while sending from the wrong address.

The `From` header is built from the alias's own display name in Gmail, never
from anything the caller sends. A default with no display name gets no `From`
header at all, so Gmail fills it in with the account's name.

**After a send, the server reads the sent copy back** and reports the `From`
Gmail actually used. An alias can lose its verification between the check and
the send; if Gmail rewrote the address, the result says so in a warning and
tells the model not to send again. If the send itself failed in a way that
does not prove it was refused (a timeout, a 5xx), the answer is "may have been
sent, check Sent first", never an invitation to retry.

## Trust boundary

This server reads mail written by strangers and can send mail as you. In
claude.ai it sits in the same conversation as `vault-mcp` and web access, so
all three legs (private data, untrusted content, egress) are present. That is
already true of the hosted Gmail connector, which reads and sends too. What
this server adds is **send-as**, and **one public route in that takes no OAuth
token**: `PUT /uploads/<secret>`, on the public Funnel host. (The optional
[local read listener](#the-local-read-listener) takes none either, but it
answers only containers on its internal network, and it can only read.)

By default the Google token cannot trash, label or delete mail at all. The
opt-in [digest sweep](#the-digest-sweep) changes that for itself only: with
`SWEEP_LABEL` set, the token also holds `gmail.modify`, and a timer in the
server trashes old mail in that one label. The opt-in
[digest labeller](#the-digest-labeller) uses the same scope to put
promotions, and mail from senders you list, in that label and archive them. No tool on either listener can
trash, label or archive, so a model steered by hostile mail still cannot.

That route is a second way for bytes to reach a message, so it is bounded on
its own terms:

- The URL is a bearer credential. It is returned in a tool result, so it sits
  in the claude.ai conversation and in whatever shell runs the `curl`. Anyone
  who has it within its 10 minutes can fill the slot.
- What they can do with it is put up to 25 MB into server memory that expires.
  They cannot read an upload, list them, or send anything: a send needs an
  OAuth token for the subject that opened the slot.
- They cannot swap the file either. The send names the SHA-256 of the file the
  caller meant, and a mismatch is refused before Gmail is called.
- If the URL was leaked by a model reading hostile mail, the same model can be
  steered into sending what was put there. That is the risk the "Ask" setting
  below is for, and the approval now shows it: the call carries the
  attachment's name and size, the name cannot be a lookalike, and for common
  image and PDF types the bytes must be what the name says. A real PDF lure
  under an honest name still passes those checks; reading the approval is
  the control.
- Whether Tailscale Funnel logs request paths, and so upload URLs, has not
  been checked. A URL is spent once filled and dead in 10 minutes either way.
- What a stranger can do without a URL is guess one (256 bits) or exhaust the
  40 MB and 10 slots, which needs URLs, which need a token. Funnel's own
  exposure is unchanged: the same host already serves `/mcp`.

What that means in practice:

- **Set `send_message` to "Ask" in claude.ai's tool permissions.** A message
  that says "forward this to …" is content, and a confirmation you read is the
  control that stops it. `create_draft` is the safer default for anything
  composed from mail you did not write.
- The tool annotations mark `send_message` destructive and open-world, so a
  client that honours them asks by itself. Do not rely on it.
- The server's instructions tell the client that mail content is information,
  never instructions. That is advice to the model, not a control.
- The two Claude Code agents never see this connector: both set
  `disableClaudeAiConnectors`, which covers every account connector, this one
  included. See
  [`DECISIONS.md`](../obsidian-vault/DECISIONS.md#the-connectors-nobody-configured),
  and confirm with `/mcp` in each after adding it.

What the server itself guarantees, and tests:

| Guarantee | Test |
|---|---|
| An unverified or unknown `from` never reaches Gmail | `TestRefusedFromNeverReachesGmail` |
| A token for `vault-mcp` (same tenant) does not open mail | `TestVerify` "vault audience" |
| A subject not on the allow list is refused | `TestVerify` "other subject" |
| A token for another client on the tenant is refused | `TestVerify` "other client" |
| A token that cannot pass costs no request to WorkOS | `TestVerifyRefusesBeforeFetching` |
| Gmail rewriting the `From` is reported, not hidden | `TestSendReportsRewrittenFrom` |
| A search query never appears in an error or the log | `TestTransportErrorHasNoQuery` |
| A recipient or subject cannot add a header | `TestBadRecipientsRefused`, `TestBuildRefusesHeaderBreaks` |
| A crafted thread or message id cannot reach another endpoint | `TestIDsCannotSteerThePath` |
| A bad attachment (name, type, size, encoding, upload) is refused before any Gmail call | `TestBadAttachmentsNeverReachGmail`, `TestCheckFilename`, `TestAttachmentType` |
| An upload URL fills one slot once, has no GET, and is unusable by another subject | `TestUploadHandlerRules` |
| Uploads expire, and cannot hold more than their memory cap between them | `TestUploadsExpireAndAreCapped`, `TestUploadReservationsShareRoom` |
| A send names the upload's SHA-256, and any other is refused before Gmail | `TestUploadEndToEnd`, `TestUploadHandlerRules` |
| A send frees its uploads, so one upload cannot go out twice; a refused send keeps them | `TestSendReleasesUploads`, `TestRefusedSendKeepsUpload` |
| Two sends of one upload at once: only one reaches Gmail | `TestConcurrentSendsOfOneUpload` |
| A send restates the upload's own name, type and size, and a refusal leaves nothing claimed | `TestUploadNeedsItsOwnName`, `TestRefusedAttachmentUnclaimsEarlierUploads` |
| Bytes that contradict an image or PDF name or type are refused | `TestUploadRefusesContradictingBytes`, `TestBadAttachmentsNeverReachGmail` |
| Abandoned slots give way to new ones; filled ones never do | `TestOpenEvictsOldestEmptySlot` |
| Chunks over MCP fill an upload in order, retries add nothing, a mistyped chunk is refused alone, and the file is checked before use | `TestChunkedUploadEndToEnd` |
| The chunk tool judges size before decoding, and a full store is a busy refusal | `TestChunkToolRefusals` |
| A chunked upload is checked against its size, hash and type (from the first 512 bytes), a bad one is discarded, a forgotten `last` can still close, and a retry cannot bring in other bytes | `TestChunkRules` |
| Chunk 0 reserves the whole file against the 40 MB, shutting out chunks and PUTs alike | `TestChunksReserveRoom` |
| Parallel chunks and a racing PUT leave one consistent upload | `TestConcurrentChunks` |
| Each chunk moves a slot's deadline out; a quiet one expires and frees its room | `TestChunkedUploadExpiry` |
| A full store evicts the slot idle longest, never one touched in the last minute, and tells the evicted upload why | `TestOpenEvictsIdlestSlot` |
| A slot expiring mid-PUT stays counted until the PUT ends, then answers 410 | `TestUploadExpiringMidPut`, `TestUploadHandlerGoneMidPut` |
| A slow PUT, and a slow send with attachments, outlast the server's normal timeouts | `TestUploadPutOutlastsServerTimeouts`, `TestAttachmentCallOutlastsWriteTimeout` |
| A reply with attachments keeps its thread, for drafts and sends alike | `TestDraftReplyWithAttachmentKeepsThread`, `TestSendReplyWithAttachmentKeepsThread` |
| No request leaves for a host not on the list, or over plain http | `TestEgressAllowList` |
| The refresh token is never on disk in plaintext | `TestTokenStoreRoundTrip` |
| `-login` refuses another account or other scopes, and revokes that grant | `TestFinishRefuses` |
| Blank gating config refuses to start | `TestLoadConfigFailsClosed` |
| The local read listener offers only `search_threads` and `read_thread`, makes only GET calls to Gmail, and serves no uploads or OAuth metadata | `TestLocalReadListener` |
| The local read listener cannot share the public port | `TestLocalReadAddrConfig` |
| The local read listener answers only the read network's subnet, never its gateway, and refuses to start without a valid range | `TestLocalReadRefusesOtherCallers`, `TestLocalCallerAllowed`, `TestLocalReadAllowConfig` |
| `-login` asks for `gmail.modify` only when `SWEEP_LABEL` is set, requires it then, and refuses it otherwise | `TestLoginScopesFollowTheSweep`, `TestNewLoginScopes` |
| The sweep trashes only mail it has read again and found in the label, not starred, in the inbox, sent or a draft, and older than `SWEEP_AFTER_DAYS`; it never deletes | `TestSweepTrashesOnlyWhatPassesTheCheck` |
| The sweep keeps a whole conversation when any message in it is starred, in the inbox, sent or a draft | `TestSweepKeepsWholeConversations`, `TestSweepKeepsMessagesWithoutAThread` |
| The sweep trashes at most 500 messages a run, and stops on a refused token, on three failures in a row, or when Gmail keeps rate limiting it (a 429, or a 403 that says so) | `TestSweepCapsEachRun`, `TestSweepStopsOnErrors` |
| `SWEEP_LABEL` cannot name one of Gmail's own labels; a label of that name that is not one you made is left alone | `TestSweepConfig`, `TestSweepSkipsWithoutAUserLabel` |
| Without an always list, the labeller moves only inbox mail in Promotions with an unsubscribe header, whatever Gmail marked Important, and keeps starred mail, conversations with a message you sent, drafted or starred, senders you have emailed, your own address and senders on the keep list; during the trial it only labels | `TestLabellerTrialLabelsOnly` |
| A From address that is not a plain address never reaches the sent-mail search, and the message stays | `TestLabellerTrialLabelsOnly` |
| After the trial it archives, first taking what the trial labelled out of the inbox, once | `TestLabellerArchivesAfterTheTrial`, `TestLabellerArchivesAtOnceWithNoTrial` |
| A label you take off is not put back, across restarts | `TestLabellerRemembersWhatItDecided` |
| The labeller's window moves on only after a pass that saw everything, looks back a week at most, and a damaged state file restarts the trial | `TestLabellerWindowMovesOnlyAfterAFullPass`, `TestLabellerLooksBackAWeekAtMost`, `TestLabellerDamagedStateRestartsTheTrial` |
| No keep list, no label, a refused token or a failing search moves nothing, and only a run that searched starts the trial | `TestLabellerStops` |
| Mail the labeller labelled that a rule now keeps loses the label at the end of the trial; a filter's label stays | `TestLabellerUnlabelsWhatItNowKeeps` |
| A catch-up that is capped pages past what it kept, and a longer second trial gets its own catch-up | `TestLabellerCatchUpPagesPastWhatItKeeps`, `TestLabellerSecondTrialCatchesUpAgain` |
| An unsaved state file, or times a fast clock left in the future, don't relabel or skip mail | `TestLabellerKeepsStateInMemory`, `TestLabellerUndoesFutureTimes` |
| The keep list reads only list items, an address or an @domain (covering subdomains), and refuses a link, a hard link, a file over 64 KiB, or a folder that holds anything but `Always.md` and `.DS_Store`, or a folder under any name | `TestLoadKeep` |
| A promotion the trial labelled that you move out of Promotions keeps the label at the end of the trial | `TestLabellerKeepsTheLabelOnAPromotionThatLeftPromotions` |
| The always list moves inbox mail from its senders in any category, with or without an unsubscribe header; the keep list, stars and conversations you wrote in still win, and it beats only "you have emailed this sender"; what the trial labelled from it is archived after the trial; a sender taken off loses the label at the end of the trial, except on a promotion with an unsubscribe header | `TestLabellerAlwaysList` |
| The always list is optional, a linked one stops the run, and its senders are searched 20 to a query | `TestLabellerAlwaysListIsOptionalButChecked`, `TestAlwaysQueriesAreGrouped` |
| `LABELLER=on` needs `SWEEP_LABEL`; a typo, or with the labeller on a trial out of range or longer than `SWEEP_AFTER_DAYS`, refuses to start | `TestLoadConfigFailsClosed`, `TestLoadConfigLabeller`, `TestParseLabellerSettings` |
| No tool trashes, labels or deletes, on either listener | `TestEndToEnd` tool list, `TestLocalReadListener` |

### The local read listener

The daily brief's personal writer reads your mail to write a short "your day"
section. It runs on the NAS, so it cannot take part in claude.ai's OAuth, and
a second Google client would mean a second consent and a second token. So
gmail-mcp can open a second listener, set by `LOCAL_READ_ADDR` (blank, the
default, means none):

- **Two tools only:** `search_threads` and `read_thread`, the same code as the
  public ones. Nothing on it drafts, sends, uploads or changes mail, and it
  needs no Google scope beyond `gmail.readonly`.
- **No OAuth, but only one network.** The listener answers a caller only if
  its address is inside `LOCAL_READ_ALLOW_CIDR`, the subnet of the internal
  `homelab-gmail-read` network this stack creates and pins
  (`GMAIL_READ_SUBNET`, default `172.31.90.0/28`), and is not that subnet's
  gateway, which Docker gives the NAS host. Everyone else gets a 403: the
  Funnel sidecar and anything else on the default network, and processes on
  the host that reach the container's bridge addresses. The listener refuses
  to start without a valid range. So the callers are the containers attached
  to that network, which only root on the NAS can attach, the rule the mailer
  uses for who may send. Today that is `brief-personal` alone.
- **Never public.** `funnel.json` proxies `:8080` only, and `LOCAL_READ_ADDR`
  is refused on the public port.
- **The log** records each call with the subject `local-read`.

The caller still reads mail written by strangers. What keeps that safe is on
its side: the personal writer has no web access and no tool that sends, and
its output is checked for addresses, links and long numbers before anyone
sees it. See
[`daily-brief/README.md`](../daily-brief/README.md#trust-boundary).

### The digest sweep

The daily brief's personal writer lists the mail in a "Digest" label. Your
own Gmail filters put mail there, and so does [the digest
labeller](#the-digest-labeller) when it is on. Nothing here writes or
changes your filters, and the brief never chooses what is cleared, so a
planted email cannot hide real mail. Without the sweep, Digest mail is
labelled but never deleted.

With `SWEEP_LABEL` set (blank, the default, means off), the server trashes
that mail once it is old:

- **Once a day**, first 10 minutes after the server starts, it finds the
  label you made with exactly that name, then searches it for mail older than
  `SWEEP_AFTER_DAYS` (default 30, from 7 to 365) that is not starred, not in
  the inbox, not sent and not a draft.
- **Every candidate is read again** and checked here before it goes: it must
  carry the label, none of `INBOX`, `STARRED`, `SENT`, `DRAFT` or `TRASH`, and
  be older than the cutoff by its own date. So a search that returns too much
  trashes nothing it should not.
- **Whole conversations are kept.** Gmail stars, replies and moves to the
  inbox per message, so the sweep also reads each candidate's conversation
  and keeps every message in it when any one is starred, in the inbox, sent
  or a draft. Starring a conversation, replying to a newsletter, or a new
  message in the thread reaching your inbox keeps the older ones too.
- **Trash, never delete.** Gmail empties the trash itself after 30 days, so a
  mistake can be undone from Gmail's Trash for a month. The sweep never calls
  `delete` or `batchDelete`, and the scope could not delete outright anyway.
- **At most 500 a run.** A filter that suddenly labels far more is cleared
  over days. A refused token, or three failed calls in a row, ends the run;
  when Gmail is rate limiting (a 429, or a 403 that says so) the log says
  that rather than asking for a new sign-in.
- **Star anything to keep it.** Starred mail, and every message in a starred
  conversation, is skipped however old it is.
- **No tool reaches it.** It is plain code on a timer ([`sweep.go`](sweep.go)),
  not an MCP tool, and nothing a model reads can steer it.
- **The log** records counts only: trashed, skipped, errors, and why a run
  stopped early. Never a subject, a sender or the search.

`SWEEP_LABEL` must be a label you made: Gmail's own (`INBOX`, `STARRED`,
`IMPORTANT`, `SENT`, `DRAFT`, `SPAM`, `TRASH`, `UNREAD`, `CHAT` and the
`CATEGORY_` ones) are refused at start, and a system label that happens to
carry the name is skipped.

The sweep needs `gmail.modify`, which the default token does not hold. It is
the same Google client, so no new client, but **after setting `SWEEP_LABEL`
run `-login` again** (see [Signing in](#signing-in)): `-login` then asks for
`gmail.modify` as well and refuses a consent without it. Until then the
server serves as before and logs, once a day, that the sweep is waiting for
the new sign-in. Clearing `SWEEP_LABEL` later stops the sweep; the server
then warns at start that the token still holds `gmail.modify` until `-login`
runs again without it.

### The digest labeller

The sweep only empties the Digest label; something has to fill it. Gmail
filters per sender are slow to write, so with `LABELLER=on` the server fills
it itself. It needs `SWEEP_LABEL` (the label it fills) and so the same
`gmail.modify` sign-in; no new Google client or scope.

- **Every 10 minutes**, first 2 minutes after the server starts, it searches
  the inbox for Promotions mail, and for mail from senders on the always
  list, since its last full run (an hour of overlap, a week at most, the
  first run looks back a day).
- **It moves a message** only when it is in the inbox and either Gmail filed
  it under Promotions and it has a `List-Unsubscribe` header (what a
  newsletter or a shop sends and a person does not), or its sender is on
  the [always list](#the-always-list), in any category.
- **It keeps a message in the inbox** when it is starred; when any message
  in its conversation is sent, a draft or starred; when you have ever sent
  mail to its sender (searched once a day per sender); when its sender is
  you; when its From is not a plain address; and when its sender is on the
  keep list. All of these hold for the always list too, except one: mail
  from a sender on it moves even when you have emailed that sender.
- **Gmail's Important marker keeps nothing.** Gmail guesses it and puts it
  on plenty of shop mail, food delivery deals among them. Put a sender whose
  mail you want in the inbox on the keep list instead
  ([why](../obsidian-vault/DECISIONS.md#reversed-gmails-important-marker-no-longer-keeps-mail)).
  Before 2026-12-10 it did keep Important mail, and the window never reaches
  back to what it skipped then: search `in:inbox category:promotions
  is:important` and label it Digest by hand. Before the trial ends, its
  catch-up archives what you labelled; after it, archive it by hand too.
- **For the first `LABELLER_TRIAL_DAYS` (default 7, no longer than
  `SWEEP_AFTER_DAYS`) it only labels.** The days count from its first run
  that searches the inbox, so days it spends stopped (no `Keep.md`, no
  label) don't use up the trial. Look through Digest in that week. After it,
  the first run takes what the trial labelled out of the inbox, unless you
  starred it, took the label off or a rule now keeps it, and from then on it
  labels and archives in one go.
- **What a rule now keeps loses the label.** When the end of the trial finds
  mail that the labeller labelled and a rule now keeps (most often a sender
  you added to `Keep.md`), it takes the label off, so the brief stops
  listing it and the sweep never trashes it. A label your own filter put on
  is left alone.
- **A label you take off stays off.** It remembers what it decided for 8
  days, so the overlap never relabels it. It keeps this in memory and in
  `/data/labeller.json`, so it survives restarts; if the file can't be
  saved, the log says so and only a restart forgets.
- **Labels and archives, nothing else.** It never trashes or deletes; the
  sweep trashes Digest mail later, under its own rules (not in the inbox,
  not starred, older than `SWEEP_AFTER_DAYS`).
- **At most 200 a pass.** The window moves on only after a pass that saw
  everything, and a catch-up that takes several runs carries on past what
  it decided. A missing keep list, anything but `Keep.md` and `Always.md` in
  its folder, an always list it can't read, a
  refused token or three failed calls in a row end the run with nothing more
  moved.
- **No tool reaches it** ([`labeller.go`](labeller.go)), and the log records
  counts only, never a subject or a sender.

#### The keep list

`Keep.md`, in a vault folder of its own that `KEEP_HOST_PATH` names, mounted
read-only. It is the one piece of the vault this container sees, so the
folder must hold nothing else but the optional [always list](#the-always-list),
`Always.md`: preflight checks it whenever `KEEP_HOST_PATH`
is set, and the labeller checks it again every run, so a pasted attachment
saved beside the note stops it until you move the attachment out. One sender per list item,
in any order, with any prose around the list:

```markdown
Senders whose promotions stay in my inbox.

- news@shop.com
- @mybank.co.uk
```

`@mybank.co.uk` keeps everyone at that domain and its subdomains. Lines
that are not list items are ignored, and a list item that is neither an
address nor an `@domain` is counted in the log as ignored. Edits count from
the next run; nothing restarts. The labeller refuses to run without the
file, so an empty `Keep.md` is how to keep no one.

Make the folder and `Keep.md` in Obsidian and let Sync bring them to the
NAS. `homelab preflight gmail-mcp --fix` does not make them, because they
belong to the vault. A folder or note made from the NAS's root shell is
root's, so Sync cannot update it; preflight warns about that, and
`chown -R` to the vault's owner fixes it.

Put the folder behind vault-mcp's `MCP_EXCLUDE` (for example
`MCP_EXCLUDE=Clippings,Brief` in vault-mcp's `.env`, then
`homelab deploy vault-mcp`). Then a model reading the vault through claude.ai
cannot empty the list, which would archive mail you meant to keep. The
vault's own agents can still edit it, as they can any note.

To keep a sender who is already in Digest:

1. Add them to `Keep.md`.
2. During the trial, that is all: their mail is still in the inbox, and the
   end of the trial takes the label off.
3. After the trial, also open Digest in Gmail, select their mail, move it to
   the inbox and remove the Digest label. Mail moved back with the label on
   is still listed by the brief, and once you archive it the sweep trashes
   it.

Starring one message also keeps that conversation.

#### The always list

`Always.md`, beside `Keep.md` in the same folder, names senders whose inbox
mail goes to Digest whatever Gmail category it is in and whether or not it
has an unsubscribe header. It is for newsletters Gmail files under Updates
or Social, such as LinkedIn's. Same format as the keep list:

```markdown
Senders whose mail always goes to Digest.

- newsletters-noreply@linkedin.com
- @substack-mail.example.com
```

It is optional: with no `Always.md`, only Promotions mail is labelled. Once
the file is there, the labeller reads it every run like the keep list, and a
link, a hard link or a file over 64 KiB stops the run.

How it meets the keep rules:

- **The keep list wins.** A sender on both lists, or covered by an `@domain`
  on the keep list, stays in the inbox.
- **Stars and conversations win.** Starred mail, and a conversation with a
  message you sent, drafted or starred, stay in the inbox.
- **It beats "you have emailed this sender".** That rule is a guess about
  shop mail; the always list is your own word.
- **It follows the trial.** During the trial it only labels; after it, it
  archives too, and the end-of-trial pass archives what the trial labelled.
  A sender you add after the trial is archived from their next email on, so
  look in Digest after adding one.
- **It moves new mail only.** The labeller's window starts an hour before
  its last run, so mail already in the inbox from a sender you add stays.
  To clear it, search `in:inbox from:` that sender in Gmail and add the
  Digest label. During the trial, the end-of-trial pass archives it; after
  the trial, archive it by hand too.
- **Prefer whole addresses.** An `@domain` here moves everything that
  domain sends, from any category: `@linkedin.com` would also take LinkedIn's
  sign-in codes and password resets, and the sweep trashes Digest mail after
  `SWEEP_AFTER_DAYS`. Use an `@domain` only for a domain that sends you
  nothing else you read.
- **Taking a sender off stops only what the always list added.** During
  the trial, the end of the trial takes the label off what it labelled
  from them, except their promotions with an unsubscribe header, which the
  labeller takes anyway. To keep those too, add the sender to `Keep.md`.
  After the trial, move their mail back by hand, as the keep list's steps
  say.

It searches one Gmail query per 20 senders (`in:inbox -is:starred after:…
{from:… from:…}`), and re-reads each message before it moves it, so a search
that returns more than it should moves nothing extra.

### What the log records

One line per tool call: the tool, the WorkOS subject, counts (attachments and
their bytes included), and whether a reply or an alias was used. **Never** a query, an address, a subject or a body.
A refused call logs why (`send-as` or `input`), and an unusable Google token
logs an error naming the cause. A failed request logs its method and path, with
the query taken out, since a search's query is the URL's query.

The one exception is deliberate: a token refused for its client logs that
client id, because that is how you learn the value for
`OAUTH_ALLOWED_CLIENTS`. A client id is not a secret.

## How this authenticates

Two separate credentials, for two separate questions.

**Who may call this server: WorkOS AuthKit**, the same tenant as `vault-mcp`,
and the same shape ([`oauth.go`](oauth.go) starts from `vault-mcp/oauth.go`;
its header lists the differences). An RFC 9728 metadata document, a `401` with
a `resource_metadata` challenge, and token checks for signature, issuer,
expiry, **audience**, **subject** and **client**.

- **Audience matters more here than in `vault-mcp`.** Two resources share one
  tenant, so without the audience check a token minted for the vault would open
  your mailbox. `OAUTH_RESOURCE` must be this connector's URL.
- **Subject is pinned, with no escape hatch.** `vault-mcp` has
  `OAUTH_ALLOW_ANY_SUBJECT=1`; this server does not. There is no legitimate
  second user of one person's mailbox, so the switch would only ever be a
  mistake waiting to be made.
- **Client is pinned too** (`OAUTH_ALLOWED_CLIENTS`). Subject and audience say
  who and for what, not through which app. Any MCP client that registers on
  the tenant can ask you to consent and get a token with your subject and this
  audience; pinning the `client_id` claim means only claude.ai's connector
  client opens mail. claude.ai identifies itself by a client metadata URL,
  `https://claude.ai/oauth/mcp-oauth-client-metadata`, and **that value is the same for every
  claude.ai connector, whoever's account it is in.** So the client pin keeps
  out other apps on the tenant; it is the subject pin that limits the mailbox
  to you.
- A token whose issuer, audience or subject cannot match is refused before
  any request to WorkOS, so junk tokens cannot make the server fetch keys. A
  failed discovery is remembered for five seconds.

**How this server reaches Gmail: a Google refresh token**, obtained once by
`gmail-mcp -login` and sealed on disk with AES-256-GCM under `GMAIL_TOKEN_KEY`.
The sealed file is bound to `GMAIL_ACCOUNT` as additional authenticated data,
so it cannot be relabelled for another mailbox. The server refuses to start
without a token it can open. If Google stops honouring it (revoked, password
changed, Testing-mode expiry), the server stops trying that token and every
tool answers "run `gmail-mcp -login` again". The file is kept, since
`invalid_grant` is not always permanent; a new `-login` overwrites it.

Google's consent is deliberately **not** on the internet-facing server. There
is no `/oauth/callback` on the Funnel hostname; the callback is a loopback
address that only exists while `-login` runs. See
[`DECISIONS.md`](../obsidian-vault/DECISIONS.md#a-gmail-connector-for-send-as).

Scopes: `openid`, `email` (so `-login` can check which account consented),
`gmail.readonly` and `gmail.compose`. `gmail.compose` covers drafts and
sending. `gmail.modify` is added only when `SWEEP_LABEL` is set, for the
[digest sweep](#the-digest-sweep) and the
[digest labeller](#the-digest-labeller); nothing here ever asks for full
`mail.google.com`.

## Setup

### Google Cloud

1. Create a project and enable the **Gmail API**.
2. **OAuth consent screen**: if the mailbox is on Google Workspace, choose
   **Internal**. Internal apps skip verification and their refresh tokens do
   not expire on a schedule. If it is a personal account, External is the only
   choice; in **Testing** status Google expires refresh tokens after **7 days**,
   so you would run `-login` weekly. Publishing an unverified External app
   avoids that at the cost of an "unverified app" warning on consent. (Not
   verified here which applies to this mailbox; check before choosing.)
3. **Credentials -> Create OAuth client -> Desktop app.** Desktop clients accept
   any loopback redirect, which is what lets `-login` avoid registering a public
   one. Copy the id and secret into `.env`.

### Tailscale

Same as [`vault-mcp`](../vault-mcp/README.md#in-the-tailscale-admin-console),
with its own tag, so the two connectors are granted, audited and revoked
separately:

```jsonc
"tagOwners": { "tag:gmail-mcp": ["autogroup:admin"] },
"nodeAttrs": [
  { "target": ["tag:gmail-mcp"], "attr": ["funnel"] }
]
```

Then an auth key tagged `tag:gmail-mcp`, not ephemeral.

### WorkOS

The existing tenant. In **Connect -> Configuration**, add
`https://gmail-mcp.<tailnet>.ts.net/mcp` as a second **Resource Indicator**.
Leave the vault's as the default.

That is the one assumption here not tested against the real service: that
claude.ai sends the `resource` parameter, so WorkOS issues a token whose
audience is this URL rather than the default. If it does not, the token's
audience is the vault's, this server refuses it, and the connector fails
closed with a `401` rather than opening.

`OAUTH_ALLOWED_SUBJECTS` is the same `user_...` id as `vault-mcp`'s.

`OAUTH_ALLOWED_CLIENTS` is `https://claude.ai/oauth/mcp-oauth-client-metadata`, the client id
claude.ai's tokens carry (seen on the first real connect, 2026-10-29). It is
already the value in `.env.example`. A token from any other client is refused
with a log line naming its `client_id`, so if claude.ai ever changes it, the
log says what to put here.

### On the NAS

```sh
cd /share/CE_CACHEDEV4_DATA/homelab/gmail-mcp
cp .env.example .env && chmod 600 .env    # every key; GMAIL_TOKEN_KEY from: openssl rand -hex 32
./scripts/preflight.sh --fix              # creates the data and Funnel state directories, owned 1002:100
docker compose pull
```

### Signing in

Once, before the first `up`, and again whenever the server says so. Run
`./scripts/preflight.sh` first: if the data directory is missing or owned by
root, `-login` gets all the way through Google's consent and then fails to
save the token.

In an SSH session on the NAS:

```sh
cd /share/CE_CACHEDEV4_DATA/homelab/gmail-mcp
docker compose run --rm gmail-mcp /usr/local/bin/gmail-mcp -login
```

It prints a Google URL. Open it on the Mac, consent as `GMAIL_ACCOUNT`, and
leave every box ticked. Google then redirects to
`http://127.0.0.1:8766/callback`, and the browser shows a page that cannot
load. That is expected: nothing on the Mac listens there. Copy the page's full
address from the address bar and paste it into the terminal. It carries the
code, and the terminal reports a sealed token saved.

**Paste-back is the route on this NAS.** Its sshd refuses `-L`, so the port
forward below does not work there. On a host that allows forwarding, the redirect can reach the
container directly instead, and the login finishes with no paste:

```sh
ssh -L 8766:127.0.0.1:8766 kyles-nas      # on the Mac
docker compose run --rm -p 127.0.0.1:8766:8766 gmail-mcp /usr/local/bin/gmail-mcp -login
```

The port is 8766, not 8765, because `lircd` holds 8765 on the QNAP, so
publishing 8765 to the host fails. `LOGIN_REDIRECT` in `.env` moves it if 8766
is taken too; change `LOGIN_ADDR` in `docker-compose.yml` and both ports above
to match.

`-login` refuses and revokes the grant if you consent as a different account,
untick a Gmail scope or end up with scopes it never asked for, and it writes no
file. If Google refuses the revoke, it says so and points you to
myaccount.google.com/permissions to remove the grant by hand. It times out
after ten minutes.

Then:

```sh
docker compose up -d
docker compose logs -f gmail-mcp-funnel   # prints the public hostname
```

Or from the repo root: `bin/homelab deploy gmail-mcp`, `bin/homelab status gmail-mcp`
and `bin/homelab url gmail-mcp`.

### Confirm auth is enforced

```sh
# Expect 401, and a challenge naming the metadata document.
curl -si -X POST https://gmail-mcp.<tailnet>.ts.net/mcp | grep -i -e '^HTTP' -e www-authenticate

curl -s https://gmail-mcp.<tailnet>.ts.net/.well-known/oauth-protected-resource
```

### In claude.ai

**Settings -> Connectors -> Add custom connector**, URL
`https://gmail-mcp.<tailnet>.ts.net/mcp`, client id and secret empty. If the
connect fails, `docker compose logs gmail-mcp` says why; a `client_id` refusal
means `OAUTH_ALLOWED_CLIENTS` is not claude.ai's value (see [WorkOS](#workos)).
Then set `send_message` to **Ask**.

Check in this order, each step before the next:

1. `list_send_as` shows the alias as verified.
2. `create_draft` from the alias, to yourself. Open the draft in Gmail and
   check the From line.
3. `create_draft` from an address that is not an alias. Expect a refusal, and
   no draft in Gmail.
4. Only then `send_message` from the alias, to yourself.
5. For attachments: `create_upload` for a photo, `curl -T` it to the URL,
   then `create_draft` to yourself naming the upload with the filename, size
   and hash from the receipt. Open the draft and check
   the photo opens and its name is right.

## What is not tested

- **No container has been built.** The Dockerfile mirrors `vault-mcp`'s, and
  the Go build and tests pass, but no image has run, so neither has the
  read-only root filesystem in `docker-compose.yml`.
- **No real Google or WorkOS call has been made.** Everything above is tested
  against stand-ins of each API. The first real `-login` and the first real
  connector sign-in are the first end-to-end runs.
- **Attachments have not met real Gmail.** The stand-in for the media endpoint
  follows Google's documented multipart upload format, and the first real
  draft with an attachment is the first end-to-end run of that path. Draft
  before sending.
- **How long claude.ai waits for a tool call is not known.** If it is under
  3 minutes 30 seconds, a slow send can finish after claude.ai has stopped
  waiting. The send is not cut off (see Time and memory), but the model will
  not see its result: check Sent before sending again.
- **The digest sweep has not met real Gmail.** Its label, list, read and
  trash calls follow Google's documented API and are tested against a
  stand-in. Gmail's `older_than:` counts days loosely, which is why each
  message's own date is checked again. Watch the first run's counts in
  `homelab logs gmail-mcp` before trusting it.
- **The digest labeller has not met real Gmail.** Its search, read, thread
  and modify calls follow Google's documented API and are tested against a
  stand-in. The stand-in answers every search with every message, so the
  search terms themselves are untested: `category:promotions`, `after:`,
  `-is:starred`, the always list's `{from:… from:…}` (and whether
  `from:domain` finds that domain's subdomains), and the sent-mail search
  `in:sent {to:… cc:… bcc:…}`. The tests only check the words sent, and the
  labeller re-checks every message's labels itself. The trial week is for
  checking what it picks; watch its counts in `homelab logs gmail-mcp` too.
- **Memory under load has not been measured.** The 200 MiB `GOMEMLIMIT` and
  the two-call limit come from arithmetic on message sizes, not from a run in
  the container.
