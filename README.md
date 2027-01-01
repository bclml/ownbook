# Ownbook

**Your own backup system, which is also becoming your private media and social platform.** Your files, photos and conversations stay on hardware you own.

[![test](https://github.com/bclml/ownbook/actions/workflows/test.yml/badge.svg)](https://github.com/bclml/ownbook/actions/workflows/test.yml)

> **Early development.** Don't trust Ownbook with your only copy of anything yet. It has had no independent security review, and the storage format may still change.

## What works today

Ownbook is one program that turns an ordinary Windows or Linux computer into your box. No special device is needed. You use it through a private page in your browser.

- **Backup:** encrypted, scheduled, with every earlier version kept and a second copy on another drive
- **Recovery:** any one copy of your backup plus a code on paper brings everything back
- **Several people on one box:** everyone has their own section, locked with their own password, and can move out with all of it
- **Your other computers at home** can use the same box over an encrypted connection, and back up their files to it
- **Library:** photos, videos, music and documents from all your computers in one place, sorted by date, with search and albums
- **Link to your servers:** photos, videos, music and documents on network drives show in the library and stay where they are. Ownbook only reads them
- **Bring in your archives** from Google, Facebook, Instagram, TikTok and X. Dates, descriptions and albums are put back, and duplicates are kept once
- **Friends:** add each other by swapping two codes, with no account and no central server
- **Feed, messages, group chats and mail** between friends' boxes
- **Photos and videos in posts** that friends can look at, but not save or share from Ownbook. The place where they were taken is left out, and deleting a post cuts them off at once
- **A separate switch per friend** for your feed, photos and messages, which takes effect immediately
- **Finding friends again through Tor**, if a Tor program is installed
- **Help from friends:** a box that can be reached from the internet can connect friends who can't reach each other. Invites list two such boxes, taking turns, so new friends can find each other again after their addresses change

**Not proven yet:** connecting two real homes. Two homes that can't be reached from the internet, as on Starlink, connect directly in tests with imitation routers. Two real homes are the next test.

**Planned:** using the box from phones, a Mac version, carrying traffic for friends of friends, an Android app, accounts for young people, voice calls, and creator channels with subscriptions. See the [roadmap](https://github.com/bclml/ownbook/wiki/Roadmap).

## Try it

You need [Git](https://git-scm.com) and [Go](https://go.dev/dl/) (the version in `go.mod` or newer).

```
git clone https://github.com/bclml/ownbook
cd ownbook
go build -o ownbook.exe ./src/cmd/ownbook
```

On Linux, use `-o ownbook` and run `./ownbook`. Then, in PowerShell:

```
.\ownbook.exe run
```

Your page opens in the browser. Setup shows your recovery code once. **Write it on paper.** Windows may ask whether to let Ownbook through the firewall; friends can only connect if you allow it.

- [Getting started](https://github.com/bclml/ownbook/wiki/Getting-started): setup, friends and messages
- [Backup guide](https://github.com/bclml/ownbook/wiki/Backup-guide): using the backup from the command line

## Learn more

- [Wiki](https://github.com/bclml/ownbook/wiki): guides, how it works, and security
- [Specification](docs/spec-v13.md): the full plan

## Development

```
go test -tags attacktest ./...
```

The tag adds tests that run real encrypted nodes and attack them.

Each folder in `src` starts with a note saying what it is for (`go doc ./src/talk`, for example). To find your way:

| Folder in `src` | What it does |
| :--- | :--- |
| `cmd/ownbook` | The program itself: starts everything |
| `web`, `web/static` | The private page: its requests (Go) and what you see (plain JavaScript, no build step) |
| `house` | Several people on one box, each with a password |
| `box` | One person's section: ties together friends, backups and the library |
| `talk` | Posts, photos in posts, chat and mail between boxes |
| `mesh`, `share` | The encrypted network between friends, and the switches that limit it |
| `invite`, `netinfo`, `board`, `tor` | Becoming friends, and finding each other's address |
| `backup`, `places` | Encrypted backups, and the usual folders and drives |
| `library`, `media`, `archive`, `servers` | One place for all files, previews, archives from other sites, and files that stay on other servers |
| `homelink`, `linked` | Other computers in the home using the box |
| `identity`, `recovery`, `store`, `home` | Keys, the printed code, and the encrypted files on disk |

A click on the page goes from `web/static` to `web`, then `box`, then the folder that does the work. Rules worth knowing before you change something:

- Nothing a friend's box sends is trusted. Who is calling is worked out from their network address, never from what they say.
- A computer linked at home may only use the requests listed in `fromHome` in `web/athome.go`.
- Photos and videos in posts are never stored on a friend's box, and nothing may offer to save or share them (`talk/media.go`).
- Text from friends is only ever shown as text. The page's security policy blocks inline scripts and styles.

## Licence

[MIT](LICENSE). Networking is built on [Nebula](https://github.com/slackhq/nebula), also MIT.
