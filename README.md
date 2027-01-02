# YourBook

**Your own backup system, which is also your private media and social platform.** Your files, photos and conversations stay on hardware you own.

[![test](https://github.com/bclml/yourbook/actions/workflows/test.yml/badge.svg)](https://github.com/bclml/yourbook/actions/workflows/test.yml)

> **Early development.** Don't trust YourBook with your only copy of anything yet. It has had no independent security review, and the storage format may still change.

## What it does

YourBook is one program that turns an ordinary Windows, Mac or Linux computer into your box. No special device is needed. On Windows it is also your web browser: YourBook is the first tab, and websites open in tabs next to it. On a Mac or Linux it opens in a window of a browser that is there already. Phones use the Android app.

**Backup**
- Encrypted and scheduled, with every earlier version kept, a second copy on another drive, and another at a friend's home if you like
- Checked every week, with a test restore. Any one copy plus a code on paper, or two trusted friends, brings everything back
- Other computers and phones at home back up to the same box. The phone app can then make room on the phone
- Backups that other programs made are found, and never touched

**Your library**
- Photos, videos, music and documents from everywhere in one place, sorted by date, with search inside documents
- Archives from Google, Facebook, Instagram, TikTok, Reddit and X, and online storage such as Google Drive, OneDrive, Dropbox and Nextcloud
- Files on other servers at home can show there and stay where they are

**Friends and family**
- Add friends by swapping two codes, with no account and no central server. Each has their own switches
- Feed, messages, mail, voice and video calls, and groups with voice rooms for gaming
- Photos and videos are only for looking at, unless you allow more. Young people's can never be passed on
- Several people on one box, each with a locked section they can move out with, and shared albums for the household
- Post to Mastodon, Bluesky and others, or open any site's own page with the post ready

**Creators**
- A channel from your own box or server: free, pay per view, subscriptions, or your own ads, with statistics
- Videos spread across viewers' boxes to ease the load, and several creators can share one site

**Every day**
- Documents, sheets and slides you can write together, PDF tools, household records, and changing files into other kinds
- Maps and books that work offline, podcasts, music, and a shop between friends
- Lights and plugs at home, and finding things, by typing or speaking
- One folder that is the same on all your computers

**Where it runs**
- Windows, Mac, Linux, BSD and Android, and from a browser at home on an iPhone or E Ink reader
- As the system of a NAS, an old PC or a Raspberry Pi, from a stick that YourBook makes. Even a computer that starts from DOS can be a box
- In a container (`config/compose.yaml`)

**What is not proven yet:** most of this has only been tested automatically on one computer. Two real homes, real phones, a real NAS and real payments come next. The [roadmap](https://github.com/bclml/yourbook/wiki/Roadmap) says how far each part is.

## Try it

Ready-made programs are on the [releases page](https://github.com/bclml/yourbook/releases/latest): take `yourbook-windows-amd64.zip` for most Windows computers, and `yourbook-android.apk` for a phone. They are early test versions. Or build it yourself:

You need [Git](https://git-scm.com) and [Go](https://go.dev/dl/) (the version in `go.mod` or newer).

```
git clone https://github.com/bclml/yourbook
cd yourbook
go build -o yourbook.exe ./src/cmd/yourbook
```

On Mac and Linux, use `-o yourbook` and run `./yourbook`. Then, in PowerShell:

```
.\yourbook.exe run
```

On Windows, double-click the program. It offers to install itself, with an icon on the desktop, and it can become the web browser of the computer (right-click its icon next to the clock). YourBook opens in its own window. When you close that, it keeps running; on Windows its icon is next to the clock. Setup shows your recovery code once. **Write it on paper.** Windows may ask whether to let YourBook through the firewall; friends can only connect if you allow it.

- [Getting started](https://github.com/bclml/yourbook/wiki/Getting-started): setup, friends and messages
- [Backup guide](https://github.com/bclml/yourbook/wiki/Backup-guide): using the backup from the command line

## Learn more

- [Wiki](https://github.com/bclml/yourbook/wiki): guides, how it works, and security
- [Specification](docs/spec-v13.md): the full plan

## Development

```
go test -tags attacktest ./...
```

The tag adds tests that run real encrypted nodes and attack them.

Each folder in `src` starts with a note saying what it is for (`go doc ./src/talk`, for example). To find your way:

| Folder in `src` | What it does |
| :--- | :--- |
| `cmd/yourbook` | The program itself: starts everything |
| `web`, `web/static` | The private page: its requests (Go) and what you see (plain JavaScript, no build step) |
| `house` | Several people on one box, each with a password |
| `box` | One person's section: ties together friends, backups and the library |
| `talk` | Posts, photos in posts, chat and mail between boxes |
| `mesh`, `share` | The encrypted network between friends, and the switches that limit it |
| `invite`, `netinfo`, `board`, `tor` | Becoming friends, and finding each other's address |
| `backup`, `keep`, `places`, `older` | Encrypted backups, copies at friends' homes, the usual folders and drives, and backups other programs made |
| `library`, `media`, `archive`, `servers` | One place for all files, previews, archives from other sites, and files that stay on other servers |
| `homelink`, `linked`, `same` | Other computers, phones and browsers using the box, and the folder that is the same everywhere |
| `groups`, `voice`, `hotkey` | Groups, calls and voice rooms, and the push-to-talk key |
| `albums` | Albums that people on one box share |
| `channel`, `channel/site`, `watch`, `certs` | Creator channels and their public page, watching and spreading videos, and web certificates |
| `online` | Accounts on other sites and online storage |
| `router`, `startup`, `qr` | Opening a router port, starting with the computer, and QR codes |
| `machine`, `olddisks`, `slots`, `flash` | The YourBook system for a NAS, exact copies of its old disks, its updates, and making sticks |
| `desk`, `pdf`, `convert` | Documents and records, PDF files, and changing files into other kinds |
| `pages`, `webpage`, `browser`, `tray`, `icon` | Web pages someone read, YourBook's own browser, and its icon next to the clock |
| `maps`, `books`, `music`, `podcast`, `shop` | One folder for each of these |
| `replay` | Music and videos from another box: fetched ahead, and kept a while to play again |
| `ask`, `think`, `speech`, `smart` | Understanding requests, by rules or a language model at home, hearing them, and switching things at home |
| `phone`, `guest`, `dos` | Real phone numbers, links for people without YourBook, and DOS computers |
| `hardware`, `tools`, `awake`, `update`, `sponsor` | What a computer can do, helper programs, staying awake, new versions, and sponsor cards |
| `between` | How one friend's box asks another for something |
| `identity`, `recovery`, `store`, `home` | Keys, what a password or friends open, and the encrypted files on disk |

Outside `src`: `android` is the phone app, a thin shell around the same program (`scripts/android.sh` builds it), `scripts/system` makes the system for a NAS, PC or Raspberry Pi, and `scripts/dos` starts it from DOS.

A click on the page goes from `web/static` to `web`, then `box`, then the folder that does the work. Rules worth knowing before you change something:

- Nothing a friend's box sends is trusted. Who is calling is worked out from their network address, never from what they say.
- A computer linked at home may only use the requests listed in `fromHome` in `web/athome.go`.
- Photos and videos in posts are never stored on a friend's box unless their owner allowed it, and a young person's never are (`talk/media.go`, `box/allow.go`).
- Text from friends is only ever shown as text. The page's security policy blocks inline scripts and styles.

## Licence

[MIT](LICENSE). Networking is built on [Nebula](https://github.com/slackhq/nebula), also MIT.
