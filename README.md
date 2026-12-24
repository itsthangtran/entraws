# entraws

Sign in to AWS through Microsoft Entra ID (Azure AD) in your own browser, and let the AWS CLI and SDKs renew the keys by themselves.

- **It never sees your password or MFA code.** You type them into the real Microsoft page, in the Chrome or Edge you already have. entraws only receives the SAML response that Microsoft sends to AWS, and exchanges it for temporary keys.
- **It has no third-party code.** It is one program, built only from Go's standard library and, on Windows, the Go team's `golang.org/x/sys`.
- **It keeps the AWS keys out of plain files.** They go into the macOS Keychain, the Linux keyring, or a file that Windows encrypts for your account, instead of `~/.aws/credentials`.

It reads the same `azure_*` settings as [aws-azure-login](https://github.com/aws-azure-login/aws-azure-login), so switching takes one command.

## Install

You need Google Chrome or Microsoft Edge, and one of:

- **macOS** 13 or later
- **Windows** (experimental)
- **Linux with a desktop** (experimental): also `secret-tool`, in the package `libsecret-tools` on Debian and Ubuntu, and an unlocked keyring such as GNOME Keyring. Chromium works too, but not from Snap.

Experimental means that the tests pass there, but nobody has confirmed a real sign-in yet. [Help test it](https://github.com/itsthangtran/entraws/issues/3). WSL and servers without a keyring are not supported.

Install it in one of these ways:

- **Homebrew**, from version 1.2.0: `brew install itsthangtran/tap/entraws`
- **npm:** `npm install -g entraws`, with Node.js 22 or later
- **A program from [GitHub Releases](https://github.com/itsthangtran/entraws/releases)**, from version 1.2.0, for example on a Mac with Apple Silicon:

```sh
version=1.2.0
file=entraws-$version-darwin-arm64.tar.gz
gh release download "v$version" --repo itsthangtran/entraws --pattern "$file"
gh attestation verify "$file" --repo itsthangtran/entraws --source-ref "refs/tags/v$version"
tar -xzf "$file" entraws
```

The second `gh` command checks that this repository built the file for that release. Then move `entraws` to a folder in your `PATH`.

**Upgrading from 1.1.0:** it works at once, with your stored keys. Run `entraws setup` once more, and AWS commands no longer need Node.js.

Each profile in `~/.aws/config` needs your Entra tenant and the App ID URI of the AWS application:

```ini
[profile work]
azure_tenant_id = 00000000-0000-0000-0000-000000000000
azure_app_id_uri = https://signin.aws.amazon.com/saml
azure_default_role_arn = arn:aws:iam::123456789012:role/Developer
region = eu-west-1
```

Then connect the profiles to entraws:

```sh
entraws setup --dry-run   # show the changes
entraws setup             # make them
```

`setup` adds a `credential_process` line to every profile that has both `azure_tenant_id` and `azure_app_id_uri`, except profiles that already use another `credential_process` or have unusual characters in their name. It keeps a backup of the config file without any saved password, and removes old temporary keys of those profiles from `~/.aws/credentials`, because they would win over entraws. Long-lived keys are never removed. You can run it again at any time. Run it again when entraws moves to another folder, for example after you switch from npm to Homebrew or, with npm, change your Node.js version.

`azure_default_role_arn` is required when Entra ID offers you more than one role. If it is missing, entraws lists the roles you can choose from.

## Daily use

Use AWS as usual. Replace `work` with the name of your profile; `aws configure list-profiles` shows them:

```sh
aws sts get-caller-identity --profile work
```

- **First time:** a browser window opens. Sign in, and answer **Yes** to "Stay signed in?". Without that, a window opens each time the keys expire.
- **After that:** when an AWS command finds the keys missing or close to expiry, entraws renews them with the saved browser session, without a window. A window opens only when Microsoft wants you to sign in again. Your company decides how often that is; some require it every 12 hours. If a renewal fails, your command still gets the old keys until they expire.
- **The 50-second rule:** some AWS tools stop waiting after a minute, so entraws stops after 50 seconds. The window stays open for 5 minutes. Finish signing in, then run your command again.
- **If you close the window, leave it for 5 minutes, or the browser does not start,** entraws does not open another one for 10 minutes. To sign in sooner, run `entraws login --profile work`.

For a tool that reads only environment variables:

```sh
eval "$(aws configure export-credentials --profile work --format env)"
```

To use another Chromium browser, set `ENTRAWS_BROWSER` to the full path of its program.

### Company networks

To reach AWS through a proxy, set `HTTPS_PROXY` to its full address, such as `http://proxy.example.com:8080`, and `NO_PROXY` for hosts that skip it. Percent-encode special characters in the proxy user name and password, for example `%23` for `#`. entraws trusts the certificate authorities (CAs) that your system trusts, so a company CA works. To trust one more CA, set `NODE_EXTRA_CA_CERTS` to the path of its PEM file. The browser uses its own proxy settings.

### AWS over SSH on a Mac

macOS locks the Keychain for SSH sessions. Unlock it first:

```sh
security unlock-keychain
```

A saved browser session can renew keys over SSH, but a sign-in window cannot open there. When you need one, run `entraws login --profile work` on the Mac's own screen.

## Moving from aws-azure-login

Install entraws and run `entraws setup`. Your settings stay in `~/.aws/config`:

| Setting                        | In entraws                                               |
| ------------------------------ | -------------------------------------------------------- |
| `azure_tenant_id`              | Used                                                     |
| `azure_app_id_uri`             | Used                                                     |
| `azure_default_role_arn`       | Used. Required when you have several roles               |
| `azure_default_duration_hours` | Used, from 0.25 to 12. Default 1                         |
| `region`                       | Used to choose the AWS STS endpoint. Default `us-east-1` |
| `azure_default_username`       | Not used. You type it on the Microsoft page              |
| `azure_default_remember_me`    | Not used. Answer "Stay signed in?" on the Microsoft page |
| `azure_default_password`       | Never read. Delete it                                    |

## Comparison

Facts about the other tools come from their READMEs and npm pages on 2026-12-23: [aws-azure-login](https://github.com/aws-azure-login/aws-azure-login), [az2aws](https://github.com/kuma0128/az2aws), [awzars](https://github.com/moyataka/awzars).

|                                                      | entraws                                 | aws-azure-login                             | az2aws                                                          | awzars                        |
| ---------------------------------------------------- | --------------------------------------- | ------------------------------------------- | --------------------------------------------------------------- | ----------------------------- |
| Where you type the password                          | Microsoft's page                        | Terminal, or Microsoft's page in `gui` mode | Terminal, or the browser in `gui` mode                          | Microsoft's page              |
| Where the AWS keys are kept                          | Keychain, keyring, or encrypted file    | `~/.aws/credentials`                        | `~/.aws/credentials`, or a cache file with `credential_process` | OS keyring                    |
| Works as `credential_process`                        | Yes                                     | Not documented                              | Yes                                                             | Yes                           |
| Opens a sign-in window when an AWS command needs one | Yes                                     | No                                          | Not by default, it asks you to run a command                    | Only with `headless = false`  |
| Browser                                              | Your Chrome or Edge                     | Its own Chromium                            | Your Chrome, Edge or Chromium                                   | Your Chrome, Chromium or Edge |
| Direct runtime dependencies                          | One Go binary                           | 13 npm packages                             | 8 npm packages, with Puppeteer bundled                          | One Rust binary               |
| Platforms                                            | macOS; Windows and Linux (experimental) | Windows, macOS, Linux, Docker, Snap         | Windows, macOS, Linux, Docker                                   | macOS on Apple Silicon, Linux |
| GovCloud and China                                   | No                                      | Yes                                         | Yes                                                             | No                            |

If you need GovCloud or China, use az2aws.

## Security

- The Keychain, the keyring and Windows encryption (DPAPI) keep keys out of plain files. A program running as you can still read them.
- `~/.entraws/chrome` holds a signed-in browser session. Anyone who can use your account on this computer can use it. On macOS and Linux, entraws creates it readable by you only.
- entraws talks to the browser through a private pipe, not a network port. It asks the browser only for its list of pages and for requests to the AWS sign-in address (`signin.aws.amazon.com`, or `signin.aws.amazon.com.mcas.ms` when your company uses Microsoft Defender for Cloud Apps), and a test checks that a typed password never reaches entraws.
- It accepts only a SAML response to the request it made itself.
- A company proxy that inspects TLS, with a CA that your system trusts, can read the SAML response and the AWS keys.

To report a vulnerability, see [SECURITY.md](SECURITY.md).

## Limits

- The first sign-in needs a screen.
- The browser gets 40 seconds to start. The first start after a boot can be slow, so a sign-in window may open after your command has stopped waiting.
- Windows and Linux are experimental. WSL and servers without a keyring are not supported.
- Commercial AWS regions only, not GovCloud or China.
- Microsoft Entra ID only.

## Uninstall

1. In `~/.aws/config`, delete the `credential_process` lines that contain `.entraws/bin/entraws`. Do not restore the `.before-entraws` backup: it may be older than your other changes.
2. Remove the stored keys. On Windows they are in `.entraws`, which the next step deletes.

```sh
# macOS
while security delete-generic-password -s entraws >/dev/null 2>&1; do :; done
# Linux
secret-tool clear service entraws
```

3. Delete the `.entraws` folder in your home folder, then run `brew uninstall entraws` or `npm uninstall -g entraws`, or delete the program you downloaded.

## License

[MIT](LICENSE)
