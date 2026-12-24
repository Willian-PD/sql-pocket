package parser

import (
	"bytes"
	"encoding/binary"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

// DefaultMaxInspectBytes is the maximum file size accepted by InspectFile (10 MiB).
const DefaultMaxInspectBytes = 10 * 1024 * 1024

// DecodeText detects text encoding (UTF-32 BOM, UTF-16 BOM, UTF-8 BOM, UTF-8, or Windows-1252),
// rejects binary payloads, strips BOMs, and normalizes line endings to LF (\n).
func DecodeText(raw []byte) (string, string, bool) {
	if len(raw) == 0 {
		return "", "utf-8", false
	}

	// 1. Check 4-byte UTF-32 BOMs BEFORE UTF-16 BOMs and BEFORE NUL-byte scanning.
	if len(raw) >= 4 && raw[0] == 0x00 && raw[1] == 0x00 && raw[2] == 0xFE && raw[3] == 0xFF {
		text, ok := decodeUTF32(raw[4:], true)
		if !ok || looksBinaryString(text) {
			return "", "binary", true
		}
		return normalizeNewlines(text), "utf-32be", false
	}
	if len(raw) >= 4 && raw[0] == 0xFF && raw[1] == 0xFE && raw[2] == 0x00 && raw[3] == 0x00 {
		text, ok := decodeUTF32(raw[4:], false)
		if !ok || looksBinaryString(text) {
			return "", "binary", true
		}
		return normalizeNewlines(text), "utf-32le", false
	}

	// 2. Check 2-byte UTF-16 BOMs BEFORE NUL-byte scanning.
	if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
		if len(raw)%2 != 0 {
			return "", "binary", true
		}
		dec := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewDecoder()
		out, err := dec.Bytes(raw)
		if err != nil {
			return "", "binary", true
		}
		text := string(out)
		if strings.IndexByte(text, 0x00) >= 0 || looksBinaryString(text) {
			return "", "binary", true
		}
		return normalizeNewlines(text), "utf-16le", false
	}
	if len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF {
		if len(raw)%2 != 0 {
			return "", "binary", true
		}
		dec := unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewDecoder()
		out, err := dec.Bytes(raw)
		if err != nil {
			return "", "binary", true
		}
		text := string(out)
		if strings.IndexByte(text, 0x00) >= 0 || looksBinaryString(text) {
			return "", "binary", true
		}
		return normalizeNewlines(text), "utf-16be", false
	}

	// 3. Binary guard: NUL bytes outside UTF-16/UTF-32 indicate a binary file.
	if bytes.IndexByte(raw, 0x00) >= 0 {
		return "", "binary", true
	}

	// 4. UTF-8 BOM.
	if len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF {
		body := raw[3:]
		if utf8.Valid(body) {
			text := string(body)
			if looksBinaryString(text) {
				return "", "binary", true
			}
			return normalizeNewlines(text), "utf-8-bom", false
		}
	}

	// 5. Valid UTF-8.
	if utf8.Valid(raw) {
		text := string(raw)
		if looksBinaryString(text) {
			return "", "binary", true
		}
		return normalizeNewlines(text), "utf-8", false
	}

	// 6. Fallback: Windows-1252 (common in legacy PT-BR scripts exported on Windows).
	// Reject payloads with undefined Windows-1252 bytes or excessive control bytes.
	if hasBinaryRawBytes(raw) {
		return "", "binary", true
	}
	out, err := charmap.Windows1252.NewDecoder().Bytes(raw)
	if err != nil {
		return "", "binary", true
	}
	text := string(out)
	if looksBinaryString(text) {
		return "", "binary", true
	}
	return normalizeNewlines(text), "windows-1252", false
}

func decodeUTF32(data []byte, bigEndian bool) (string, bool) {
	if len(data)%4 != 0 {
		return "", false
	}
	var sb strings.Builder
	sb.Grow(len(data) / 2)
	for i := 0; i < len(data); i += 4 {
		var cp uint32
		if bigEndian {
			cp = binary.BigEndian.Uint32(data[i : i+4])
		} else {
			cp = binary.LittleEndian.Uint32(data[i : i+4])
		}
		r := rune(cp)
		if r == 0 || !utf8.ValidRune(r) {
			return "", false
		}
		sb.WriteRune(r)
	}
	return sb.String(), true
}

func hasBinaryRawBytes(raw []byte) bool {
	ctrlCount := 0
	for _, b := range raw {
		// Undefined Windows-1252 code points.
		switch b {
		case 0x81, 0x8D, 0x8F, 0x90, 0x9D:
			return true
		}
		if isDisallowedControlByte(b) {
			ctrlCount++
		}
	}
	return ctrlCount >= 2 || (len(raw) > 0 && float64(ctrlCount)/float64(len(raw)) > 0.01)
}

func looksBinaryString(s string) bool {
	if s == "" {
		return false
	}
	ctrlCount := 0
	total := 0
	for _, r := range s {
		total++
		if r == 0 {
			return true
		}
		if (r < 0x20 && r != '\t' && r != '\n' && r != '\r' && r != '\f') || r == 0x7F {
			ctrlCount++
		}
	}
	return ctrlCount >= 2 || (total > 0 && float64(ctrlCount)/float64(total) > 0.01)
}

func isDisallowedControlByte(b byte) bool {
	if b == '\t' || b == '\n' || b == '\r' || b == '\f' {
		return false
	}
	return b < 0x20 || b == 0x7F
}

func normalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return s
}
