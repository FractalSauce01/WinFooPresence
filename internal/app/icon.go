package app

// The tray icon: a music note, embedded in the program.

import (
	_ "embed"
	"encoding/binary"
	"errors"
)

//go:embed note.ico
var noteICO []byte

type icoEntry struct {
	size int    // width in pixels (icons are square)
	data []byte // BMP (DIB) or PNG image data for this size
}

// parseICO reads the image list of a .ico file.
func parseICO(b []byte) ([]icoEntry, error) {
	if len(b) < 6 || binary.LittleEndian.Uint16(b[2:]) != 1 {
		return nil, errors.New("not an .ico file")
	}
	n := int(binary.LittleEndian.Uint16(b[4:]))
	var out []icoEntry
	for i := 0; i < n; i++ {
		e := 6 + 16*i
		if e+16 > len(b) {
			return nil, errors.New("truncated .ico")
		}
		w := int(b[e])
		if w == 0 {
			w = 256
		}
		size := int(binary.LittleEndian.Uint32(b[e+8:]))
		off := int(binary.LittleEndian.Uint32(b[e+12:]))
		if off < 0 || size <= 0 || off+size > len(b) {
			return nil, errors.New("bad .ico entry")
		}
		out = append(out, icoEntry{size: w, data: b[off : off+size]})
	}
	return out, nil
}

// pickIcon returns the smallest image at least `want` pixels wide, or else the largest one.
func pickIcon(list []icoEntry, want int) (icoEntry, bool) {
	var fit, largest icoEntry
	for _, e := range list {
		if e.size >= want && (fit.data == nil || e.size < fit.size) {
			fit = e
		}
		if largest.data == nil || e.size > largest.size {
			largest = e
		}
	}
	if fit.data != nil {
		return fit, true
	}
	return largest, largest.data != nil
}
