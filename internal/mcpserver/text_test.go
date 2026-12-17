package mcpserver

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"
)

// utf16File is s as UTF-16 with a byte order mark, like Windows PowerShell
// 5.1 writes with Out-File or >.
func utf16File(s string, order binary.ByteOrder) []byte {
	var b bytes.Buffer
	if order == binary.LittleEndian {
		b.Write([]byte{0xFF, 0xFE})
	} else {
		b.Write([]byte{0xFE, 0xFF})
	}
	for _, c := range utf16.Encode([]rune(s)) {
		_ = binary.Write(&b, order, c)
	}
	return b.Bytes()
}

func TestDecodeEncodeText(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
		text string
		enc  encoding
	}{
		{"utf-8", []byte("hei æøå\n"), "hei æøå\n", encUTF8},
		{"utf-8 bom", append([]byte{0xEF, 0xBB, 0xBF}, "hei\r\n"...), "hei\r\n", encUTF8BOM},
		{"utf-16 le", utf16File("hello 🙂\r\n", binary.LittleEndian), "hello 🙂\r\n", encUTF16LE},
		{"utf-16 be", utf16File("hello\n", binary.BigEndian), "hello\n", encUTF16BE},
		{"empty", nil, "", encUTF8},
		{"bom only", []byte{0xFF, 0xFE}, "", encUTF16LE},
		{"invalid utf-8 kept", []byte("a\xffb"), "a\xffb", encUTF8},
	} {
		text, enc := decodeText(tc.data)
		if text != tc.text || enc != tc.enc {
			t.Errorf("%s: decode = %q %v, want %q %v", tc.name, text, enc, tc.text, tc.enc)
		}
		if back := encodeText(text, enc); !bytes.Equal(back, tc.data) && len(tc.data) > 0 {
			t.Errorf("%s: encode changed the bytes:\n got %x\nwant %x", tc.name, back, tc.data)
		}
	}
	// An odd last byte (a cut-off file) is dropped, not a crash.
	if text, _ := decodeText([]byte{0xFF, 0xFE, 'h', 0, 'i'}); text != "h" {
		t.Errorf("odd length: %q", text)
	}
}

func TestUTF32AndBinaryDetection(t *testing.T) {
	// UTF-32LE starts with FF FE 00 00 and must not be mistaken for UTF-16LE.
	utf32le := []byte{0xFF, 0xFE, 0x00, 0x00, 'h', 0x00, 0x00, 0x00}
	if text, enc := decodeText(utf32le); enc != encUTF8 || isText(text, enc) {
		t.Errorf("utf-32le treated as text: enc=%v text=%q", enc, text)
	}
	utf32be := []byte{0x00, 0x00, 0xFE, 0xFF, 0x00, 0x00, 0x00, 'h'}
	if text, enc := decodeText(utf32be); enc != encUTF8 || isText(text, enc) {
		t.Errorf("utf-32be treated as text: enc=%v text=%q", enc, text)
	}
	// ASCII with NUL bytes is valid UTF-8, yet still binary.
	if text, enc := decodeText([]byte("needle\x00more")); isText(text, enc) {
		t.Error("NUL bytes treated as plain text")
	}
	// Binary data starting with FF FE that decodes to NUL characters is rejected.
	if text, enc := decodeText([]byte{0xFF, 0xFE, 0x01, 0x00, 0x00, 0x00}); isText(text, enc) {
		t.Error("FF FE binary with NUL word treated as text")
	}
	// Real UTF-16 and UTF-8 text pass.
	if text, enc := decodeText(utf16File("hei verden\r\n", binary.LittleEndian)); !isText(text, enc) {
		t.Error("valid UTF-16LE rejected")
	}
	if text, enc := decodeText([]byte("vanlig tekst\n")); !isText(text, enc) {
		t.Error("valid UTF-8 rejected")
	}
}

func TestToolsReadWindowsPowerShellFiles(t *testing.T) {
	dir := t.TempDir()
	le := utf16File("hello\r\nverden\r\n", binary.LittleEndian)
	be := utf16File("big endian\n", binary.BigEndian)
	bom := append([]byte{0xEF, 0xBB, 0xBF}, "med bom\r\n"...)
	for name, data := range map[string][]byte{"le.txt": le, "be.txt": be, "bom.txt": bom} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c := start(t, dir, allGroups)

	for path, want := range map[string]string{
		"le.txt":  "hello\r\nverden\r\n",
		"be.txt":  "big endian\n",
		"bom.txt": "med bom\r\n",
	} {
		if text, isErr := c.call("read_file", map[string]any{"path": path}); isErr || text != want {
			t.Errorf("read_file(%s) = %q, want %q", path, text, want)
		}
	}
	for query, want := range map[string]string{
		"verden":     "le.txt:2: verden",
		"big endian": "be.txt:1: big endian",
		"med bom":    "bom.txt:1: med bom",
	} {
		if text, _ := c.call("search_content", map[string]any{"path": ".", "query": query}); text != want {
			t.Errorf("search %q = %q, want %q", query, text, want)
		}
	}

	// Edits keep the file's encoding, byte order mark and line endings.
	if text, isErr := c.call("edit_file", map[string]any{"path": "le.txt", "old_text": "hello\nverden", "new_text": "hei\nverden 🙂"}); isErr {
		t.Fatal(text)
	}
	if got, want := readBack(t, dir, "le.txt"), string(utf16File("hei\r\nverden 🙂\r\n", binary.LittleEndian)); got != want {
		t.Errorf("le.txt after edit:\n got %x\nwant %x", got, want)
	}
	if _, isErr := c.call("edit_file", map[string]any{"path": "bom.txt", "old_text": "med", "new_text": "fortsatt med"}); isErr {
		t.Fatal("bom edit failed")
	}
	if got := readBack(t, dir, "bom.txt"); got != "\xEF\xBB\xBFfortsatt med bom\r\n" {
		t.Errorf("bom.txt after edit: %q", got)
	}
}
