; The part of the DOS program that a packet driver calls for every packet.
; It runs inside an interrupt, so it only finds room and takes the packet.
; There is room for four; sync.c reads them in turn.
.8086
DGROUP group _BSS
_BSS segment word public 'BSS'
public _rxbuf, _rxlen, _rxfull
_rxbuf  db 4 * 1520 dup (?)
_rxlen  dw 4 dup (?)
_rxfull db 4 dup (?)
rxnext  dw ?
_BSS ends

_TEXT segment byte public 'CODE'
; Without ds and es here, the places would be counted from the start of _BSS,
; not of DGROUP as C does, and packets would end up where nobody looks.
assume cs:_TEXT, ds:DGROUP, es:DGROUP
public receiver_
receiver_ proc far
        or      ax, ax
        jnz     taken
        ; First call: CX is the size. Answer with a place in ES:DI, or 0:0.
        push    ax
        push    bx
        mov     ax, DGROUP
        mov     es, ax
        cmp     cx, 1514
        ja      none
        mov     bx, es:[rxnext]
        cmp     byte ptr es:_rxfull[bx], 0
        jne     none
        mov     di, offset DGROUP:_rxbuf
        or      bx, bx
        jz      found
further:add     di, 1520
        dec     bx
        jnz     further
found:  pop     bx
        pop     ax
        ret
none:   xor     di, di
        mov     es, di
        pop     bx
        pop     ax
        ret
        ; Second call: the packet is there.
taken:  push    ds
        push    ax
        push    bx
        mov     ax, DGROUP
        mov     ds, ax
        mov     bx, ds:[rxnext]
        shl     bx, 1
        mov     word ptr ds:_rxlen[bx], cx
        shr     bx, 1
        mov     byte ptr ds:_rxfull[bx], 1
        inc     bx
        and     bx, 3
        mov     ds:[rxnext], bx
        pop     bx
        pop     ax
        pop     ds
        ret
receiver_ endp
_TEXT ends
end
