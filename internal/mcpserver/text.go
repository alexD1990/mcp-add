package mcpserver

import (
	"bytes"
	"encoding/binary"
	"unicode/utf16"
)

// encoding is how a text file is stored on disk.
type encoding int

const (
	encUTF8    encoding = iota // no byte order mark: the bytes are used as they are
	encUTF8BOM                 // UTF-8 with a byte order mark
	encUTF16LE                 // what Windows PowerShell 5.1 writes with Out-File or >
	encUTF16BE
)

var (
	bomUTF8    = []byte{0xEF, 0xBB, 0xBF}
	bomUTF16LE = []byte{0xFF, 0xFE}
	bomUTF16BE = []byte{0xFE, 0xFF}
)

// decodeText returns a file's text and how it was stored. A file with a
// UTF-16 byte order mark is decoded; a UTF-8 byte order mark is left out.
// Anything else is returned byte for byte.
func decodeText(data []byte) (string, encoding) {
	switch {
	case bytes.HasPrefix(data, bomUTF8):
		return string(data[len(bomUTF8):]), encUTF8BOM
	case bytes.HasPrefix(data, bomUTF16LE):
		return decodeUTF16(data[2:], binary.LittleEndian), encUTF16LE
	case bytes.HasPrefix(data, bomUTF16BE):
		return decodeUTF16(data[2:], binary.BigEndian), encUTF16BE
	}
	return string(data), encUTF8
}

func decodeUTF16(b []byte, order binary.ByteOrder) string {
	u := make([]uint16, len(b)/2) // an odd last byte is dropped
	for i := range u {
		u[i] = order.Uint16(b[2*i:])
	}
	return string(utf16.Decode(u))
}

// encodeText stores s the way decodeText found the file: same encoding and
// byte order mark.
func encodeText(s string, enc encoding) []byte {
	switch enc {
	case encUTF8BOM:
		return append(append([]byte{}, bomUTF8...), s...)
	case encUTF16LE, encUTF16BE:
		var order binary.ByteOrder = binary.LittleEndian
		bom := bomUTF16LE
		if enc == encUTF16BE {
			order, bom = binary.BigEndian, bomUTF16BE
		}
		u := utf16.Encode([]rune(s))
		out := make([]byte, len(bom)+2*len(u))
		copy(out, bom)
		for i, c := range u {
			order.PutUint16(out[len(bom)+2*i:], c)
		}
		return out
	}
	return []byte(s)
}

// isUTF8 reports whether files in enc are UTF-8, so invalid bytes in them
// can be told apart from text.
func (e encoding) isUTF8() bool { return e == encUTF8 || e == encUTF8BOM }
