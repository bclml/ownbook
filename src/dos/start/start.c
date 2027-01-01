/* OBSTART: starts Linux from DOS. The YourBook system for computers with DOS is
 * a folder with a kernel, its first files (the initrd) and START.TXT, which
 * names them and gives the kernel its options. See scripts/dos.
 *
 * It reads both files into memory above 16 MB, so DOS itself stays whole until
 * the last moment and can still show an error. Then it starts the part of the
 * kernel that runs in real mode, as described in the kernel's own
 * Documentation/arch/x86/boot.rst. Nothing on the disk is changed.
 *
 * Build with Open Watcom:
 *   wcl -ms -3 -os -bt=dos -fe=OBSTART.EXE start.c
 */
#include <dos.h>
#include <fcntl.h>
#include <i86.h>
#include <io.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

typedef unsigned char u8;
typedef unsigned short u16;
typedef unsigned long u32;

#define PIECE 16384U
#define KERNEL_AT 0x1000000UL /* 16 MB: where this kernel likes to be anyway */
#define LINE_AT 0xE000U       /* in the segment of the first part, after its heap */

static u8 piece[PIECE], back[PIECE];
static char options[1024], kernel[64], initrd[64];

static void fail(const char *why) {
    printf("\n%s\n", why);
    exit(1);
}

/* A memory manager such as EMM386 runs DOS in a mode that can't start Linux. */
extern u16 machine_status(void);
#pragma aux machine_status = ".286p" "smsw ax" value [ax];

extern void start_kernel(u16 segment, u16 entry, u16 stack);
#pragma aux start_kernel = \
    ".386" \
    "cli" \
    "mov ds, ax" \
    "mov es, ax" \
    "mov fs, ax" \
    "mov gs, ax" \
    "mov ss, ax" \
    "mov sp, cx" \
    "push dx" \
    "xor bx, bx" \
    "push bx" \
    "retf" \
    parm [ax] [dx] [cx] aborts;

static u32 address(const void __far *p) { return ((u32)FP_SEG(p) << 4) + FP_OFF(p); }

/* move lets the BIOS copy, as DOS can't reach memory above 1 MB. */
static int move(u32 to, u32 from, unsigned bytes) {
    static u8 table[48];
    union REGPACK r;
    u8 __far *t = table;
    memset(table, 0, sizeof table);
    table[16] = table[24] = 0xFF;
    table[17] = table[25] = 0xFF;
    memcpy(table + 18, &from, 3); table[21] = 0x93; table[23] = (u8)(from >> 24);
    memcpy(table + 26, &to, 3);   table[29] = 0x93; table[31] = (u8)(to >> 24);
    memset(&r, 0, sizeof r);
    r.h.ah = 0x87;
    r.w.cx = (bytes + 1) / 2;
    r.w.es = FP_SEG(t);
    r.w.si = FP_OFF(t);
    intr(0x15, &r);
    return r.h.ah == 0 && !(r.w.flags & INTR_CF);
}

/* The end of the memory that is in one piece from 16 MB up. */
static u32 memory_end(void) {
    union REGPACK r;
    memset(&r, 0, sizeof r);
    r.w.ax = 0xE801;
    intr(0x15, &r);
    if (r.w.flags & INTR_CF) return 0;
    return KERNEL_AT + ((u32)(r.w.dx ? r.w.dx : r.w.bx) << 16);
}

/* Some old BIOSes only count to 16 MB and start again at 0, where DOS is. Then
 * the BIOS itself seems to be at 16 MB + 960 KB too. */
static int counts_far(void) {
    if (!move(address(piece), KERNEL_AT + 0xF0000UL, 4096)) return 0;
    return _fmemcmp(piece, MK_FP(0xF000, 0), 4096) != 0;
}

static int open_file(const char *name) {
    int file;
    if (_dos_open(name, O_RDONLY, &file)) {
        printf("\n%s is missing.", name);
        fail("Go to the folder YOURBOOK first, and check that everything was copied.");
    }
    return file;
}

/* load puts the rest of a file in high memory and reads it back to be sure. */
static void load(int file, const char *name, u32 to, u32 size) {
    u32 done;
    unsigned got, want;
    for (done = 0; done < size; done += got) {
        want = size - done > PIECE ? PIECE : (unsigned)(size - done);
        if (_dos_read(file, piece, want, &got) || got != want) fail("The disk can't be read.");
        if (!move(to + done, address(piece), got) || !move(address(back), to + done, got) || memcmp(piece, back, got))
            fail("The memory of this computer can't be used for this.");
        if ((done & 0x7FFFFUL) == 0) { printf("\rLoading %s %3lu%%", name, done / (size / 100 + 1)); fflush(stdout); }
    }
    _dos_close(file);
    printf("\rLoading %s 100%%\n", name);
}

/* One option on each line. The first line is the kernel. */
static void read_options(const char *name) {
    char line[128];
    FILE *f = fopen(name, "r");
    if (!f) fail("START.TXT is missing. Go to the folder YOURBOOK first.");
    while (fgets(line, sizeof line, f)) {
        line[strcspn(line, "\r\n")] = 0;
        if (!line[0]) continue;
        if (!kernel[0]) strncpy(kernel, line, sizeof kernel - 1);
        else if (!strncmp(line, "initrd=", 7)) strncpy(initrd, line + 7, sizeof initrd - 1);
        else if (strlen(options) + strlen(line) + 2 < sizeof options) {
            if (options[0]) strcat(options, " ");
            strcat(options, line);
        }
    }
    fclose(f);
}

int main(int argc, char **argv) {
    int file;
    unsigned segment, got, first, n;
    u32 size, rest, end, need, at;
    u8 __far *head;

    read_options(argc > 1 ? argv[1] : "START.TXT");
    if (machine_status() & 1) fail("A memory manager such as EMM386 is in the way.");
    end = memory_end();
    if (end <= KERNEL_AT || !counts_far()) fail("This computer has too little memory, or its BIOS is too old.");

    /* The first part stays below 640 KB, with room for its stack and the options. */
    if (_dos_allocmem(0x1000, &segment)) fail("DOS has too little memory free.");
    head = MK_FP(segment, 0);
    file = open_file(kernel);
    size = filelength(file);
    if (_dos_read(file, piece, 1024, &got) || got != 1024 || memcmp(piece + 0x202, "HdrS", 4) || *(u16 *)(piece + 0x206) < 0x20A || !(piece[0x211] & 1) || !piece[0x234])
        fail("This kernel can't be started from DOS.");
    first = ((piece[0x1F1] ? piece[0x1F1] : 4) + 1) * 512;
    if (first > 0x9000) fail("This kernel can't be started from DOS.");
    _fmemcpy(head, piece, 1024);
    for (n = 1024; n < first; n += got)
        if (_dos_read(file, head + n, first - n, &got) || !got) fail("The disk can't be read.");
    rest = size - first;
    need = *(u32 __far *)(head + 0x260); /* room to unpack itself */
    if (need < rest) need = rest;
    load(file, kernel, KERNEL_AT, rest);

    if (initrd[0]) {
        file = open_file(initrd);
        size = filelength(file);
        at = *(u32 __far *)(head + 0x22C); /* the highest place it may be at */
        if (end - 1 > at) end = at + 1;
        at = (end - size) & ~0xFFFUL;
        if (end < size || at < KERNEL_AT + need) fail("This computer has too little memory.");
        load(file, initrd, at, size);
        *(u32 __far *)(head + 0x218) = at;
        *(u32 __far *)(head + 0x21C) = size;
    }
    _fstrcpy((char __far *)(head + LINE_AT), options);
    head[0x210] = 0xFF;                                /* a loader without a number */
    head[0x211] |= 0x80;                               /* there is a heap */
    *(u16 __far *)(head + 0x1FA) = 0xFFFF;             /* the screen stays as it is */
    *(u16 __far *)(head + 0x224) = LINE_AT - 0x200;    /* where the heap ends */
    *(u32 __far *)(head + 0x214) = KERNEL_AT;
    *(u32 __far *)(head + 0x228) = address(head + LINE_AT);

    bdos(0x0D, 0, 0); /* a disk cache writes what it still has */
    printf("Starting...\n");
    fflush(stdout);
    start_kernel(segment, segment + 0x20, LINE_AT);
    return 0;
}
