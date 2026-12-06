package hubtelemetry

import (
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

type Failure struct {
	Message string
	Stack   string
}

var symbol = regexp.MustCompile(`^[a-zA-Z0-9_./()*-]{1,170}$`)

func CaptureHTTPFailure(panicked bool) Failure {
	message := "The daemon request failed."
	if panicked {
		message = "The daemon request panicked."
	}
	var pcs [48]uintptr
	count := runtime.Callers(3, pcs[:])
	frames := runtime.CallersFrames(pcs[:count])
	lines := make([]string, 0, 16)
	for len(lines) < cap(lines) {
		frame, more := frames.Next()
		if name, ok := strings.CutPrefix(frame.Function, "github.com/UFFeScience/akoflow/"); ok &&
			symbol.MatchString(name) && frame.Line > 0 {
			lines = append(lines, "at akoflow/"+name+":"+strconv.Itoa(frame.Line))
		}
		if !more {
			break
		}
	}
	return Failure{Message: message, Stack: strings.Join(lines, "\n")}
}
