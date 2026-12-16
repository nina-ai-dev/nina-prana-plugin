package pmod

import (
	"strconv"
	"time"
	"unicode/utf8"
)

// Host is what Nina gives the module (nina-live wasmplug/ABI.md); the module's is her imports (cmd/nina-prana-module),
// a test's a fake.
type Host interface {
	// JSON: the value at path in doc (a string unquoted, else its JSON; path# a count), into out.
	JSON(doc []byte, path string, out []byte) (int, error)
	// HTTPStart: a request ("METHOD URL\n" + headers + "\n" + body) sent in the background (http_start); its end
	// comes to Recv with its id.
	HTTPStart(req []byte) (uint32, error)
	// Tell: one of her plugin actions (home_event, plugin_event), its argument a JSON object.
	Tell(action string, arg []byte) error
	// DataGet, DataSet: a file of its own in its data folder (units.json, rooms.json: the process's files).
	DataGet(name string, out []byte) (int, error)
	DataSet(name string, b []byte) error
	// Home: a question about her home ("rooms"), its answer's JSON.
	Home(query string, out []byte) (int, error)
	// Machine: a question about the machine she runs on (her host facility): "scan _prana._tcp" starts a look for the
	// units on the local network, "scanned _prana._tcp" says what it found so far; its answer's JSON. A Nina without
	// this facility refuses it in words.
	Machine(query string, out []byte) (int, error)
	// Env: one of the settings her config gives it (NINA_PLUGIN_CONFIG), "" when none.
	Env(key string) string
	Log(line string)
}

// Kinds of Recv's events for its requests (nina-live wasmplug/async.go).
const (
	RecvRefused = 4 // larger than its in-buffer
	RecvAnswer  = 5 // "STATUS\n" + its body
	RecvFailed  = 6 // the network, its wait
)

var valBuf [4 << 10]byte

// str is the value at path in doc ("" when missing).
func str(h Host, doc []byte, path string) string {
	n, err := h.JSON(doc, path, valBuf[:])
	if err != nil {
		return ""
	}
	return string(valBuf[:n])
}

// num is the integer at path in doc (ok false when missing or not one).
func num(h Host, doc []byte, path string) (int, bool) {
	v, err := strconv.Atoi(str(h, doc, path))
	return v, err == nil
}

// count is how many members the array at path has.
func count(h Host, doc []byte, path string) int {
	n, _ := num(h, doc, path+"#")
	return n
}

// The module writes its JSON by hand (encoding/json would bring reflect and fmt in).

func jstr(b []byte, s string) []byte {
	const hexd = "0123456789abcdef"
	b = append(b, '"')
	for i := 0; i < len(s); {
		c := s[i]
		if c >= utf8.RuneSelf {
			r, n := utf8.DecodeRuneInString(s[i:])
			if r == utf8.RuneError && n == 1 {
				b = append(b, "�"...)
			} else {
				b = append(b, s[i:i+n]...)
			}
			i += n
			continue
		}
		switch {
		case c == '"' || c == '\\':
			b = append(b, '\\', c)
		case c == '\n':
			b = append(b, '\\', 'n')
		case c < 0x20:
			b = append(b, '\\', 'u', '0', '0', hexd[c>>4], hexd[c&15])
		default:
			b = append(b, c)
		}
		i++
	}
	return append(b, '"')
}

// key appends "k": after a comma unless b ends an opening.
func key(b []byte, k string) []byte {
	if n := len(b); n > 0 && b[n-1] != '{' && b[n-1] != '[' {
		b = append(b, ',')
	}
	return append(jstr(b, k), ':')
}

func field(b []byte, k, v string) []byte     { return jstr(key(b, k), v) }
func flag(b []byte, k string, v bool) []byte { return strconv.AppendBool(key(b, k), v) }
func inum(b []byte, k string, v int) []byte  { return strconv.AppendInt(key(b, k), int64(v), 10) }

// tenths appends v/10 with one decimal ("21.4", "-3.0").
func tenths(b []byte, v int) []byte {
	if v < 0 {
		b, v = append(b, '-'), -v
	}
	return append(append(strconv.AppendInt(b, int64(v/10), 10), '.'), byte('0'+v%10))
}

// ago says a duration in her words ("12 s", "3 min").
func ago(d time.Duration) string {
	if d < time.Minute {
		return strconv.Itoa(int(d/time.Second)) + " s"
	}
	return strconv.Itoa(int(d/time.Minute)) + " min"
}
