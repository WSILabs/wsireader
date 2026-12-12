package mrxs

import (
	"bufio"
	"bytes"
	"fmt"
	"strconv"
	"strings"
)

// iniFile is a parsed Slidedat.ini: sections of KEY = VALUE pairs, in file
// order. Slidedat.ini is UTF-8 with a BOM and CRLF line ends in every sample;
// both are tolerated, not required.
type iniFile struct {
	sections map[string]map[string]string
	order    []string // section names in file order
}

// parseINI parses Slidedat.ini bytes. Lines outside any section, blank
// lines and lines without "=" are ignored; keys and values are trimmed. A
// repeated section or key keeps the last value.
func parseINI(b []byte) *iniFile {
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	f := &iniFile{sections: map[string]map[string]string{}}
	var cur map[string]string
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			name := line[1 : len(line)-1]
			if _, ok := f.sections[name]; !ok {
				f.order = append(f.order, name)
				f.sections[name] = map[string]string{}
			}
			cur = f.sections[name]
			continue
		}
		if cur == nil {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			cur[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return f
}

// get returns section.key, and whether it is present.
func (f *iniFile) get(section, key string) (string, bool) {
	s, ok := f.sections[section]
	if !ok {
		return "", false
	}
	v, ok := s[key]
	return v, ok
}

// str returns section.key, or "".
func (f *iniFile) str(section, key string) string {
	v, _ := f.get(section, key)
	return v
}

// integer returns section.key as an int; a missing or malformed value is an
// error naming the key.
func (f *iniFile) integer(section, key string) (int, error) {
	v, ok := f.get(section, key)
	if !ok {
		return 0, fmt.Errorf("mrxs: Slidedat.ini: missing [%s] %s", section, key)
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("mrxs: Slidedat.ini: [%s] %s = %q is not an integer", section, key, v)
	}
	return n, nil
}

// intOr returns section.key as an int, or def when it is absent or
// malformed.
func (f *iniFile) intOr(section, key string, def int) int {
	if n, err := f.integer(section, key); err == nil {
		return n
	}
	return def
}

// float returns section.key as a float64; a missing or malformed value is an
// error naming the key.
func (f *iniFile) float(section, key string) (float64, error) {
	v, ok := f.get(section, key)
	if !ok {
		return 0, fmt.Errorf("mrxs: Slidedat.ini: missing [%s] %s", section, key)
	}
	x, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return 0, fmt.Errorf("mrxs: Slidedat.ini: [%s] %s = %q is not a number", section, key, v)
	}
	return x, nil
}
