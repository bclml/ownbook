package startup

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// What Windows wants to know about a program that is a browser too. All of it
// is for this person only, so it needs no administrator.
const (
	clientKey    = `Software\Clients\StartMenuInternet\` + name
	pageKey      = `Software\Classes\YourBookPage`
	programsKey  = `Software\RegisteredApplications`
	uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\` + name
)

// CanInstall reports whether YourBook can become a program of this computer.
func CanInstall() bool { return true }

// State is how the program that runs compares to the installed one.
func State() (installed, same bool) {
	to, err := programPath()
	if err != nil {
		return false, false
	}
	from, err := os.Executable()
	if err != nil {
		return false, false
	}
	if _, err := os.Stat(to); err != nil {
		return false, false
	}
	return true, sameContent(from, to)
}

// InstallProgram installs YourBook with its icons in the Start menu and on the
// desktop, and tells Windows that it can open web pages. It returns its path.
func InstallProgram() (string, error) {
	path, err := Install()
	if err != nil {
		return "", err
	}
	open := `"` + path + `" open "%1"`
	for _, v := range []struct{ key, name, value string }{
		{pageKey, "", "YourBook web page"},
		{pageKey, "URL Protocol", ""},
		{pageKey + `\DefaultIcon`, "", path + ",0"},
		{pageKey + `\shell\open\command`, "", open},
		{clientKey, "", name},
		{clientKey + `\DefaultIcon`, "", path + ",0"},
		{clientKey + `\shell\open\command`, "", `"` + path + `"`},
		{clientKey + `\Capabilities`, "ApplicationName", name},
		{clientKey + `\Capabilities`, "ApplicationDescription", "Your own backup, your own place to share, and a web browser."},
		{clientKey + `\Capabilities`, "ApplicationIcon", path + ",0"},
		{clientKey + `\Capabilities\StartMenu`, "StartMenuInternet", name},
		{clientKey + `\Capabilities\URLAssociations`, "http", "YourBookPage"},
		{clientKey + `\Capabilities\URLAssociations`, "https", "YourBookPage"},
		{programsKey, name, clientKey + `\Capabilities`},
		{uninstallKey, "DisplayName", name},
		{uninstallKey, "DisplayIcon", path + ",0"},
		{uninstallKey, "Publisher", "The YourBook project"},
		{uninstallKey, "InstallLocation", filepath.Dir(path)},
		{uninstallKey, "UninstallString", `"` + path + `" uninstall`},
	} {
		if err := write(v.key, v.name, v.value); err != nil {
			return "", err
		}
	}
	links, err := shortcuts(name)
	if err != nil {
		return "", err
	}
	for _, link := range links {
		if err := shortcut(link, path); err != nil {
			return "", err
		}
	}
	old, err := shortcuts(formerName)
	if err = errors.Join(err, replaceFormer(path, old)); err != nil {
		return "", err
	}
	tellWindows()
	return path, nil
}

// Uninstall takes the program away. What people keep in YourBook stays.
func Uninstall() error {
	path, err := programPath()
	if err != nil {
		return err
	}
	errs := []error{unregister()}
	for _, key := range []string{uninstallKey, clientKey, pageKey, formerPageKey} {
		errs = append(errs, removeKey(key))
	}
	if k, err := registry.OpenKey(registry.CURRENT_USER, programsKey, registry.SET_VALUE); err == nil {
		if err := k.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
			errs = append(errs, err)
		}
		k.Close()
	}
	links, err := shortcuts(name)
	errs = append(errs, err)
	for _, link := range links {
		if err := os.Remove(link); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	tellWindows()
	return errors.Join(append(errs, removeLater(path))...)
}

// removeLater deletes an installed program. One that runs can't be deleted, not
// even by itself. So the command line does it, a little later. It only deletes
// the folder if nothing else is in it.
func removeLater(path string) error {
	cmd := exec.Command("cmd.exe")
	cmd.Dir = os.TempDir()
	cmd.Env = append(os.Environ(), "YOURBOOK_PROGRAM="+path, "YOURBOOK_FOLDER="+filepath.Dir(path))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW,
		CmdLine: `cmd.exe /d /v:on /c "ping -n 4 127.0.0.1 >nul & del /q "!YOURBOOK_PROGRAM!" "!YOURBOOK_PROGRAM!.old" & rd "!YOURBOOK_FOLDER!""`}
	return cmd.Start()
}

// ChooseBrowser opens the place where a person makes YourBook the browser of
// this computer. Windows lets no program do that by itself.
func ChooseBrowser() error {
	if installed, _ := State(); !installed {
		if _, err := InstallProgram(); err != nil {
			return err
		}
	}
	page, err := windows.UTF16PtrFromString("ms-settings:defaultapps?registeredAppUser=" + name)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, nil, page, nil, nil, windows.SW_SHOWNORMAL)
}

func write(key, name, value string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, key, registry.SET_VALUE)
	if err != nil {
		return err
	}
	return errors.Join(k.SetStringValue(name, value), k.Close())
}

func removeKey(key string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, key, registry.ENUMERATE_SUB_KEYS|registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	inside, err := k.ReadSubKeyNames(-1)
	k.Close()
	errs := []error{err}
	for _, name := range inside {
		errs = append(errs, removeKey(key+`\`+name))
	}
	return errors.Join(append(errs, registry.DeleteKey(registry.CURRENT_USER, key))...)
}

func shortcuts(name string) (links []string, err error) {
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_Programs, windows.FOLDERID_Desktop} {
		dir, err := windows.KnownFolderPath(id, 0)
		if err != nil {
			return nil, err
		}
		links = append(links, filepath.Join(dir, name+".lnk"))
	}
	return links, nil
}

var (
	ole            = windows.NewLazySystemDLL("ole32.dll")
	createInstance = ole.NewProc("CoCreateInstance")
	changeNotify   = windows.NewLazySystemDLL("shell32.dll").NewProc("SHChangeNotify")
)

// tellWindows lets it look again at who opens what.
func tellWindows() { changeNotify.Call(0x08000000, 0, 0, 0) }

// shortcut makes a .lnk file, for which Windows has an object (IShellLink).
func shortcut(file, program string) error {
	type object struct{ table *[32]uintptr }
	call := func(o *object, place int, args ...uintptr) error {
		if code, _, _ := syscall.SyscallN(o.table[place], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...); int32(code) < 0 {
			return errors.New("Windows made no icon for " + filepath.Dir(file))
		}
		return nil
	}
	class, _ := windows.GUIDFromString("{00021401-0000-0000-C000-000000000046}")
	linkID, _ := windows.GUIDFromString("{000214F9-0000-0000-C000-000000000046}")
	fileID, _ := windows.GUIDFromString("{0000010B-0000-0000-C000-000000000046}")
	to, err := windows.UTF16PtrFromString(file)
	from, err2 := windows.UTF16PtrFromString(program)
	if err = errors.Join(err, err2); err != nil {
		return err
	}
	done := make(chan error)
	go func() { // on a thread of its own, as COM belongs to one
		done <- func() error {
			runtime.LockOSThread()
			if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil {
				return err
			}
			defer windows.CoUninitialize()
			var link, saver *object
			if code, _, _ := createInstance.Call(uintptr(unsafe.Pointer(&class)), 0, 1, uintptr(unsafe.Pointer(&linkID)), uintptr(unsafe.Pointer(&link))); int32(code) < 0 {
				return errors.New("Windows can't make icons")
			}
			defer call(link, 2)
			if err := call(link, 20, uintptr(unsafe.Pointer(from))); err != nil {
				return err
			}
			if err := call(link, 0, uintptr(unsafe.Pointer(&fileID)), uintptr(unsafe.Pointer(&saver))); err != nil {
				return err
			}
			defer call(saver, 2)
			return call(saver, 6, uintptr(unsafe.Pointer(to)), 1)
		}()
	}()
	return <-done
}

// Installed reports whether this program is the installed one.
func Installed() bool {
	self, err := os.Executable()
	path, err2 := programPath()
	return err == nil && err2 == nil && strings.EqualFold(filepath.Clean(self), filepath.Clean(path))
}
