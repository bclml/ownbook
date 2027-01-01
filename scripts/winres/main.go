// Winres makes the files that give yourbook.exe its icon, its name and a few
// wishes to Windows. Go puts them in the program by their names. Run it again
// only when something in here or in src/icon changes:
//
//	go run ./scripts/winres
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"unicode/utf16"

	"github.com/bclml/yourbook/src/icon"
)

const manifest = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
<trustInfo xmlns="urn:schemas-microsoft-com:asm.v3"><security><requestedPrivileges><requestedExecutionLevel level="asInvoker" uiAccess="false"/></requestedPrivileges></security></trustInfo>
<compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1"><application><supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/></application></compatibility>
<application xmlns="urn:schemas-microsoft-com:asm.v3"><windowsSettings>
<dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2, PerMonitor</dpiAwareness>
<longPathAware xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">true</longPathAware>
<consoleAllocationPolicy xmlns="http://schemas.microsoft.com/SMI/2024/WindowsSettings">detached</consoleAllocationPolicy>
</windowsSettings></application>
</assembly>`

type resource struct {
	kind, id uint32
	data     []byte
}

var le = binary.LittleEndian

func main() {
	all := []resource{}
	group := le.AppendUint16(le.AppendUint16(le.AppendUint16(nil, 0), 1), 0)
	for i, size := range []int{16, 20, 24, 32, 48, 64, 256} {
		data := icon.PNG(size)
		all = append(all, resource{3, uint32(i + 1), data})
		group = append(group, byte(size), byte(size), 0, 0) // 256 is written as 0
		group = le.AppendUint16(le.AppendUint16(group, 1), 32)
		group = le.AppendUint16(le.AppendUint32(group, uint32(len(data))), uint16(i+1))
		le.PutUint16(group[4:], uint16(i+1))
	}
	all = append(all, resource{14, 1, group}, resource{16, 1, version()}, resource{24, 1, []byte(manifest)})
	for name, machine := range map[string][2]uint16{"amd64": {0x8664, 3}, "386": {0x14C, 7}, "arm64": {0xAA64, 2}} {
		if err := os.WriteFile("src/cmd/yourbook/icon_windows_"+name+".syso", object(all, machine[0], machine[1]), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}

// block is a piece of the version, which is a tree of them.
func block(key string, text bool, value []byte, children ...[]byte) []byte {
	length, kind := len(value), uint16(0)
	if text {
		length, kind = len(value)/2, 1
	}
	out := le.AppendUint16(le.AppendUint16(le.AppendUint16(nil, 0), uint16(length)), kind)
	out = append(pad(append(out, wide(key)...)), value...)
	for _, c := range children {
		out = append(pad(out), c...)
	}
	le.PutUint16(out, uint16(len(out)))
	return out
}

func pad(b []byte) []byte {
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

func wide(s string) (out []byte) {
	for _, c := range append(utf16.Encode([]rune(s)), 0) {
		out = le.AppendUint16(out, c)
	}
	return out
}

func version() []byte {
	var fixed []byte
	for _, v := range []uint32{0xFEEF04BD, 0x10000, 0, 0, 0, 0, 0x3F, 0, 0x40004, 1, 0, 0, 0} {
		fixed = le.AppendUint32(fixed, v)
	}
	line := func(key, value string) []byte { return block(key, true, wide(value)) }
	return block("VS_VERSION_INFO", false, fixed,
		block("StringFileInfo", true, nil, block("040904B0", true, nil, line("FileDescription", "YourBook"), line("ProductName", "YourBook"), line("LegalCopyright", "MIT License"))),
		block("VarFileInfo", true, nil, block("Translation", false, []byte{9, 4, 0xB0, 4})))
}

// object is a COFF file with one section, .rsrc: a tree of kinds, numbers and
// languages, and then the data. All numbers are sorted already.
func object(all []resource, machine, relocation uint16) []byte {
	kinds := [][]resource{}
	for _, r := range all {
		if n := len(kinds); n > 0 && kinds[n-1][0].kind == r.kind {
			kinds[n-1] = append(kinds[n-1], r)
		} else {
			kinds = append(kinds, []resource{r})
		}
	}
	const head, entry, leaf = 16, 8, 16
	second := head + entry*len(kinds)
	third := second + head*len(kinds) + entry*len(all)
	leaves := third + (head+entry)*len(all)
	data := leaves + leaf*len(all)

	directory := func(out []byte, n int) []byte { return le.AppendUint16(append(out, make([]byte, 14)...), uint16(n)) }
	var one, two, three, four, five, moves []byte
	one = directory(one, len(kinds))
	i := 0
	for _, kind := range kinds {
		one = le.AppendUint32(le.AppendUint32(one, kind[0].kind), uint32(second+len(two))|1<<31)
		two = directory(two, len(kind))
		for _, r := range kind {
			two = le.AppendUint32(le.AppendUint32(two, r.id), uint32(third+len(three))|1<<31)
			three = le.AppendUint32(le.AppendUint32(directory(three, 1), 0x409), uint32(leaves+leaf*i))
			moves = le.AppendUint16(le.AppendUint32(le.AppendUint32(moves, uint32(leaves+leaf*i)), 0), relocation)
			four = le.AppendUint32(le.AppendUint32(four, uint32(data+len(five))), uint32(len(r.data)))
			four = append(four, make([]byte, 8)...)
			five = append(five, r.data...)
			for len(five)%8 != 0 {
				five = append(five, 0)
			}
			i++
		}
	}
	section := bytes.Join([][]byte{one, two, three, four, five}, nil)
	const start = 20 + 40
	out := le.AppendUint16(le.AppendUint16(nil, machine), 1)
	out = le.AppendUint32(le.AppendUint32(out, 0), uint32(start+len(section)+len(moves)))
	out = le.AppendUint16(le.AppendUint16(le.AppendUint32(out, 1), 0), 0)
	out = append(out, ".rsrc\x00\x00\x00"...)
	for _, v := range []uint32{0, 0, uint32(len(section)), start, uint32(start + len(section)), 0} {
		out = le.AppendUint32(out, v)
	}
	out = le.AppendUint16(le.AppendUint16(out, uint16(len(all))), 0)
	out = le.AppendUint32(out, 0x40000040) // data that is only read
	out = append(append(out, section...), moves...)
	out = append(out, ".rsrc\x00\x00\x00"...) // the one symbol the moves are about
	out = le.AppendUint16(le.AppendUint16(le.AppendUint32(out, 0), 1), 0)
	return le.AppendUint32(append(out, 3, 0), 4) // static, and no names
}
