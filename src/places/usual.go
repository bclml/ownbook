//go:build !android

package places

import "os"

const thisComputer = "This computer"

var folderNames = []string{"Pictures", "Videos", "Movies", "Documents", "Desktop", "Music"}

// personal is where someone's own folders are, and roomy where a backup fits.
func personal() (string, error) { return os.UserHomeDir() }
func roomy() (string, error)    { return os.UserHomeDir() }
