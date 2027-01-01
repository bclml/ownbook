YOURBOOK FOR DOS
===============

This disk backs up a DOS computer to your YourBook box. Nothing on the
computer is changed or removed.

You need a network card, and the "packet driver" that belongs to it. It
came with the card. Start it first, for example:

    NE2000 0x60 10 0x300

Then look at YOURBOOK.CFG with EDIT. Each BACKUP= line is a drive or folder
that is copied. INBOX= is where files go that you send to this computer.

Start it with:

    OBSYNC

The first time takes long. After that only new and changed files are
copied. You can put OBSYNC at the end of AUTOEXEC.BAT.

The connection is not locked, because these computers are too slow for
that. Use it only on your own home network. Keep this disk to yourself:
its code lets someone add files to your backup.
