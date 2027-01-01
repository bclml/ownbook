package hardware

import (
	"context"
	"encoding/json"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// Windows already judges its drives. Asking for more needs an administrator.
const askWindows = `[Console]::OutputEncoding=[Text.Encoding]::UTF8; ConvertTo-Json -Compress @(Get-PhysicalDisk | ForEach-Object { @{name=[string]$_.FriendlyName; serial=[string]$_.SerialNumber; size=[int64]$_.Size; state=[string]$_.HealthStatus} })`

func systemDisks(ctx context.Context) []Disk {
	cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", askWindows)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	out, err := cmd.Output()
	var list []struct {
		Name, Serial, State string
		Size                int64
	}
	if err != nil || json.Unmarshal(out, &list) != nil {
		return []Disk{}
	}
	all := []Disk{}
	for _, d := range list {
		n := Disk{Name: named(d.Name), Serial: named(d.Serial), Size: d.Size, Health: Unknown}
		switch d.State {
		case "Healthy":
			n.Health = Good
		case "Warning":
			n.Health, n.Why = Worn, "Windows gives a warning about it"
		case "Unhealthy":
			n.Health, n.Why = Failing, "Windows says it is failing"
		}
		all = append(all, n)
	}
	return all
}
