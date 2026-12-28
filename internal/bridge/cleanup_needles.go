package bridge

import (
	"os"
	"path/filepath"
)

// serverChromeNeedles is what the command line of a browser started by the
// server with these profiles contains.
func serverChromeNeedles(profilesDir string) []string {
	const flag = "--user-data-dir="
	needles := []string{flag + filepath.Join(os.TempDir(), "pinchtab-profile-")}
	if profilesDir != "" {
		needles = append(needles, flag+filepath.Clean(profilesDir)+string(filepath.Separator))
	}
	return needles
}
