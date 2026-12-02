//go:build linux

package main

import (
	"fmt"
	"strings"
	"time"
)

// logcatFilter holds exact tag thresholds and the global fallback.
//
// Example: `Main:V *:S` selects verbose and higher Main entries only.
type logcatFilter struct {
	tags   map[string]byte
	global byte
}

// logcatPriorities maps Android logger priorities to their presentation.
//
// Example: INFO has code 4 and prints I.
const logcatPriorities = "??VDIWEFS"

// logcatFilterSeparator identifies the delimiters in ANDROID_LOG_TAGS.
//
// Example: A:I,B:W configures two thresholds.
func logcatFilterSeparator(r rune) bool { return r == ',' || r == ' ' || r == '\t' }

// newLogcatFilter applies explicit tag precedence over ANDROID_LOG_TAGS.
//
// Example: an explicit tag ignores an invalid environment filter.
func newLogcatFilter(
	tag string,
	environment string,
) (logcatFilter, error) {
	if tag != "" {
		return logcatFilter{global: 8, tags: map[string]byte{tag: 2}}, nil
	}
	filter := logcatFilter{global: 2}
	for rule := range strings.FieldsFuncSeq(environment, logcatFilterSeparator) {
		name, level, explicit := strings.Cut(rule, ":")
		if name == "" || (explicit && level == "") {
			return logcatFilter{}, fmt.Errorf("invalid ANDROID_LOG_TAGS rule %.96q", rule)
		}
		threshold := byte(2)
		if name == "*" {
			threshold = 3
		}
		if explicit {
			code := strings.ToUpper(level[:1])[0]
			switch {
			case code == '*':
			case code >= '1' && code < '8':
				threshold = code - '0'
				if threshold == 1 {
					threshold = 2
					if name == "*" {
						threshold = 3
					}
				}
			case code >= '8' && code <= '9':
				threshold = 2
			default:
				index := strings.IndexByte(logcatPriorities[2:], code)
				if index < 0 {
					return logcatFilter{}, fmt.Errorf("invalid ANDROID_LOG_TAGS rule %.96q", rule)
				}
				threshold = byte(index + 2)
			}
		}
		if name == "*" {
			filter.global = threshold
			continue
		}
		if filter.tags == nil {
			filter.tags = make(map[string]byte)
		}
		filter.tags[name] = threshold
	}
	return filter, nil
}

// accepts applies the most recent exact tag rule, or the global threshold.
//
// Example: a silent threshold suppresses output for its tag.
func (f logcatFilter) accepts(e logcatEntry) bool {
	threshold, ok := f.tags[e.tag]
	if !ok {
		threshold = f.global
	}
	return threshold < 8 && e.priority >= threshold
}

// logcatBaseFormat selects how a single Android log entry is presented.
//
// Example: the zero value renders threadtime.
type logcatBaseFormat int

const (
	// logcatThreadtime prints the timestamp and both thread identifiers.
	//
	// Example: the default includes both PID and TID.
	logcatThreadtime logcatBaseFormat = iota
	// logcatBrief prints priority, tag and PID.
	//
	// Example: brief omits the timestamp.
	logcatBrief
	// logcatLong prints a separate metadata header.
	//
	// Example: multiline messages follow a single header.
	logcatLong
	// logcatProcess emphasizes the process ID and ends with the tag.
	//
	// Example: the tag appears after the message in parentheses.
	logcatProcess
	// logcatRaw displays only message text.
	//
	// Example: omit priority and tag for plain-text output.
	logcatRaw
	// logcatTag prefixes messages with priority and tag.
	//
	// Example: the prefix does not include process IDs.
	logcatTag
	// logcatThread prefixes messages with priority, PID and TID.
	//
	// Example: thread identifies a worker without reporting a timestamp.
	logcatThread
	// logcatTime adds a timestamp to the brief presentation.
	//
	// Example: retain the PID but omit the TID.
	logcatTime
)

// logcatFormat holds base presentation plus compatible timestamp modifiers.
//
// Example: usec alone retains threadtime with microseconds.
type logcatFormat struct {
	base                               logcatBaseFormat
	usec, nsec, year, zone, epoch, utc bool
}

// logcatFormatSeparator identifies the delimiters in ANDROID_PRINTF_LOG.
//
// Example: threadtime:usec selects microsecond timestamps.
func logcatFormatSeparator(r rune) bool { return strings.ContainsRune(",:; \t\n\r\f", r) }

// parseLogcatFormat applies recognized environment formats and records diagnostics.
//
// Example: invalid,raw warns and still renders raw messages.
func parseLogcatFormat(
	environment string,
	out *logcatOutput,
) (logcatFormat, error) {
	var result logcatFormat
	for token := range strings.FieldsFuncSeq(environment, logcatFormatSeparator) {
		var warning string
		switch token {
		case "brief":
			result.base = logcatBrief
		case "long":
			result.base = logcatLong
		case "process":
			result.base = logcatProcess
		case "raw":
			result.base = logcatRaw
		case "tag":
			result.base = logcatTag
		case "thread":
			result.base = logcatThread
		case "threadtime":
			result.base = logcatThreadtime
		case "time":
			result.base = logcatTime
		case "usec":
			result.usec = true
		case "nsec":
			result.nsec = true
		case "year":
			result.year = true
		case "zone":
			result.zone = true
		case "epoch":
			result.epoch = true
		case "UTC":
			result.utc, result.zone = true, true
		case "color", "colour", "uid", "printable", "monotonic", "descriptive":
			warning = fmt.Sprintf("unsupported Android logcat format option %q\n", token)
		default:
			warning = fmt.Sprintf("unrecognized or unsupported ANDROID_PRINTF_LOG option %.96q\n", token)
		}
		if warning != "" {
			if err := out.appendText(warning); err != nil {
				return result, err
			}
		}
	}
	return result, nil
}

// timestamp renders the selected local timestamp and precision.
//
// Example: default threadtime prints milliseconds without rounding.
func (f logcatFormat) timestamp(
	when time.Time,
	location *time.Location,
) string {
	if f.utc {
		location = time.UTC
	}
	t := when.In(location)
	layout := "01-02 15:04:05"
	if f.year {
		layout = "2006-01-02 15:04:05"
	}
	stamp := t.Format(layout)
	if f.epoch {
		stamp = fmt.Sprintf("%19d", t.Unix())
	}
	switch {
	case f.nsec:
		stamp += fmt.Sprintf(".%09d", t.Nanosecond())
	case f.usec:
		stamp += fmt.Sprintf(".%06d", t.Nanosecond()/1000)
	default:
		stamp += fmt.Sprintf(".%03d", t.Nanosecond()/1000000)
	}
	if f.zone && !f.epoch {
		stamp += t.Format(" -0700")
	}
	return stamp
}

// appendEntry writes one selected entry using the appropriate prefix and suffix.
//
// Example: default threadtime repeats its prefix on each message line.
func (f logcatFormat) appendEntry(
	out *logcatOutput,
	divider string,
	e logcatEntry,
	location *time.Location,
) error {
	pri := byte('?')
	if int(e.priority) < len(logcatPriorities) {
		pri = logcatPriorities[e.priority]
	}
	prefix, suffix := "", "\n"
	tag := e.tag[:min(len(e.tag), 127)]
	if len(tag) < 8 {
		tag += "        "[:8-len(tag)]
	}
	switch f.base {
	case logcatRaw:
	case logcatBrief:
		prefix = fmt.Sprintf("%c/%s(%5d): ", pri, tag, e.pid)
	case logcatTag:
		prefix = fmt.Sprintf("%c/%s: ", pri, tag)
	case logcatProcess:
		prefix = fmt.Sprintf("%c(%5d) ", pri, e.pid)
		suffix = fmt.Sprintf("  (%s)\n", e.tag[:min(len(e.tag), 123)])
	case logcatThread:
		prefix = fmt.Sprintf("%c(%5d:%5d) ", pri, e.pid, e.tid)
	case logcatTime:
		prefix = fmt.Sprintf("%s %c/%s(%5d): ", f.timestamp(e.when, location), pri, tag, e.pid)
	case logcatLong:
		prefix = fmt.Sprintf("[ %s %5d:%5d %c/%s ]\n", f.timestamp(e.when, location), e.pid, e.tid, pri, tag)
		return out.appendText(divider, prefix[:min(len(prefix), 127)], e.message, "\n\n")
	case logcatThreadtime:
		prefix = fmt.Sprintf("%s %5d %5d %c %s: ", f.timestamp(e.when, location), e.pid, e.tid, pri, tag)
	default:
		return fmt.Errorf("invalid logcat base format %d", f.base)
	}
	return out.appendLines(divider, prefix[:min(len(prefix), 127)], e.message, suffix)
}
