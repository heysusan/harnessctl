package main

import (
	"errors"
	"os/exec"
)

// zenityCode classifies the end of a zenity call: accordee, refusee (Refuse clicked or window closed, code 1) or
// indisponible (zenity missing, no display, delay elapsed).
// ponytail: the window itself is windowText, and its delay windowTimeout, in exceptions.go.
func zenityCode(err error) string {
	var exit *exec.ExitError
	switch {
	case err == nil:
		return "accordee"
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return "refusee"
	}
	return "indisponible"
}
