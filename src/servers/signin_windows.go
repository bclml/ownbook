package servers

import (
	"errors"
	"fmt"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	addConnection = windows.NewLazySystemDLL("mpr.dll").NewProc("WNetAddConnection2W")
	shareEnum     = windows.NewLazySystemDLL("netapi32.dll").NewProc("NetShareEnum")
)

// netResource is NETRESOURCEW.
type netResource struct {
	scope, kind, displayType, usage uint32
	localName, remoteName           *uint16
	comment, provider               *uint16
}

// Connect signs this computer in to a server, until it restarts. Windows keeps
// nothing: the password stays in the person's own locked section.
func (s SignIn) Connect() error {
	if err := s.Check(); err != nil {
		return err
	}
	remote, err := windows.UTF16PtrFromString(`\\` + s.Server + `\IPC$`)
	if err != nil {
		return err
	}
	user, err := windows.UTF16PtrFromString(s.User)
	if err != nil {
		return err
	}
	password, err := windows.UTF16PtrFromString(s.Password)
	if err != nil {
		return err
	}
	const temporary = 4
	r, _, _ := syscall.SyscallN(addConnection.Addr(), uintptr(unsafe.Pointer(&netResource{remoteName: remote})), uintptr(unsafe.Pointer(password)), uintptr(unsafe.Pointer(user)), temporary)
	switch code := syscall.Errno(r); code {
	case 0:
		return nil
	case windows.ERROR_SESSION_CREDENTIAL_CONFLICT:
		return errors.New("this computer is already signed in to that server with another name")
	case windows.ERROR_LOGON_FAILURE, windows.ERROR_ACCESS_DENIED, windows.ERROR_INVALID_PASSWORD:
		return errors.New("the server didn't accept that name and password")
	default:
		return fmt.Errorf("the server can't be reached: %w", code)
	}
}

// shareInfo is SHARE_INFO_1.
type shareInfo struct {
	name   *uint16
	kind   uint32
	remark *uint16
}

// Shares lists the folders a server shares, as full paths.
func Shares(server string) ([]string, error) {
	if err := (SignIn{Server: server}).Check(); err != nil {
		return nil, err
	}
	name, err := windows.UTF16PtrFromString(`\\` + server)
	if err != nil {
		return nil, err
	}
	var data *byte
	var read, total, resume uint32
	const all = 0xFFFFFFFF
	r, _, _ := syscall.SyscallN(shareEnum.Addr(), uintptr(unsafe.Pointer(name)), 1, uintptr(unsafe.Pointer(&data)), all,
		uintptr(unsafe.Pointer(&read)), uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&resume)))
	if data != nil {
		defer windows.NetApiBufferFree(data)
	}
	if r != 0 {
		if syscall.Errno(r) == windows.ERROR_ACCESS_DENIED || syscall.Errno(r) == windows.ERROR_LOGON_FAILURE {
			return nil, ErrPassword
		}
		return nil, fmt.Errorf("the server can't be reached: %w", syscall.Errno(r))
	}
	out := []string{}
	if read > 0 {
		for _, s := range unsafe.Slice((*shareInfo)(unsafe.Pointer(data)), read) {
			// Only folders, and none that the server hides.
			if share := windows.UTF16PtrToString(s.name); s.kind == 0 && !strings.HasSuffix(share, "$") {
				out = append(out, `\\`+server+`\`+share)
			}
		}
	}
	return out, nil
}
