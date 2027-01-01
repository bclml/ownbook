# Ownbook

**Your own backup system, which is also becoming your private media and social platform.** Your files, photos and conversations stay on hardware you own.

[![test](https://github.com/bclml/ownbook/actions/workflows/test.yml/badge.svg)](https://github.com/bclml/ownbook/actions/workflows/test.yml)

> **Early development.** Don't trust Ownbook with your only copy of anything yet. It has had no independent security review, and the storage format may still change.

## What works today

**You can use this now,** from the command line on Windows and Linux:
- Encrypted backups of any folder, with every earlier version kept
- A second copy on another drive, damage checks, and repair from the good copy
- Full recovery from any one copy plus a code printed on paper

**Built and tested, but with no app to use it yet:**
- Encrypted connections between friends' boxes, directly or through a relay
- A separate switch per friend for feed, photos and messages, which takes effect immediately
- A feed, private and group messages, and mail between Ownbook users

**Planned:** web page and QR invites, Android app with photo backup, voice calls, and creator channels with subscriptions. See the [roadmap](https://github.com/bclml/ownbook/wiki/Roadmap).

## Try the backup

You need [Git](https://git-scm.com) and [Go](https://go.dev/dl/) (the version in `go.mod` or newer).

```
git clone https://github.com/bclml/ownbook
cd ownbook
go build -o ownbook.exe ./src/cmd/ownbook
```

On Linux, use `-o ownbook` and run `./ownbook`. Then, in PowerShell:

```
.\ownbook.exe setup -name "Your name" -store D:\ownbook-backup
.\ownbook.exe backup -store D:\ownbook-backup C:\Users\you\Pictures
.\ownbook.exe copy -store D:\ownbook-backup -to E:\ownbook-backup
```

`setup` shows your recovery code once. **Write it on paper.** The [backup guide](https://github.com/bclml/ownbook/wiki/Backup-guide) covers checking, restoring and recovery.

## Learn more

- [Wiki](https://github.com/bclml/ownbook/wiki): guides, how it works, and security
- [Specification](docs/spec-v13.md): the full plan

## Development

```
go test -tags attacktest ./...
```

The tag adds tests that run real encrypted nodes and attack them.

## Licence

[MIT](LICENSE). Networking is built on [Nebula](https://github.com/slackhq/nebula), also MIT.
