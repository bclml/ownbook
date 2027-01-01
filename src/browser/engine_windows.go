package browser

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// enginePath finds the web engine that comes with Windows 11, and with Windows
// 10 since 2021. It is kept up to date by Windows.
func enginePath() string {
	const id = `Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`
	kind := map[string]string{"amd64": "x64", "386": "x86", "arm64": "arm64"}[runtime.GOARCH]
	for _, at := range []struct {
		root registry.Key
		path string
	}{{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\` + id}, {registry.LOCAL_MACHINE, `SOFTWARE\` + id}, {registry.CURRENT_USER, `Software\` + id}} {
		k, err := registry.OpenKey(at.root, at.path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		version, _, errVersion := k.GetStringValue("pv")
		folder, _, errFolder := k.GetStringValue("location")
		k.Close()
		if errVersion != nil || errFolder != nil || version == "" || !filepath.IsLocal(version) {
			continue
		}
		path := filepath.Join(folder, version, "EBWebView", kind, "EmbeddedBrowserWebView.dll")
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path
		}
	}
	return ""
}

// startEngine asks for the engine. Done runs later on this same thread.
func startEngine(dir string, done func(*object, error)) error {
	path := enginePath()
	if path == "" {
		return errors.New("the web engine of Windows is missing")
	}
	dll, err := windows.LoadDLL(path)
	if err != nil {
		return err
	}
	create, err := dll.FindProc("CreateWebViewEnvironmentWithOptionsInternal")
	if err != nil {
		return err
	}
	folder, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	h := handler(func(code, environment uintptr) {
		if int32(code) < 0 || environment == 0 {
			done(nil, errors.New("the web engine of Windows didn't start"))
			return
		}
		o := asObject(environment)
		o.hold()
		done(o, nil)
	})
	defer h.drop()
	// 1: look if it runs already. 0: the one that is installed. No options.
	if code, _, _ := create.Call(1, 0, uintptr(unsafe.Pointer(folder)), 0, uintptr(unsafe.Pointer(h))); int32(code) < 0 {
		return fmt.Errorf("the web engine of Windows can't start (%#x)", uint32(code))
	}
	return nil
}
