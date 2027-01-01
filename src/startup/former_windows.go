package startup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// YourBook was called Ownbook until version 0.1.6. Installing it takes the
// place of the program with that name, so that nobody ends up with two.
const (
	formerName    = "Ownbook"
	formerPageKey = `Software\Classes\OwnbookPage`
)

func formerPath() string {
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", formerName, "ownbook.exe")
}

// Former reports whether the program is installed under its old name.
func Former() bool {
	_, err := os.Stat(formerPath())
	return err == nil
}

// replaceFormer takes the old program away. Links are its icons.
func replaceFormer(path string, links []string) error {
	var errs []error
	if k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE|registry.SET_VALUE); err == nil {
		if _, _, err := k.GetStringValue(formerName); err == nil { // it started with the computer
			if err := register(path); err != nil {
				errs = append(errs, err)
			} else {
				errs = append(errs, k.DeleteValue(formerName))
			}
		}
		k.Close()
	}
	// Someone may have chosen it as their browser. Windows remembers that under
	// this key, so it stays and opens the new program.
	if k, err := registry.OpenKey(registry.CURRENT_USER, formerPageKey, registry.QUERY_VALUE); err == nil {
		k.Close()
		errs = append(errs, write(formerPageKey, "", "YourBook web page"), write(formerPageKey+`\DefaultIcon`, "", path+",0"),
			write(formerPageKey+`\shell\open\command`, "", `"`+path+`" open "%1"`))
	}
	errs = append(errs, removeKey(strings.TrimSuffix(uninstallKey, name)+formerName), removeKey(strings.TrimSuffix(clientKey, name)+formerName))
	if k, err := registry.OpenKey(registry.CURRENT_USER, programsKey, registry.SET_VALUE); err == nil {
		if err := k.DeleteValue(formerName); err != nil && !errors.Is(err, registry.ErrNotExist) {
			errs = append(errs, err)
		}
		k.Close()
	}
	for _, link := range links {
		if err := os.Remove(link); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	if Former() {
		errs = append(errs, removeLater(formerPath()))
	}
	return errors.Join(errs...)
}
