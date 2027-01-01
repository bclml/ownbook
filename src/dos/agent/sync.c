/* OBSYNC: backs up a DOS computer to a YourBook box on the same home network.
 *
 * DOS machines are too small for locked connections, so this program talks
 * plainly, and only to the box named in YOURBOOK.CFG. The box stores and locks
 * the files. What the program can do is small on purpose: add files to the
 * backup, and fetch the files that someone chose for this computer.
 *
 * It needs a packet driver for the network card (they come with the card, or
 * from the Crynwr collection), and nothing else: no TCP/IP, no memory manager.
 * It runs on an 8086 with 256 KB. Package src/dos is the other side, and has
 * the description of the packets.
 *
 * Build with Open Watcom:
 *   wasm -fo=pkt.obj pkt.asm
 *   wcl -ms -0 -os -bt=dos -fe=OBSYNC.EXE sync.c pkt.obj
 */
#include <conio.h>
#include <dos.h>
#include <direct.h>
#include <fcntl.h>
#include <i86.h>
#include <io.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

typedef unsigned char u8;
typedef unsigned short u16;
typedef unsigned long u32;

#define BLOCK 1024
#define HEAD 12 /* "OB", version, what, code */
#define DEEPEST 30

extern void __far receiver(void);
extern u8 rxbuf[4][1520];
extern u16 rxlen[4];
extern volatile u8 rxfull[4];

static u8 tx[1514], out[HEAD + BLOCK + 16], in[1500];
static u8 mac[6], boxmac[6], everyone[6] = {255, 255, 255, 255, 255, 255}, zero[6];
static u8 myip[4], boxip[4], anyip[4], allip[4] = {255, 255, 255, 255};
static u16 boxport, myport = 4752;
static char code[9], roots[10][68], inbox[68];
static int nroots, driver, handle = -1, readnext, have_boxmac;
static volatile int stopped;
static u32 crctab[256], sent, same, failed;
static u16 seq;

/* DHCP */
static u8 offered[4], dhcpserver[4];
static int dhcpstate; /* 1 waits for an offer, 2 for the answer, 3 done */
static const u8 xid[4] = {'O', 'B', 'K', '1'};

static u32 ticks(void) { return *(u32 volatile __far *)MK_FP(0x40, 0x6C); }

static void leave(int status) {
    union REGPACK r;
    if (handle >= 0) { /* or the driver would call a program that is gone */
        memset(&r, 0, sizeof r);
        r.h.ah = 3;
        r.w.bx = handle;
        intr(driver, &r);
        handle = -1;
    }
    exit(status);
}

static void fail(const char *why) {
    printf("\n%s\n", why);
    leave(1);
}

static void on_break(int sig) {
    signal(sig, on_break);
    stopped = 1;
}

/* An empty floppy drive is a failed file, not a question on the screen. */
static int __far on_error(unsigned deverr, unsigned errcode, unsigned __far *dev) {
    deverr = deverr; errcode = errcode; dev = dev;
    return _HARDERR_FAIL;
}

static void find_driver(void) {
    union REGPACK r;
    struct SREGS s;
    int n;
    for (n = 0x60; n <= 0x80; n++) {
        char __far *v = *(char __far * __far *)MK_FP(0, n * 4);
        if (v && _fmemcmp(v + 3, "PKT DRVR", 8) == 0) break;
    }
    if (n > 0x80) fail("No packet driver. Start the one for your network card first.");
    driver = n;
    segread(&s);
    memset(&r, 0, sizeof r);
    r.h.ah = 2;              /* all packets */
    r.h.al = 1;              /* of an ethernet card */
    r.w.bx = 0xFFFF;
    r.w.ds = s.ds;
    r.w.es = FP_SEG(receiver);
    r.w.di = FP_OFF(receiver);
    intr(driver, &r);
    if (r.w.flags & INTR_CF) fail("The packet driver is already used by another program.");
    handle = r.w.ax;
    memset(&r, 0, sizeof r);
    r.h.ah = 6;
    r.w.bx = handle;
    r.w.cx = 6;
    r.w.ds = s.ds;
    r.w.es = s.ds;
    r.w.di = FP_OFF(mac);
    intr(driver, &r);
    if (r.w.flags & INTR_CF) fail("The network card doesn't say its address.");
}

static void send_frame(u16 len) {
    union REGPACK r;
    struct SREGS s;
    if (len < 60) { memset(tx + len, 0, 60 - len); len = 60; }
    segread(&s);
    memset(&r, 0, sizeof r);
    r.h.ah = 4;
    r.w.cx = len;
    r.w.ds = s.ds;
    r.w.es = s.ds;
    r.w.si = FP_OFF(tx);
    intr(driver, &r); /* a lost packet is sent again later anyway */
}

static void put16(u8 *p, u16 v) { p[0] = v >> 8; p[1] = (u8)v; }        /* network order */
static u16 get16(const u8 *p) { return ((u16)p[0] << 8) | p[1]; }
static void low32(u8 *p, u32 v) { memcpy(p, &v, 4); }                   /* our own order */

static void send_arp(const u8 *to, int answer, const u8 *ip) {
    memcpy(tx, answer ? to : everyone, 6);
    memcpy(tx + 6, mac, 6);
    put16(tx + 12, 0x0806);
    put16(tx + 14, 1); put16(tx + 16, 0x0800);
    tx[18] = 6; tx[19] = 4;
    put16(tx + 20, answer ? 2 : 1);
    memcpy(tx + 22, mac, 6); memcpy(tx + 28, myip, 4);
    memcpy(tx + 32, answer ? to : zero, 6); memcpy(tx + 38, ip, 4);
    send_frame(42);
}

static void send_udp(const u8 *tomac, const u8 *fromip, const u8 *toip, u16 from, u16 to, const u8 *data, u16 len) {
    static u16 id;
    u32 sum = 0;
    int i;
    memcpy(tx, tomac, 6); memcpy(tx + 6, mac, 6); put16(tx + 12, 0x0800);
    memset(tx + 14, 0, 28);
    tx[14] = 0x45;
    put16(tx + 16, 28 + len);
    put16(tx + 18, id++);
    tx[22] = 64; tx[23] = 17;
    memcpy(tx + 26, fromip, 4); memcpy(tx + 30, toip, 4);
    for (i = 14; i < 34; i += 2) sum += get16(tx + i);
    while (sum >> 16) sum = (sum & 0xFFFF) + (sum >> 16);
    put16(tx + 24, ~(u16)sum);
    put16(tx + 34, from); put16(tx + 36, to); put16(tx + 38, 8 + len); /* no checksum: files have their own */
    memcpy(tx + 42, data, len);
    send_frame(42 + len);
}

static void read_dhcp(const u8 *p, int len) {
    int kind = 0, i = 240;
    if (len < 244 || p[0] != 2 || memcmp(p + 4, xid, 4) || memcmp(p + 28, mac, 6)) return;
    while (i + 1 < len && p[i] != 255) {
        if (p[i] == 0) { i++; continue; }
        if (i + 2 + p[i + 1] > len) return;
        if (p[i] == 53) kind = p[i + 2];
        if (p[i] == 54 && p[i + 1] == 4) memcpy(dhcpserver, p + i + 2, 4);
        i += 2 + p[i + 1];
    }
    if (dhcpstate == 1 && kind == 2) { memcpy(offered, p + 16, 4); dhcpstate = 2; }
    else if (dhcpstate == 2 && kind == 5) { memcpy(myip, p + 16, 4); dhcpstate = 3; }
    else if (dhcpstate == 2 && kind == 6) dhcpstate = 1;
}

/* poll handles one packet. It gives the size of an answer from the box. */
static int poll(void) {
    u8 *p = rxbuf[readnext];
    int len, head, got = 0;
    u16 type;
    if (!rxfull[readnext]) return 0;
    len = rxlen[readnext];
    type = get16(p + 12);
    if (type == 0x0806 && len >= 42) {
        if (memcmp(p + 28, boxip, 4) == 0) { memcpy(boxmac, p + 22, 6); have_boxmac = 1; }
        if (get16(p + 20) == 1 && memcmp(p + 38, myip, 4) == 0 && memcmp(myip, anyip, 4)) {
            u8 who[6], ip[4];
            memcpy(who, p + 22, 6); memcpy(ip, p + 28, 4);
            send_arp(who, 1, ip);
        }
    } else if (type == 0x0800 && len >= 42 && p[23] == 17 && (get16(p + 20) & 0x3FFF) == 0) {
        u8 *udp;
        int size;
        head = (p[14] & 15) * 4;
        udp = p + 14 + head;
        if (head >= 20 && 14 + head + 8 <= len) {
            size = get16(udp + 4) - 8;
            if (size > 0 && size <= (int)sizeof in && udp + 8 + size <= p + len) {
                if (get16(udp + 2) == 68 && dhcpstate) read_dhcp(udp + 8, size);
                else if (get16(udp + 2) == myport && memcmp(p + 26, boxip, 4) == 0) {
                    memcpy(in, udp + 8, size);
                    got = size;
                }
            }
        }
    }
    rxfull[readnext] = 0;
    readnext = (readnext + 1) & 3;
    return got;
}

static void wait_ticks(int n) {
    u32 start = ticks();
    while (ticks() - start < (u32)n && ticks() >= start) poll();
}

static void send_dhcp(int kind) {
    static u8 p[300];
    int i = 240;
    memset(p, 0, sizeof p);
    p[0] = 1; p[1] = 1; p[2] = 6;
    memcpy(p + 4, xid, 4);
    p[10] = 0x80; /* answer to everyone: we have no address yet */
    memcpy(p + 28, mac, 6);
    p[236] = 99; p[237] = 130; p[238] = 83; p[239] = 99;
    p[i++] = 53; p[i++] = 1; p[i++] = kind;
    if (kind == 3) {
        p[i++] = 50; p[i++] = 4; memcpy(p + i, offered, 4); i += 4;
        p[i++] = 54; p[i++] = 4; memcpy(p + i, dhcpserver, 4); i += 4;
    }
    p[i] = 255;
    send_udp(everyone, anyip, allip, 68, 67, p, sizeof p);
}

static void get_address(void) {
    int tries;
    printf("Asking the router for an address");
    dhcpstate = 1;
    for (tries = 0; tries < 12 && dhcpstate != 3 && !stopped; tries++) {
        send_dhcp(dhcpstate == 1 ? 1 : 3);
        printf(".");
        wait_ticks(dhcpstate == 1 ? 36 : 18);
    }
    if (dhcpstate != 3) fail("The router gave no address. Put IP=your.own.address in YOURBOOK.CFG.");
    dhcpstate = 0;
    printf(" %d.%d.%d.%d\n", myip[0], myip[1], myip[2], myip[3]);
}

static void find_box(void) {
    int tries;
    for (tries = 0; tries < 10 && !have_boxmac && !stopped; tries++) {
        send_arp(0, 0, boxip);
        wait_ticks(9);
    }
    if (!have_boxmac) fail("Your YourBook box was not found on this network. Is it on?");
}

/* ask sends what is in out, until the box gives the answer "want" that also
 * repeats the first "echo" bytes of what was sent. */
static int ask(char what, char want, int len, int echo) {
    int tries, n;
    u32 start;
    memcpy(out, "OB\1", 3);
    out[3] = what;
    memcpy(out + 4, code, 8);
    for (tries = 0; tries < 14 && !stopped; tries++) {
        send_udp(boxmac, myip, boxip, myport, boxport, out, HEAD + len);
        start = ticks();
        while (ticks() - start < (u32)(tries < 3 ? 6 : 27) && ticks() >= start) {
            n = poll();
            if (n >= 4 + echo && memcmp(in, "OB\1", 3) == 0 && in[3] == (u8)want && memcmp(in + 4, out + HEAD, echo) == 0) return n - 4;
        }
    }
    if (stopped) { printf("\nStopped. The next run goes on from here.\n"); leave(1); }
    fail("Your box doesn't answer. Check the code in YOURBOOK.CFG, and that the box is on.");
    return -1;
}

static void make_crc(void) {
    u32 c;
    int i, k;
    for (i = 0; i < 256; i++) {
        for (c = i, k = 0; k < 8; k++) c = c & 1 ? 0xEDB88320UL ^ (c >> 1) : c >> 1;
        crctab[i] = c;
    }
}

static u32 crc(u32 c, const u8 *p, int n) {
    while (n--) c = crctab[(u8)(c ^ *p++)] ^ (c >> 8);
    return c;
}

static void send_file(const char *path, const struct find_t *f) {
    u8 *p = out + HEAD;
    int file, tries;
    unsigned n;
    u32 at, sum;
    for (tries = 0; tries < 3; tries++) {
        seq++;
        memcpy(p, &seq, 2);
        low32(p + 2, f->size);
        memcpy(p + 6, &f->wr_time, 2);
        memcpy(p + 8, &f->wr_date, 2);
        p[10] = strlen(path);
        memcpy(p + 11, path, p[10]);
        ask('F', 'f', 11 + p[10], 2);
        if (in[6] == 'S') { same++; return; }
        if (in[6] != 'G') break;
        if (_dos_open(path, O_RDONLY | 0x40, &file)) break; /* others may use it meanwhile */
        sum = 0xFFFFFFFFUL;
        for (at = 0;; at += n) {
            if (_dos_read(file, out + HEAD + 6, BLOCK, &n)) { n = 0; sum = 0; break; }
            if (!n) break;
            memcpy(p, &seq, 2);
            low32(p + 2, at);
            sum = crc(sum, out + HEAD + 6, n);
            ask('D', 'd', 6 + n, 6);
            if ((at & 0x3FFFUL) == 0) printf("\r%-60.60s %3lu%%", path, f->size ? at * 1UL / (f->size / 100 + 1) : 100UL);
        }
        _dos_close(file);
        memcpy(p, &seq, 2);
        low32(p + 2, ~sum);
        low32(p + 6, at);
        ask('E', 'e', 10, 2);
        if (in[6] == 'K') { sent++; printf("\r%-60.60s done\n", path); return; }
    }
    failed++;
    printf("\r%-60.60s NOT COPIED\n", path);
}

static int skipped(const char *name) {
    static const char *never[] = {"386SPART.PAR", "WIN386.SWP", "PAGEFILE.SYS", "YOURBOOK", "OWNBOOK", 0};
    int i;
    for (i = 0; never[i]; i++) if (stricmp(name, never[i]) == 0) return 1;
    return 0;
}

static char path[100];

static void walk(int depth) {
    struct find_t f;
    int end = strlen(path);
    if (depth > DEEPEST || end > 80) return;
    if (path[end - 1] != '\\') { path[end++] = '\\'; path[end] = 0; }
    strcpy(path + end, "*.*");
    if (_dos_findfirst(path, _A_RDONLY | _A_HIDDEN | _A_SYSTEM | _A_SUBDIR, &f) == 0) do {
        if (stopped) break;
        if (f.name[0] == '.' || skipped(f.name) || (f.attrib & _A_VOLID)) continue;
        strcpy(path + end, f.name);
        if (f.attrib & _A_SUBDIR) walk(depth + 1);
        else send_file(path, &f);
    } while (_dos_findnext(&f) == 0);
    path[end] = 0;
}

/* fetch gets the files that someone chose for this computer. */
static void fetch(void) {
    static char to[90], half[90];
    u8 *p = out + HEAD;
    u32 size, at, sum, free;
    int file, n, tries = 0, got = 0;
    unsigned wrote;
    struct diskfree_t d;
    while (!stopped && tries < 5) {
        ask('L', 'l', 0, 0);
        if (in[4] != 'Y') break;
        memcpy(&size, in + 5, 4);
        in[9 + 12] = 0; /* the name, 12 letters at most */
        if (strpbrk((char *)in + 9, "\\/:*?")) fail("The box sent a strange name.");
        mkdir(inbox);
        sprintf(to, "%s\\%s", inbox, (char *)in + 9);
        sprintf(half, "%s\\YOURBOOK.TMP", inbox);
        if (access(to, 0) == 0) { printf("%s is there already. Move it away to get the new one.\n", to); break; }
        if (_dos_getdiskfree(inbox[1] == ':' ? (inbox[0] & 31) : 0, &d) == 0) {
            free = (u32)d.avail_clusters * d.sectors_per_cluster * (d.bytes_per_sector / 512) / 2; /* KB */
            if (free < size / 1024 + 16) { printf("No room for %s.\n", to); break; }
        }
        if (_dos_creat(half, _A_NORMAL, &file)) { printf("Can't write in %s.\n", inbox); break; }
        sum = 0xFFFFFFFFUL;
        for (at = 0; at < size; at += n) {
            low32(p, at);
            n = ask('G', 'g', 4, 4) - 4;
            if (n <= 0 || _dos_write(file, in + 8, n, &wrote) || wrote != (unsigned)n) break;
            sum = crc(sum, in + 8, n);
        }
        _dos_close(file);
        low32(p, at == size ? ~sum : 0);
        low32(p + 4, at);
        ask('X', 'x', 8, 0);
        if (in[4] == 'K' && rename(half, to) == 0) { printf("Got %s\n", to); got++; }
        else { remove(half); tries++; }
    }
    if (got) printf("%d files are in %s.\n", got, inbox);
}

static int read_ip(const char *s, u8 *ip) {
    int a, b, c, d;
    if (sscanf(s, "%d.%d.%d.%d", &a, &b, &c, &d) != 4 || (a | b | c | d) & ~255) return 0;
    ip[0] = a; ip[1] = b; ip[2] = c; ip[3] = d;
    return 1;
}

static void read_config(const char *file) {
    char line[120], *v;
    FILE *f = fopen(file, "r");
    if (!f) fail("YOURBOOK.CFG is missing. Your YourBook makes it for you.");
    while (fgets(line, sizeof line, f)) {
        line[strcspn(line, "\r\n")] = 0;
        v = strchr(line, '=');
        if (!v || line[0] == ';') continue;
        *v++ = 0;
        if (!stricmp(line, "BOX") && !read_ip(v, boxip)) fail("BOX in YOURBOOK.CFG is not an address.");
        if (!stricmp(line, "PORT")) boxport = atoi(v);
        if (!stricmp(line, "CODE")) { strncpy(code, v, 8); }
        if (!stricmp(line, "IP") && stricmp(v, "DHCP") && !read_ip(v, myip)) fail("IP in YOURBOOK.CFG is not an address.");
        if (!stricmp(line, "INBOX")) strncpy(inbox, v, sizeof inbox - 1);
        if (!stricmp(line, "BACKUP") && nroots < 10) strncpy(roots[nroots++], v, sizeof roots[0] - 1);
    }
    fclose(f);
    if (strlen(code) != 8 || !boxport || !memcmp(boxip, anyip, 4)) fail("YOURBOOK.CFG is not complete.");
}

int main(int argc, char **argv) {
    int i, n;
    printf("YourBook for DOS. Press Ctrl+C to stop.\n");
    read_config(argc > 1 ? argv[1] : "YOURBOOK.CFG");
    make_crc();
    _harderr(on_error);
    signal(SIGINT, on_break);
    signal(SIGBREAK, on_break);
    find_driver();
    if (!memcmp(myip, anyip, 4)) get_address();
    find_box();
    n = ask('H', 'h', 0, 0);
    printf("Connected to the box of %.*s.\n", n > 60 ? 60 : n, (char *)in + 4);
    seq = (u16)ticks();
    for (i = 0; i < nroots && !stopped; i++) {
        strcpy(path, roots[i]);
        walk(0);
    }
    ask('B', 'b', 0, 0);
    printf("%lu files copied, %lu were there already, %lu not copied.\n", sent, same, failed);
    if (inbox[0]) fetch();
    leave(failed ? 2 : 0);
    return 0;
}
