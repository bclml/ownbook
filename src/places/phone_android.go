package places

import (
	"errors"
	"os"
)

const thisComputer = "This phone (lost if you remove the app)"

// On a phone, the camera's folder comes first.
var folderNames = []string{"DCIM", "Pictures", "Movies", "Download", "Documents", "Music"}

// personal is the phone's shared storage. The app says where that is.
func personal() (string, error) { return given("YOURBOOK_SHARED") }

// roomy is the app's own part of the shared storage.
func roomy() (string, error) { return given("YOURBOOK_ROOM") }

func given(name string) (string, error) {
	if dir := os.Getenv(name); dir != "" {
		return dir, nil
	}
	return "", errors.New("the app did not say where files go")
}

func drives() []string { return nil }

func driveName(path string) string { return path }
