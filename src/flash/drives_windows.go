package flash

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func powershell(ctx context.Context, script string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", "$ErrorActionPreference='Stop'; [Console]::OutputEncoding=[Text.Encoding]::UTF8; "+script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	return cmd.Output()
}

func drives(ctx context.Context) ([]Drive, error) {
	out, err := powershell(ctx, `ConvertTo-Json -Compress @(Get-Disk | Where-Object { ($_.BusType -eq 'USB' -or $_.BusType -eq 'SD' -or $_.BusType -eq 'MMC') -and -not $_.IsSystem -and -not $_.IsBoot } | ForEach-Object { @{number=[int]$_.Number; name=[string]$_.FriendlyName; serial=[string]$_.SerialNumber; size=[int64]$_.Size} })`)
	if err != nil {
		return nil, errors.New("Windows did not answer")
	}
	var list []struct {
		Number       int
		Name, Serial string
		Size         int64
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, err
	}
	all := []Drive{}
	for _, d := range list {
		all = append(all, Drive{ID: fmt.Sprintf(`\\.\PhysicalDrive%d`, d.Number), Name: strings.TrimSpace(d.Name), Serial: strings.TrimSpace(d.Serial), Size: d.Size})
	}
	return all, nil
}

func number(d Drive) string { return strings.TrimPrefix(d.ID, `\\.\PhysicalDrive`) }

// erase removes the parts of the drive, so that Windows lets go of them.
func erase(ctx context.Context, d Drive) (*os.File, error) {
	// A drive without any parts can't be cleared, and doesn't need it.
	if _, err := powershell(ctx, `if ((Get-Disk -Number `+number(d)+`).PartitionStyle -ne 'RAW') { Clear-Disk -Number `+number(d)+` -RemoveData -RemoveOEM -Confirm:$false }`); err != nil {
		return nil, errors.New("the drive could not be erased; close what is using it")
	}
	var f *os.File
	var err error
	for range 10 { // Windows takes a moment to let go
		if f, err = os.OpenFile(d.ID, os.O_RDWR, 0); err == nil {
			return f, nil
		}
		time.Sleep(time.Second)
	}
	return nil, fmt.Errorf("the drive could not be opened: %w", err)
}

func finish(ctx context.Context, d Drive) error {
	_, _ = powershell(ctx, `Update-Disk -Number `+number(d)) // only refreshes what Explorer shows
	return nil
}

// asAdministrator starts a program after Windows asked the person, and waits.
func asAdministrator(_ context.Context, program string, args ...string) error {
	type info struct {
		size, mask                  uint32
		window                      windows.HWND
		verb, file, parameters, dir *uint16
		show                        int32
		instance                    windows.Handle
		list                        uintptr
		class                       *uint16
		key                         windows.Handle
		hot                         uint32
		monitor                     windows.Handle
		process                     windows.Handle
	}
	quoted := []string{}
	for _, a := range args {
		quoted = append(quoted, syscall.EscapeArg(a))
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, err := windows.UTF16PtrFromString(program)
	if err != nil {
		return err
	}
	parameters, err := windows.UTF16PtrFromString(strings.Join(quoted, " "))
	if err != nil {
		return err
	}
	const keepProcess = 0x40
	i := info{mask: keepProcess, verb: verb, file: file, parameters: parameters, show: windows.SW_HIDE}
	i.size = uint32(unsafe.Sizeof(i))
	ok, _, err := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW").Call(uintptr(unsafe.Pointer(&i)))
	if ok == 0 || i.process == 0 {
		return err
	}
	defer windows.CloseHandle(i.process)
	_, err = windows.WaitForSingleObject(i.process, windows.INFINITE)
	return err
}
