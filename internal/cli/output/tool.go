package output

import (
	"os"
	"strings"
)

// Tool is the command the agent types to reach this browser: pinchtab,
// pinchtab-home, or, from PINCHTAB_COMMAND, one of several words, such as
// "pinchtab-windows --box laptop".
func Tool() string {
	for _, key := range []string{"PINCHTAB_COMMAND", "PINCHTAB_NAME"} {
		if name := strings.TrimSpace(os.Getenv(key)); name != "" {
			return name
		}
	}
	return "pinchtab"
}
