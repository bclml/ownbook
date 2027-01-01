# YourBook specification v13

Replaces handover v12. It narrows the first version, changes the trust design, and adds creator earnings.

## 1. What YourBook is

**Your own backup system, which is also your media and social platform.** Backup comes first: it is useful on day one, before any friends join. Everything is open source under the MIT licence.

Your own box holds your photos, posts and messages, and you decide what each friend can see. You keep your identity and friends when you change hardware. Creators can also run a channel from their own box or server and keep what they earn.

## 2. What is included

The first goal is a trial with two families, then about 10 households that use it every week.

**The core**
- A box program for Windows, Mac and Linux
- The YourBook system for a home with one NAS, which keeps everything already on it (section 7)
- Invites by swapping two single-use codes, with no server involved, and by QR code in the Android app
- Feed, photos and direct messages, each with its own switch per friend
- An Android app with automatic photo backup
- Backup of chosen folders on computers, with earlier versions kept
- A second, encrypted copy on another drive or a friend's box
- Restore, for one file or everything
- Messages that wait, encrypted, when a friend's box is off
- Recovery by password, then by trusted friends
- Moving to a new box without re-adding anyone

**Everything else in this plan is built too:** documents, records, maps, offline books, web search, music, podcasts, a shop, smart home control by voice, calls to real phone numbers, a browser window, a drive maker and systems for a NAS, a Raspberry Pi and DOS computers. See section 9.

Being built is not the same as being proven. Section 8 says what has been tested, and what still needs real homes and devices.

### One box, several people

A box can serve a family, a couple or roommates. Everyone on it has their own section.

- **Separate by default:** each person has their own identity, sign-in, friends, switches, messages, photos and encrypted backups. People on the same box are not friends automatically, and see nothing of each other's unless they share it.
- **Shared on purpose:** a household can also have shared albums, folders and a group chat, with members chosen by the people in them.
- **Sleeping sections:** after YourBook restarts, a section stays locked, and its backups and messages wait, until its owner signs in once. That is the price of nobody else being able to open it.
- **Using it from any device:** each person signs in from their own phone or computer on the home network, over an encrypted connection.
- **The person who runs the box** can add people, set storage limits and remove a section, but the app gives them no way to read anyone else's. Each section is locked with its owner's password. Someone who controls the computer could still tamper with YourBook itself, so people should only join a box run by someone they trust. The app says this when they join.
- **Forgotten passwords** are reset with the help of friends or family that person chose. One of them sees a six-number PIN and passes it on once they are sure who is asking. Whoever runs the box can't do it alone.
- **Children's sections** can have a parent who manages friends and switches. The child can see that this is on.

**Several computers in one house**
- No special device is needed. YourBook is one program for Windows, Mac and Linux, and any ordinary computer running it can be the box.
- Each other computer in the house runs the same program and is asked one question: **use our house's box**, or **be its own box**.
- A computer that uses the house's box shows its owner's own section, and backs up that computer's files into it. It finds the box on the home network by itself.
- A linked computer can never open, choose or restore folders on the box's own computer. Otherwise people could read each other's files through YourBook.
- Files can come back to any computer the person signs in on.
- Any computer can become its own box later. The person's section moves there as described below, and the rest of the house carries on.
- The box has to be on for others to use it, so the best choice is the computer that is on the most.

**Moving out**
- Anyone can take their whole section at any time, without asking: identity, friends, messages, posts, photos, settings and every backup version.
- They can move it straight to another box in the same home with a one-time code, or save it to a drive and load it later. It is encrypted with their own password.
- Friends notice nothing and add nobody again, because the identity stays the same.
- The old section stops before the move starts, so that no message arrives in between. Messages wait on friends' boxes meanwhile. The move can be undone as long as the new box never started, and the old copy is deleted only when its owner says so. Two boxes must never run the same identity at once.
- Shared albums stay with the household, and the person leaving can take a copy of any they belong to.
- If the person running the box removes someone, that person first gets 30 days to take their section with them.

### Simple enough that nobody needs a manual

- It works for everyone, from teenagers to people who never touch a setting to people who want every detail. It looks like the apps they already know, and is never childish.
- Technical details, such as full paths and safety numbers, are there for those who open them and out of the way for everyone else.
- Setup asks one thing at a time, in everyday words.
- Nobody types a folder path or a network address unless they choose to.
- The menu always shows whether everything is backed up, and what is new.
- Anything that can't be undone is explained in one plain sentence first.

## 3. Trust and networking

- **Everyone signs only their own devices.** v12 had each box signing certificates for its friends, which would need one certificate and one network per friend. Now a box trusts a friend's signing authority and keeps the switches as local rules.
- **Switches are enforced twice:** by the network layer, per port, and by the app.
- **Changes apply to open connections,** not just new ones. Nothing is reissued to the friend.
- **Addresses come from public keys.** Every rule checks both the address range and who signed the certificate. Without this, one friend could claim another friend's address.
- **Nobody has to pay for a server, and no central server is required.** Boxes connect in this order:
  1. On the same home network
  2. Directly over the internet, using IPv6, an open port, or the address a free public service reports
  3. Through a friend's box, when that friend has chosen to help and can be reached from the internet
  4. Later, and only if the trial shows a need: a free relay allowance or a pool of volunteers, for messages and calls only. It must stop before it costs anyone money.
- **Two people who both have strictly restricted internet, and no friend who can help, may not be able to connect.** The app must say so rather than fail silently.
- **A helper cannot read what it passes on,** but it learns which of its friends exist, their internet addresses, and who looks up whom. Helping is off unless switched on, and the app explains this.

### The Android app

It is the same YourBook program in a small app, so everything on the page works there too.

- It normally uses the household's box. Scan the code that the box shows. A code made for someone's own device also signs it in, once, within 10 minutes; codes for others don't.
- **Firewalls:** if the phone can't connect to the box, the box connects to the phone. While a code is fresh, or a linked device is missing, the box sends small packets to the addresses of its own home network (port 4752). Both sides check each other's key before anything is said. This can't help on a Wi-Fi that keeps its devices apart.
- An account that was first made on the phone stays there, asleep, while the phone is linked.
- A long backup saves what it has now and then. So photos show in the library early, and an interrupted backup goes on where it was.
- It backs up photos and videos, and other files if the person allows that, whenever it can reach the box.
- **Away from home,** it reaches the box through the person's own private network, directly or through a helping friend's box. Someone must have signed in on the box since it last started. Unlinking the phone on the box shuts it out at once.
- **Make room on the phone:** backed-up files can be removed from the phone, all of them or only older ones. The box first reads its copy back from its drive and compares it with the file. Photos and videos go to the phone's trash for 30 days. What was removed stays in the library. YourBook warns if the box has no second copy.
- Notifications say who wrote or calls, never what. They come without any company's server. A sleeping phone can therefore notice a message or call up to 10 minutes late, and calls may be missed. It notices at once while it is in use or charging.

### iPhones, E Ink readers and other devices with only a browser

There is no iPhone app. At home, a browser can use the box's whole page instead.

- It is off until the person who runs the box allows it. Each browser is let in with a one-time code to scan, and can be removed.
- The browser warns once that it doesn't know the box, because nobody outside the home vouches for it.
- It works only at home, and can't back up the phone's photos by itself. Files can be added by hand.
- Slow screens, such as E Ink, get strong contrast and no movement.

### One folder on all computers

A person can choose one folder that is the same on all their computers.

- Older versions, and deleted files, stay in the backup.
- A file changed on two computers at once is kept twice.
- If most of the folder disappears from one computer, YourBook asks before it deletes anything elsewhere. If the folder itself is missing, such as on an unplugged drive, nothing happens.

## 4. Offline messages

If a friend's box is off, the message waits on the sender's box. It can also wait on a mailbox: a mutual friend's box that has offered to help, or an optional server.
- It is encrypted to the recipient before it leaves the sender, and signed by the sender.
- The mailbox sees recipient, size and time, never the content.
- Messages are deleted once collected, or after 30 days. Mailboxes have size limits.
- The sender keeps the message until the recipient confirms it, so losing the mailbox loses nothing.

## 5. Recovery

1. **Password.** The identity and its replacement key are sealed with the password, on the box and in every backup store. A backup folder and the password bring everything back. The backup must be stored somewhere other than the box. Anyone who gets a copy of the store can try to guess the password, so it must be a strong one.
2. **Trusted friends.** Any 2 of 3 chosen friends can restore it together. One friend alone learns nothing.

Recovery restores identity and friends. Files come back from the second copy.

**What must be true before advertising YourBook as a backup system**
- **One folder for everyone's backups:** whoever sets the box up picks a folder on a drive. Each person has a folder with their name in it, locked with their own key, and their library reads from it. Choosing another folder moves all backups there. Another drive gets a full copy that is read back before the old one goes, so one whole backup exists at every moment.
- Files on one box are one copy, not a backup. YourBook shows a clear warning until a second copy exists somewhere else.
- Deleting a file on a phone never deletes the backup, and damaged or ransomed files never replace good earlier versions.
- YourBook regularly checks stored files for damage and restores a sample to prove that it works.
- It warns the owner when a device has stopped backing up.

**Built:** once a week the box reads its whole backup back, repairs damage from the second copy, and puts one random file back together as a test. It warns when a linked computer or phone hasn't backed up for a week.

**A copy at a friend's home (built):** a friend can offer room on a drive, and the box sends them an encrypted copy, a little at a time. They can't open it, and see only its size. It never goes through a helper's box. It can be fetched back, or handed over on a drive.

If a box was stolen, its thief may hold the identity key. Recovery alone does not lock them out. So a person can replace a stolen identity: their trusted friends confirm it, and their friends' boxes then refuse the old one.

## 6. Creator channels

The creator chooses, per video or for the whole channel. YourBook takes no cut.

### Ways to earn
| Option | How it works |
| :--- | :--- |
| Free | Anyone with access can watch |
| Pay per view | One payment unlocks one item, for good or for a set time |
| Monthly subscription | Access while paid up, with optional tiers, trials and a grace period for failed payments |
| Creator's ads | The creator adds their own sponsor clips or cards and keeps all the income |

These can be combined, such as free with ads and ad-free for subscribers.

### Payments
- Money goes from the viewer to the creator's own payment account. YourBook never holds it or sees card numbers.
- The payment provider still charges its fees. Taxes, refunds and chargebacks are the creator's responsibility.
- A confirmed payment creates a signed pass with an expiry date. Renewals extend it; cancellation lets it run out.

### Statistics
- **Content:** views, unique viewers, watch time, average percentage watched, and where people stop watching
- **Money:** income by item, tier and month; new, renewing and cancelled subscribers; failed payments
- **Ads:** times shown, completed and clicked, per sponsor, with a report to send the sponsor
- **Server:** bandwidth, simultaneous viewers, and cost per viewer
- Export to CSV

Statistics stay on the creator's server. Creators see totals by default, not what each named person watched, and viewers are told what is counted. Creators control their own numbers, so sponsors have only the creator's word for them unless an independent check is added.

### Two sizes of channel
| | Home channel | Public channel |
| :--- | :--- | :--- |
| Runs on | Home box | Data-centre server, including 100-gigabit and faster |
| Audience | Friends and small groups | Thousands or more |
| Joining | Single-use QR code | Reusable QR code |
| Delivery | Private friend network | Ordinary HTTPS with signed passes |

The private network is not used for public channels. It keeps rules for every person on every box, which suits hundreds of people, not hundreds of thousands. A public server also never holds the creator's identity key or private photos.

### Reusable subscription QR code
- One code can go on a video, poster or website, and any number of people can use it.
- It opens the channel page with its price and tiers. Scanning alone gives no paid access.
- The creator can set an expiry date, a limit on sign-ups, a discount or trial, and can switch the code off.
- Each code has its own statistics, showing which poster or video brought in subscribers.
- Subscribers never become friends, and never gain access to private photos, messages or the home box.

### Creator networks
Several creators can share one platform, similar to the streaming site Nebula. For example, five creators can combine their videos in one place.

- **For viewers:** one site with a joint home page, search, playlists and recommendations by the creators, and a single subscription for everything. "More like this" is worked out in the viewer's own browser.
- **For creators:** each keeps their own channel, identity, prices, statistics and original files. A video can be on the network, on their own channel, or both.
- **Hosting:** everything on one large server, or each creator on their own server with the network linking them together.
- **Shared income:** members agree on the split before launch, such as equal shares, by watch time, or a mix. Each creator can see the figures behind their share. YourBook works out each share, but whoever runs the network pays the members. Paying each creator directly through the payment provider is not built.
- **Running it:** members choose who can invite or remove creators, set prices, and handle reports and takedowns. Changing the income split needs every member's agreement.
- **Leaving:** a creator can leave at any time with their videos, statistics and own subscribers. Viewers who paid the network keep what they paid for until their period ends.

### Sharing that spreads the load
When someone shares a creator's video, their box first downloads a copy, and their friends watch from that copy. The more a video is shared, the more places it can be watched from, and the less the creator's server has to send.

- **Same video, guaranteed:** the creator signs every video, split into pieces. A viewer's device checks each piece, so a sharer can't change the video, remove its ads or pass off a fake.
- **From several places at once:** a viewer fetches pieces from whichever friends' boxes are close and quick, and from the creator's server for the rest. If a box goes offline, the video keeps playing from the others.
- **Paid videos stay paid:** shared copies are locked, and the key comes only from the creator, to people with a pass. A box that helps to spread a paid video can't watch it without paying.
- **The creator stays in control:** each video can be marked as free to spread, spread only while locked, or never spread. The link always leads back to the creator's channel.
- **Statistics still work:** viewers' devices report views and ads to the creator as totals, wherever the pieces came from. These numbers depend on those devices being honest.
- **Changes and removal:** boxes regularly ask the creator whether a video was replaced or withdrawn, and then stop sharing it. This works for boxes that follow the rules; nobody can force a changed program to delete a copy.
- **How long to keep it:** each person decides what happens to someone else's video after watching or sharing it: don't keep it, keep it for a few days, for a few weeks, or until they remove it. They set a usual choice once and can change it for any video. A share whose copy is gone still works, by fetching from other boxes or the creator. The creator's own limits come first.
- **Fair to the sharer:** people choose how much space and upload speed they give. Copies nobody watches are removed first, and never anything of their own. Sharing pauses on metered connections, where the system says so.
- **Private by default:** a sharer's friends fetch only from friends. Strangers never learn who shared or watched something.

Home upload speeds set the limit: 20 Mbps carries about four viewers at 5 Mbps. Many small boxes add up, but a new video still needs the creator's server until it has spread.

### Limits to be honest about
- A paying viewer can still record their screen. Passes stop casual sharing, not determined copying.
- At 5 Mbps per viewer, a full 100-gigabit link carries about 20,000 simultaneous viewers at best. Larger audiences need several servers.
- App stores restrict how apps sell digital content. Payment on the web avoids most of this, but the rules must be checked before store release.
- Public channels need reporting, takedown and blocking tools before launch.

## 7. Feed, messaging, mail and voice calls

**Feed**
- Short posts in time order, like Twitter, with replies and likes to follow. No algorithm decides what you see.
- Posts go only to friends with the feed switch on. Public posting belongs to creator channels.

**YourBook Mail**
- Longer letters with a subject, an inbox and attachments, sent only between YourBook users.
- It uses the same encrypted delivery as messages, so it needs no separate mail server.
- Only friends can write to you, so strangers cannot send spam.
- It does not exchange mail with Gmail, Outlook or other outside services.

**Messaging**
- One-to-one messages have text, photos, voice messages, and sent and delivered marks.
- In group chats, each member's box receives its own encrypted copy, so a chat does not depend on one person's box being on. Everyone in such a chat must be friends. Groups, below, are for people who aren't all friends with each other.

**Voice calls**
- Calls are app to app, encrypted, and free. They use the same connection as everything else: direct where possible, relayed otherwise.
- Calls have their own switch per friend. Being able to message someone does not mean being able to call them.
- The Android app rings like a normal phone call, including on the lock screen, where it shows only who is calling. Waking a sleeping phone reliably would need Google's push service, which would learn that something arrived. YourBook doesn't use it, so a sleeping phone can miss a call.
- Missed calls appear in the chat, with optional voicemail.
- Calls can have video and a shared screen.
- Real phone numbers work through a provider such as VoIP.ms, with an account the person pays for. A person's real number is never shown to friends unless they choose to share it.
- Emergency calls always go to the phone's normal dialer, never through YourBook.

### Private shares can't be passed on

- Everything shared with a person or group is private to them unless its owner marks it as free to share. Private is the usual setting.
- Private things have no share button for the people who receive them. A friend's box also refuses to send them to anyone else, and the owner's box gives them only to the people chosen.
- For each post or message with photos or videos, the owner chooses: only look, also save a copy, or also share. Only looking is the usual setting, and then nothing is ever stored on a friend's box. Taking a post back stops it for everyone at once, except for copies the owner allowed people to save.
- "Free to share" is for posts and videos meant to spread, such as a creator's. The choice is shown clearly before posting.
- To be honest about the limit: someone can still take a screenshot, photograph the screen, or change their own copy of the program. YourBook says so where people choose, and nothing stops a friend who means to break trust.

### Young people's pictures don't spread

Kids can have friends on YourBook like anyone else. What they post is read-only: friends can look at it, and that is all.

- Friends of someone under 18 get no way to save, copy, download or reshare their pictures and videos. This is a rule of the program, not a setting someone can be talked into changing.
- Their pictures are never stored on a friend's box. They are fetched from the young person's own box each time someone looks, in a smaller size and without the place where they were taken.
- Posts go only to their own friends, never to friends of friends. Nothing of theirs can be marked as free to share, and they can't have a public channel.
- Taking a post back makes its pictures unavailable to everyone at once.
- An adult in the household sets up the account, and can choose to approve new friends. The young person can see what the adult can see.
- Anyone can report a picture of themselves to the person who posted it and ask for its removal, in one step.
- YourBook can't check someone's real age, and can't stop a screenshot or a photo of the screen. Parents and young people are told this plainly.

### Groups with voice rooms, for gamers and friends

Similar to Discord, but run by the people in it.

- **A group** has text channels and voice rooms. Whoever creates it chooses who can join and who can manage it.
- **Voice rooms are always open.** People drop in and out without calling anyone, and everyone sees who is in which room.
- **Made for playing:** push-to-talk that works while a game is on screen, noise reduction, a volume for each person, mute and deafen.
- **Sound goes through one box, the group owner's,** directly when possible, which keeps the delay low. Helping friends' boxes carry it when not, with more delay.
- **The group owner's box passes the sound on,** so a room can have up to 25 people. That box needs the upload speed for it.
- **Push-to-talk during a game** works on Windows. YourBook watches only the one key that was chosen. Elsewhere the key works while the page is in front.
- **Cameras and screens** can be shown, up to 4 at a time. They need far more upload speed than voice.

### Connected social media and online storage

People already have years of photos, posts and files on other sites. YourBook can bring them home, keep them backed up, and post to those sites from one place.

**Bring everything home**

- Import the archive a site gives its own users, such as Google Takeout or Facebook's and TikTok's "download your data". The person asks the site for it and gives the file to YourBook, which sorts it into albums, posts and messages. This needs no permission from the site, no developer account and no payment, so it comes first.
- **Normally, no sign-in to YourBook is needed for online storage.** If a computer already has the Google Drive, OneDrive, Dropbox or iCloud program, YourBook backs up that program's folder like any other.
- Connect online storage directly, without that program, and copy new and changed files regularly. Something deleted there stays in the backup.
- Imported things are private until their owner shares them. Archives contain other people's messages, so those are never shared automatically.

**One library, well organized**

- Documents, pictures and videos from every site, computer and phone appear together in one library, not in a separate pile per site.
- It sorts itself: pictures and videos by the date they were taken, documents by type and date. Albums and folders from the old site are kept, and everything can be filtered by where it came from.
- The same picture from several places is shown once. Exact copies are stored once. Copies that only look alike, such as a smaller version from Facebook, are grouped with the best one on top, and nothing is deleted without asking.
- Dates, places and descriptions that a site puts in separate files are joined back to their pictures.
- Search covers names, dates, places, descriptions and the text inside documents. It runs on the box, so nothing is sent anywhere.
- After an import, YourBook shows what came in, what was already there and what could not be read, so people know before they close an old account.

**Post from YourBook**

- **The normal way uses the account someone already has.** YourBook opens the site's own page for a new post, with the text in it, and the person presses Post there. On a phone, it hands the text and photos to the site's app. This needs no developer account and costs nothing, also on X.
- Mastodon and Bluesky let any program post, so YourBook can post there by itself.
- Write once and choose where it goes: YourBook friends, and any connected sites. Each choice is visible before posting, and nothing goes to another site without the person choosing it.
- Show whether each site accepted the post. Afterwards, show its likes, shares and comments there, and allow changing or deleting it, where the site lets programs do that. Mastodon and Facebook Pages allow both. Bluesky and X allow only deleting, and X charges even for looking.
- YourBook uses each site's official connection. It never asks for the password of another site and never pretends to be a person using a browser, which can get an account blocked.
- Access given by a site is kept in the person's locked section, leaves the box only to reach that site, and can be removed at any time.

**What the sites allow (checked in December 2026, and they change it often)**

| Site | Posting from another program |
| :--- | :--- |
| Facebook, own profile | Not allowed since 2018. YourBook can prepare the post and open Facebook's share window |
| Facebook Pages | Possible, after Facebook reviews the program |
| TikTok | Private posts only, until TikTok has audited the program |
| YouTube | Uploads stay private, until Google has audited the program |
| X | Possible, but X charges for each post |

Instagram, and the rules for connecting online storage, still need checking.

These reviews are for a named developer. YourBook has no company or central server behind it, so there are two ways to connect without the site's own program. The project can register once with each site, and then everyone just signs in on that site's page. Until then, technical people can enter their own registration. Google only lets the public sign in to read a whole Drive after it has checked the program, which takes a yearly security review. Where a site says no, YourBook prepares the text and pictures and opens the site's own page to finish.

**Built:** archives, the folders of storage programs, direct connections to Google Drive, OneDrive, Dropbox and WebDAV (such as Nextcloud), the sites' own post pages, and direct posting to Mastodon, Bluesky, Facebook Pages and X. The direct connections have only been tested against imitations of those sites. TikTok and YouTube work through their own apps on a phone.

A young person's posts can't be sent to other sites from YourBook.

### Backups that are already on a computer or drive

Many people already use Time Machine, Windows File History or system images, a Linux backup program, or a network drive's own backups. Setting up YourBook must never cost them one.

**Built:** YourBook only makes a new folder of its own. It refuses to start a backup in a folder that holds anything, and never formats a drive.

YourBook shows backups that other programs made, and offers:

- **More about them:** how old each one is and how big.
- **Choices:** leave it and use the free space, use another drive, or copy it somewhere else first. A copy is checked before YourBook calls it safe.
- **Copy it as it is,** so the program that made it can still restore from it. Some backups, such as Time Machine's, can only be copied with the system's own tools, so YourBook shows the steps instead.
- **Bring in the files,** from Windows File History and Time Machine drives this computer can read, so old versions of photos and documents also appear in the library.
- **Watch the space.** It warns when the old backup and YourBook would fill the drive together.
- **The YourBook system for a NAS** takes over whole disks, so it has stricter rules. See "Turning a network drive into a YourBook box".

### One NAS, or several servers

Homes start from different places, so YourBook offers both of these. Neither replaces the other.

| What they have | What they can do |
| :--- | :--- |
| **One NAS** | Make it the platform: it becomes the YourBook box, and keeps everything already on it. See "Turning a network drive into a YourBook box" |
| **Several servers** | Build a box, then link to the servers. Their files show in YourBook and stay where they are. See "Photos and videos already on network storage" |

Someone with one NAS can also just link to it, and someone with several servers can turn one of them into the box and link to the rest.

### Photos and videos already on network storage

Some homes keep everything on a network drive (NAS). It should show up in YourBook without being moved, renamed or changed.

**Built:** linking up to 50 folders on network drives or other servers, with small previews of photos that still show while the server is off. Files are opened only for reading. If a folder is suddenly empty or can't be reached, the old list stays. Looking through a server can be paused. YourBook can search the home network for servers when asked. On Windows it can also sign in to one and keep the password in the person's locked section. On Linux and Mac, connect to the server with the system first.

- **Find it:** show network drives beside the other drives, instead of asking for a typed path. The password for the drive is kept in the person's locked section.
- **The person chooses for each folder:** *show only*, where files stay on the network drive and YourBook keeps just small previews and a list, or *show and back up*, where a protected copy is also kept on another drive.
- **Say it plainly:** a folder that is shown only is not backed up. A network drive with several disks survives a failed disk, but not theft, fire, deletion or ransomware.
- **Read only:** YourBook never writes to, renames or deletes anything in those folders.
- **When the drive is off,** the library still shows previews and says where the files are. An empty or missing folder must never be taken to mean that everything was deleted.
- **Start gently:** the first look through a large collection runs in the background, can be paused, and carries on after a restart.
- **Use it as a backup drive too:** a network drive can hold the backup, or the second copy, in a folder of its own.
- **For a home with one NAS,** the NAS itself can become the box. See the next part.

### Turning a network drive into a YourBook box

Some people will want YourBook to replace the system on their NAS. **The rule: nothing they had before is ever lost.** That covers files, and also old versions, backups of other computers, shared folders, user accounts and settings.

YourBook is the NAS's own system. It is not an app beside the old one.

1. **Start from a USB stick.** The YourBook system runs from the stick. The old disks are opened read-only and are not changed, and their files show in YourBook at once. Taking the stick out brings the old system back.
2. **Keep everything.** Exact copies of the old disks go to other disks, and every copy is read back and compared.
3. **Take over the disks.** Only when the person asks for it, and only after every step below.

**Built:** all three steps, as a system for ordinary 64-bit PC-type NAS models. **Tested only with pretend disks.** It has not run on a real NAS.

**Before replacing anything:**

- **Look and list:** every disk, folder, old version, backup, encrypted folder and app, with sizes. Anything YourBook can't read is shown by name, never skipped silently.
- **Check the disks' health.** A failing disk is copied first, and nothing else happens to it.
- **Make a full copy on other disks,** including the old system and its settings where the model allows it. Without enough room for the copy, replacing is not offered.
- **Check the copy** by reading every file back and comparing it with the original, then opening a sample together with the person.
- **Practise going back.** The way to restore the old system is written down, printed and tested where possible before anything is erased.
- **Keep the old disks untouched** where new ones can be used. Otherwise, keep the full copy until the person says it can go, and never delete it automatically.
- **Survive a power cut:** every step can be stopped and carried on, and erasing is always the last one.

YourBook never converts disks in place, because a power cut or failing disk halfway through could lose everything. If any check fails, it stops and leaves the NAS as it was.

Needs real hardware of each model to test. A model is offered only after its whole path, including going back, has been tested.

### Homes on Starlink and other shared addresses

Starlink's ordinary home plans share one public IPv4 address among many customers, so opening a port on the home router does nothing. Measured on one Starlink home on 2026-12-31:

- The shared address is confirmed: the first step outside the home is in the range reserved for it.
- The outside address and port stay the same whichever server is contacted. Two such homes can normally connect directly if both send at the same moment, once each knows the other's current outside address **and port**.
- IPv6 worked for web traffic, but two UDP tests got no answer, so YourBook can't count on it there.

**Built, and tested with imitation routers at least this strict:**

1. **The outside address and port of YourBook's own connection** go in the invite and reply codes, and are kept in use every 25 seconds. Two such homes connect directly with nobody helping.
2. **Any friend still connected to both passes on new addresses.** The notes are sealed with a secret from the invite, so that friend can't read them.

3. **Friends' boxes that can be reached keep a notice board,** so two people find each other again even if they have no friend in common. See the relay mesh below.

**Still a problem:** if a box behind a strict shared address gets a new outside port, it can only reach friends whose boxes accept connections from the internet. If a whole group is on Starlink and everyone's address changes at once, they need such a box, or must swap codes again. The relay mesh is for this.

None of this has been tested between two homes yet.

### Relay mesh

Friends' boxes that can be reached from the internet take turns helping everyone else. There is no central server, and nobody has to pay.

**Built, and tested with imitation routers:**

- **Joining is a choice.** A box helps only if its owner switches on **Help friends connect**, which explains that friends and the people they invite learn its internet address.
- **Passing on addresses comes first,** because it is tiny. A helper keeps a small notice board for sealed notes, and most connections then become direct. A stranger can leave a note only if one of the helper's friends is waiting for it, and doesn't become the helper's friend or enter its network.
- **Tested, not assumed.** A box counts as reachable only after it answers a friend's box on a new connection. This is checked again every 10 minutes, and a box that stops answering is left out after half an hour. A few kinds of router could pass this test and still turn strangers away.
- **In every invite.** The code lists two working helpers from the inviter's friends. Each new code takes the ones used longest ago, so the work is spread out. Nothing else about those friends is shared.
- **Kept up to date.** Friends' boxes tell each other their current helpers whenever they connect.

**Carrying traffic (built):**

- **Carrying traffic is the fallback.** Helping a friend of a friend needs a short-lived pass signed by the friend in common. Owners set speed and monthly limits. Messages and calls come first, and backups and video are never carried unless the owner allows it.
- **What a helper learns:** the internet addresses of the boxes it helps, when they connect, and how much they send. Never the content.
- **Its limit:** the mesh needs at least one box that can be reached. A group where everyone is on Starlink or similar has none of its own, and depends on friends of friends.

## 8. What is built, and what is proven

Each part has one of these states:

- **Automatic tests:** tests run real boxes against each other on one computer, including attacks and damaged files.
- **Imitations only:** tested against something that pretends to be the other side.
- **Needs the real thing:** nobody has used it on real devices or between real homes.

| Part | State |
| :--- | :--- |
| Keys, permissions and switches per friend | Automatic tests |
| Paper code, trusted friends, replacing a stolen identity | Automatic tests |
| Feed, stories, polls, replies, messages, mail, groups and voice rooms | Automatic tests for what is sent; sound and picture between real homes **need the real thing** |
| Messages that wait on a friend's box | Automatic tests |
| Backup, second copy, checks, copy at a friend's home, restore | Automatic tests |
| One folder on all computers | Automatic tests |
| Several people on one box, moving out, linked computers, a browser at home | Automatic tests; an iPhone **needs the real thing** |
| Starlink and other shared addresses, relay mesh, router port | Imitations only |
| Finding friends again, and reaching your own box, through Tor | Automatic tests on the real Tor network |
| Files on other servers at home | Automatic tests against our own server; real NAS models **need the real thing** |
| Archives from other sites | Made-up archives only |
| Online storage and posting to other sites | Imitations only |
| Creator channels, earning, statistics, networks, spreading videos | Automatic tests; payments with an imitation of Stripe |
| The YourBook system for a NAS | A virtual NAS with RAID goes through all of it on every change: copy, look inside, replace, restart, files back; a real NAS **needs the real thing** |
| DOS: backing up, and starting the system | On virtual computers with FreeDOS, on every change; a real one **needs the real thing** |
| Raspberry Pi image | Built, never started; **needs the real thing** |
| The Android app | Setup, backup, linking to a box and making room were used by hand on an emulator; a real phone **needs the real thing** |
| Documents, sheets, slides, records, PDF, shop, music, podcasts, search, maps and books | Automatic tests, with small made-up maps and books |
| Ordinary phone numbers | Imitation phone company only |
| Lights and plugs, and talking to YourBook | Imitations only |
| Signed updates, sponsor cards, drive maker | Automatic tests; switched on since 0.1.3 |
| Hardware room, drive health, pace | Used on one Windows computer |
| The browser | Used on one Windows 11 computer, and an automatic test there |
| The browser on a phone | Used on a simulated phone; a real one **next** |
| Several computers as one box | Automatic tests, and two copies of YourBook on one computer; real old computers **next** |

**Next:** the two-family trial, then an independent security review before anyone is told to rely on it.

## 9. The rest of the platform

### Daily use
- **Documents:** text, sheets with formulas, slides and lists, which friends can edit together. PDF files can be joined, split, filled in, marked and signed.
- **Records:** maintenance, warranties, spare parts, trips and expenses, contacts, a journal, and invoices as PDF.
- **Changing files:** videos, sound and pictures, many at once. Text in scanned papers can be read and searched.
- **Maps and books offline:** street maps of a chosen region, and whole websites packed as ZIM files.
- **Browser:** on Windows, YourBook is a browser with its own tabs, address bar and downloads, made with the web engine that comes with Windows. Its first tab is YourBook. Elsewhere it borrows a browser that is installed, with a separate profile; an own one for Mac and Linux is **next**.
- **Browser on a phone:** the Android app is a browser too, with tabs, favourites and downloads, and Android can use it instead of Chrome. Websites run apart from YourBook, with cookies of their own. Its menu saves a page in YourBook. What someone visits stays on the phone. It uses Android's own web engine.
- **Web pages:** the browser remembers what someone read, so they can find it again. Bank, login and mail pages are left out. Friends can search only what was offered to them.
- **Music and podcasts,** with playlists that friends may listen to.
- **Shop:** sell to friends, with downloads, pick-up and opinions that the buyer signs. Payment is arranged between the two people.
- **Asking, typed or spoken:** switch lights and plugs at home, and find files, pages and records. Everything runs on the box, and answers are text.
- **Guest links:** a few photos or files for someone without YourBook. They work at home, and anywhere with Tor Browser.
- **At home only:** a person can keep their section off the internet.

### Devices
- **Checker:** says what a computer, NAS or Raspberry Pi is good for.
- **Pace:** YourBook suggests light, standard or full for each computer. Light ones skip big jobs.
- **Several computers as one box:** any computer at home can help the box with one switch. The box gives each one what it is good at: reading files for search, turning speech into text, making smaller videos, or keeping a second copy of the whole backup, which goes to the one with the most free room. The copy stays locked, and nothing in it is deleted. A helper always asks and the box only answers, so it may be switched off at any time. It sees only the files of the person who linked it.
- **Who is being backed up now:** the Backup page lists each person and device with its progress. Whoever runs the box sees everyone, others see themselves. It never shows which files.
- **Drive maker:** writes a stick for a new box on any desktop computer. It offers only removable drives, and checks what it wrote.
- **System:** for 64-bit and 32-bit PCs and NAS models, and the Raspberry Pi 3, 4 and 5. It keeps two copies of itself, and goes back to the old one if a new one doesn't start.
- **DOS:** a 32-bit computer can start the system from a folder on its DOS disk, and nothing there is changed. An older one can send files to a box at home. That connection is not encrypted.
- **Containers** for a NAS that keeps its own system, as an option next to the two ways above.
- **Updates** are signed. They are looked for once a day, and installed only after a yes, or at night if the person chose that.

### Paying for the project
A signed list of sponsor cards can appear after every 13 posts in the feed and after every 12 videos. Nothing about the viewer is sent, young people never see them, and there are none anywhere else.

### What was left out on purpose
| From the first plan | Instead |
| :--- | :--- |
| WireGuard as another network | Nebula does all of it. Two networks would mean two sets of rules to get right |
| S3 and similar storage for big servers | A public server uses its own disks |
| A bulletin board for a town | A group with a text channel. A public board would need someone to watch over it |
| Playing from paid music services | They don't allow it |
| Fan curves and bay lights of each NAS brand | The NAS's own control keeps running. YourBook watches the heat and shows problems on the page |
| An iPhone app | The box's page in the phone's browser, at home |
