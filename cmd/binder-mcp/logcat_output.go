//go:build linux

package main

import (
	"errors"
	"strings"
)

// logcatRenderLimit leaves room for the error and framing even if JSON escapes each rendered byte sixfold.
//
// Example: control characters may marshal as six bytes each.
const logcatRenderLimit = (nativeReadResponseLimit - 4096) / 6

// errLogcatOutputLimit marks a snapshot which exceeded its rendered-byte budget.
//
// Example: excessive multiline expansion is an error, not truncated success.
var errLogcatOutputLimit = errors.New("logcat rendered output exceeds its byte limit")

// logcatOutput admits complete records and diagnostics before growing their shared buffer.
//
// Example: a divider does not survive when its record fails admission.
type logcatOutput struct {
	body  strings.Builder
	limit int
}

// appendText writes one indivisible output item if it fits.
//
// Example: an environment warning consumes the same budget as a log line.
func (o *logcatOutput) appendText(parts ...string) error {
	size := 0
	for _, part := range parts {
		size += len(part)
	}
	if size > o.limit-o.body.Len() {
		return errLogcatOutputLimit
	}
	for _, part := range parts {
		o.body.WriteString(part)
	}
	return nil
}

// appendLines admits a complete record before copying any part of it.
//
// Example: several short message lines each carry the threadtime prefix.
func (o *logcatOutput) appendLines(
	divider string,
	prefix string,
	message string,
	suffix string,
) error {
	breaks := strings.Count(message, "\n")
	lines := breaks
	if len(message) > 0 && message[len(message)-1] != '\n' {
		lines++
	}
	size := len(divider) + len(message) - breaks + max(1, lines)*(len(prefix)+len(suffix))
	if size > o.limit-o.body.Len() {
		return errLogcatOutputLimit
	}
	o.body.WriteString(divider)
	for {
		line, next, _ := strings.Cut(message, "\n")
		o.body.WriteString(prefix)
		o.body.WriteString(line)
		o.body.WriteString(suffix)
		if next == "" {
			break
		}
		message = next
	}
	return nil
}

// text returns the admitted output with the MCP tool's outer whitespace trimmed.
//
// Example: a clean match miss stays empty.
func (o *logcatOutput) text() string { return strings.TrimSpace(o.body.String()) }
