package uptimekuma

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// sample is one line of a Prometheus text exposition: name{labels} value.
type sample struct {
	name   string
	labels map[string]string
	value  float64
}

// exposition is a parsed /metrics body.
type exposition struct {
	samples []sample
	// typed holds every metric family named by a "# TYPE" line, so a family
	// with no samples yet (a fresh instance with no monitors) is still known.
	typed map[string]bool
}

// parseExposition parses the Prometheus text format (version 0.0.4). It reads
// only what Uptime Kuma emits: comment lines, and samples with optional labels
// and an optional timestamp. Any other line is an error, so an HTML login page
// or a JSON body is rejected rather than read as zero metrics.
func parseExposition(data []byte) (exposition, error) {
	exp := exposition{typed: map[string]bool{}}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), len(data)+1)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			if fields := strings.Fields(line); len(fields) >= 3 && fields[1] == "TYPE" {
				exp.typed[fields[2]] = true
			}
			continue
		}
		s, err := parseSample(line)
		if err != nil {
			return exposition{}, fmt.Errorf("line %d: %w", lineNo, err)
		}
		exp.samples = append(exp.samples, s)
	}
	if err := scanner.Err(); err != nil {
		return exposition{}, err
	}
	return exp, nil
}

func parseSample(line string) (sample, error) {
	i := 0
	for i < len(line) && isNameChar(line[i], i == 0) {
		i++
	}
	if i == 0 {
		return sample{}, errors.New("expected a metric name")
	}
	s := sample{name: line[:i], labels: map[string]string{}}
	rest := line[i:]
	if strings.HasPrefix(rest, "{") {
		var err error
		rest, err = parseLabels(rest[1:], s.labels)
		if err != nil {
			return sample{}, err
		}
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 || len(fields) > 2 || !strings.HasPrefix(rest, " ") && !strings.HasPrefix(rest, "\t") {
		return sample{}, errors.New("expected a value after the metric name")
	}
	value, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return sample{}, fmt.Errorf("invalid value %q", fields[0])
	}
	if len(fields) == 2 {
		if _, err := strconv.ParseInt(fields[1], 10, 64); err != nil {
			return sample{}, fmt.Errorf("invalid timestamp %q", fields[1])
		}
	}
	s.value = value
	return s, nil
}

// parseLabels reads label pairs up to and including the closing brace and
// returns the text after it.
func parseLabels(rest string, labels map[string]string) (string, error) {
	for {
		rest = strings.TrimLeft(rest, " \t")
		if strings.HasPrefix(rest, "}") {
			return rest[1:], nil
		}
		i := 0
		for i < len(rest) && isNameChar(rest[i], i == 0) && rest[i] != ':' {
			i++
		}
		if i == 0 {
			return "", errors.New("expected a label name")
		}
		name := rest[:i]
		rest = strings.TrimLeft(rest[i:], " \t")
		if !strings.HasPrefix(rest, `="`) {
			return "", fmt.Errorf("label %s: expected =\"", name)
		}
		value, after, err := parseQuoted(rest[2:])
		if err != nil {
			return "", fmt.Errorf("label %s: %w", name, err)
		}
		labels[name] = value
		rest = strings.TrimLeft(after, " \t")
		switch {
		case strings.HasPrefix(rest, ","):
			rest = rest[1:]
		case strings.HasPrefix(rest, "}"):
			return rest[1:], nil
		default:
			return "", errors.New("expected , or } after a label")
		}
	}
}

// parseQuoted reads an escaped label value up to its closing quote.
func parseQuoted(rest string) (value, after string, err error) {
	var b strings.Builder
	for i := 0; i < len(rest); i++ {
		switch c := rest[i]; c {
		case '"':
			return b.String(), rest[i+1:], nil
		case '\\':
			if i+1 == len(rest) {
				return "", "", errors.New("unterminated escape")
			}
			i++
			switch rest[i] {
			case 'n':
				b.WriteByte('\n')
			case '\\', '"':
				b.WriteByte(rest[i])
			default:
				b.WriteByte('\\')
				b.WriteByte(rest[i])
			}
		default:
			b.WriteByte(c)
		}
	}
	return "", "", errors.New("unterminated label value")
}

func isNameChar(c byte, first bool) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == '_', c == ':':
		return true
	case c >= '0' && c <= '9':
		return !first
	}
	return false
}
