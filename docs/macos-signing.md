# Signing and notarizing macOS apps

`macos-signing` ([`mac/macos-signing`](../mac/macos-signing/)) sets up
Developer ID signing and notarization for a macOS app's GitHub releases,
from the laptop. It replaces exporting a .p12 from Keychain Access and
making an Apple ID app-specific password: the private key never enters the
keychain, and notarization uses an App Store Connect API key.

Two steps stay on Apple's websites, once for every app you will ever ship:
the certificate, and the notarization key. After that, a new app is two
commands.

It is for apps shipped outside the App Store. iOS and tvOS apps go to
TestFlight from the mac studio with `app-store`; see
[Building and shipping apps](mac-studio.md#building-and-shipping-apps).

## Why the two steps stay by hand

**The certificate.** Apple's API refuses to make a Developer ID Application
certificate: only the Account Holder can, and only on the website
([Apple's help page](https://developer.apple.com/help/account/certificates/create-developer-id-certificates/),
read 2026-12-10). Cloud-managed Developer ID signing, which would keep the
key with Apple, does not work with an API key
([Apple's reply on its forums](https://developer.apple.com/forums/thread/776036),
read 2026-12-10). So `macos-signing request` makes the key and the signing
request with openssl, and you upload the request. One certificate signs
every app you ship, lasts five years, and Apple allows five at a time.

**The notarization key.** Apple's API cannot make API keys. You make one on
App Store Connect, once, and every app's workflow uses it. It needs only the
Developer role: notarytool asks no more
([a report on Apple's forums](https://developer.apple.com/forums/thread/133063),
read 2026-12-10). `macos-signing notary-key` and `macos-signing check` test it
with `notarytool history` before you rely on it. Make a new key for this,
not the mac studio's Admin key: the workflow puts it in each repo's secrets.

## Once, for every app

Run these on the laptop, from the homelab checkout.

1. Make the private key and the signing request:

   ```sh
   mac/macos-signing/macos-signing request
   ```

   It opens Apple's certificate page and shows the request file in Finder.

2. On the page, choose **Developer ID Application**, then **Continue**. Keep
   **G2 Sub-CA**, choose the request file, then **Continue** and
   **Download**.

3. Import the certificate. This checks it was made for your key, that it
   chains to Apple's root, and builds the .p12:

   ```sh
   mac/macos-signing/macos-signing import ~/Downloads/developerID_application.cer
   ```

4. Make the notarization key. In App Store Connect, open **Users and Access**,
   then **Integrations**, then **App Store Connect API**, and under
   **Team Keys** press **+**. Name it "Notarization", choose **Developer**
   access, then **Generate**, and **Download** it. Apple lets you download
   it once. Copy the **Issuer ID** above the list.

5. Store the key. It is tested with notarytool first, then the download is
   deleted:

   ```sh
   mac/macos-signing/macos-signing notary-key ~/Downloads/AuthKey_ABCDE12345.p8 --issuer 57246542-96fe-1a63-e053-0824d011072a
   ```

   Use your key's file name and your issuer ID.

## For each app

1. Put the certificate and the notarization key in the repo's `release`
   environment. This needs `gh` signed in to an account that can administer
   the repo:

   ```sh
   mac/macos-signing/macos-signing github ky1ejs/pr-bar
   ```

2. Print a release workflow for the app, and commit it to the app's repo as
   `.github/workflows/release.yml`:

   ```sh
   mac/macos-signing/macos-signing workflow --scheme MyApp --project MyApp.xcodeproj > release.yml
   ```

   Use the app's own scheme and project. `--project` takes a
   `.xcworkspace` too. If the repo has a `project.yml`,
   the workflow runs xcodegen first.

3. Make the project sign Release with Developer ID. In xcodegen's
   `project.yml`, under the target's Release settings:

   ```yaml
   CODE_SIGN_STYLE: Manual
   CODE_SIGN_IDENTITY: "Developer ID Application"
   ENABLE_HARDENED_RUNTIME: YES
   ```

   Debug can stay ad hoc signed. The workflow passes the team ID.

4. Push a tag to release it. The workflow archives, signs, notarizes,
   staples and attaches a zip of the app to a GitHub release:

   ```sh
   git tag v1.0.0
   ```

   ```sh
   git push origin v1.0.0
   ```

   Run it by hand from the Actions tab for a build with no release. It runs
   on `main` only: see [The release environment](#the-release-environment).

### Moving an app off the Apple ID secrets

An app that notarized with `APPLE_ID` and `APPLE_APP_SPECIFIC_PASSWORD`
keeps them until you say. `github` names them when it finds them, and any
repo-wide copy of the six secrets below, which workflows on every branch can
read. Once the new workflow has made a release, delete them, from the
environment and repo-wide:

```sh
mac/macos-signing/macos-signing github ky1ejs/pr-bar --drop-old
```

Then revoke the app-specific password at account.apple.com, unless
something else uses it. The secrets the workflow reads keep the old names
where they mean the same thing (`MACOS_CERTIFICATE`,
`MACOS_CERTIFICATE_PWD`, `APPLE_TEAM_ID`), so an existing workflow keeps
signing while you switch it to the notary key.

## The release environment

`github` creates the repo's `release` environment, or changes it, so that
only runs from the default branch or a `v*` tag get its secrets. A workflow
pushed on any other branch, or from a pull request, cannot read the
certificate. It deletes any other branch or tag rule the environment had,
and says which.

**Anyone who can push to the repo can still reach the certificate**, by
pushing a `v*` tag on a commit whose workflow prints or sends the secrets.
That includes any token with write access you gave an agent, such as
worker's `ky1ejs` token for the repos picked for it. To close that, make
each release wait for your approval on GitHub:

```sh
mac/macos-signing/macos-signing github ky1ejs/pr-bar --require-approval
```

Each release run then waits in the Actions tab for you to press
**Approve and deploy**. `github` warns until you choose it. On a public
repo this works on every GitHub plan. On a private repo, environments need a
paid plan and required reviewers may need GitHub Enterprise (GitHub's
"Managing environments for deployment" page, read 2026-12-10); where the
plan lacks one, `github` stops with GitHub's refusal.

| Secret | Holds |
|---|---|
| `MACOS_CERTIFICATE` | The .p12, certificate and private key, as one line of base64 |
| `MACOS_CERTIFICATE_PWD` | The .p12's password, random, made by `import` |
| `APPLE_TEAM_ID` | The team ID, read from the certificate |
| `NOTARY_KEY` | The notarization key's .p8 |
| `NOTARY_KEY_ID` | Its key ID, from the file name |
| `NOTARY_ISSUER_ID` | The team's issuer ID |

Every value goes to `gh` on stdin, never on a command line, and none is
printed. One exception is on the runner: `security import` takes the .p12's
password only as an argument, so the release workflow passes it there, on a
runner GitHub discards after the job.

## Where it keeps things

Everything is in `~/.config/macos-signing`, readable by you only. Every
command stops if anyone else can read or write a file there, and says the
`chmod` that fixes it.

| File | Is |
|---|---|
| `developer-id.key` | The certificate's private key, RSA 2048. Never leaves this folder except inside the .p12 |
| `developer-id.csr` | The signing request, until `import` uses it |
| `developer-id.pem` | The certificate |
| `developer-id.p12`, `developer-id.p12-password` | Key and certificate together, for CI, and its password |
| `notary-key.p8` | The notarization key |
| `macos-signing.conf` | The team ID, the notarization key's ID and the issuer ID |

Back the folder up with the rest of the laptop. Losing it costs a new
certificate (`request --new`, the website steps, `import`) and a `github`
run for each app, not the apps already shipped: they stay signed.

## Checking and replacing

`check` says what is stored, whether the certificate matches its key and
when it expires, and asks notarytool whether it accepts the key:

```sh
mac/macos-signing/macos-signing check
```

`github` warns from 30 days before the certificate expires. To replace it,
start a new request; the old files move to a `replaced-` folder beside them:

```sh
mac/macos-signing/macos-signing request --new
```

Then do steps 2 and 3 of [Once, for every app](#once-for-every-app), and run
`github` for each app. Leave the old certificate to expire rather than
revoke it: apps signed before it expires keep opening, but revoking a
Developer ID certificate can stop apps signed with it from opening.

## Why the laptop, not the mac studio

`github` needs a GitHub token that can administer the app's repo, and
worker's tokens are scoped to what its sessions need (see
[Claude Remote Control](mac-studio.md#claude-remote-control)). The signing
key is also worth more than worker's CI: anything running as worker could
read it. So it lives on the laptop, used by you.

## What is not tested

`mac/macos-signing/test-macos-signing` runs in CI three ways: on Linux, under
bash 3.2 with Alpine's OpenSSL 3, and on a macOS runner with macOS's own
bash and LibreSSL, where `security import` then reads the .p12 it built. It
uses a made-up Apple CA and stand-ins for `gh`, `xcrun`, `security` and
`open`. It cannot check:

- Apple's certificate page taking the request, or the certificate it gives
- `security verify-cert` finding Apple's chain for a real certificate
- notarytool accepting a Developer-role key
- the workflow itself on a macOS runner: `actionlint` checks it in CI, but
  it has not yet made a release
- `gh`'s environment and branch rule calls against GitHub's API
