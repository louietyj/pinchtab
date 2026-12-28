package main

import (
	"os"
	"regexp"

	"github.com/pinchtab/pinchtab/internal/cli/output"
)

// aboutEnv says what the browser behind the tool name is, such as "Browser Use,
// gb residential", for a name that doesn't say it.
const aboutEnv = "PINCHTAB_ABOUT"

var namedCommand = regexp.MustCompile("(^|[\\s`\"'(])pinchtab ([a-z][a-z0-9-]*)")

// renameTool makes advice name the command the agent types: `pinchtab solve`
// followed as written from pinchtab-home would act on another browser. Prose
// ("pinchtab is still solving") is left alone.
func renameTool(text []byte) []byte {
	tool := output.Tool()
	if tool == "pinchtab" {
		return text
	}
	return namedCommand.ReplaceAllFunc(text, func(match []byte) []byte {
		m := namedCommand.FindSubmatch(match)
		for _, c := range rootCmd.Commands() {
			if c.Name() == string(m[2]) {
				return []byte(string(m[1]) + tool + " " + string(m[2]))
			}
		}
		return match
	})
}

// ranIn is a batch's last line: which browser it ran in.
func ranIn() string {
	line := "ran in " + output.Tool()
	if about := os.Getenv(aboutEnv); about != "" {
		line += ": " + about
	}
	return line
}
