package astisub

import (
	"bytes"
	"testing"
	"time"

	"github.com/asticode/go-astikit"
	"github.com/stretchr/testify/assert"
)

func TestSTLUnknownDiskFormatCode(t *testing.T) {
	// A GSI block whose disk format code is not recognized used to leave the framerate
	// at 0, which panicked with an integer division by zero when parsing a subsequent
	// TTI block's timecodes. It now falls back to the default framerate of 25.
	b := bytes.Repeat([]byte{0x20}, stlBlockSizeGSI)
	// Valid character code table number (Latin) so parsing reaches timecode handling.
	b[12] = 0x30
	b[13] = 0x30
	copy(b[3:11], []byte("XXXXXXXX")) // unknown disk format code
	in := append(b, make([]byte, stlBlockSizeTTI)...)
	assert.NotPanics(t, func() {
		ReadFromSTL(bytes.NewReader(in), STLOptions{})
	})
}

func TestSTLDuration(t *testing.T) {
	// Default
	d, err := parseDurationSTL("12345678", 100)
	assert.NoError(t, err)
	assert.Equal(t, 12*time.Hour+34*time.Minute+56*time.Second+780*time.Millisecond, d)
	s := formatDurationSTL(d, 100)
	assert.Equal(t, "12345678", s)

	// Bytes
	b := formatDurationSTLBytes(d, 100)
	assert.Equal(t, []byte{0xc, 0x22, 0x38, 0x4e}, b)
	d2 := parseDurationSTLBytes([]byte{0xc, 0x22, 0x38, 0x4e}, 100)
	assert.Equal(t, d, d2)
}

func TestSTLCharacterHandler(t *testing.T) {
	h, err := newSTLCharacterHandler(stlCharacterCodeTableNumberLatin)
	assert.NoError(t, err)
	o := h.decode(0x1f)
	assert.Equal(t, []byte(nil), o)
	o = h.decode(0x65)
	assert.Equal(t, []byte("e"), o)
	o = h.decode(0xc1)
	assert.Equal(t, []byte(nil), o)
	o = h.decode(0x65)
	assert.Equal(t, []byte("è"), o)
}

func TestSTLCharacterHandlerUmlaut(t *testing.T) {
	h, err := newSTLCharacterHandler(stlCharacterCodeTableNumberLatin)
	assert.NoError(t, err)

	o := h.decode(0xc8)
	assert.Equal(t, []byte(nil), o)
	o = h.decode(0x61)
	assert.Equal(t, []byte("ä"), o)

	o = h.decode(0xc8)
	assert.Equal(t, []byte(nil), o)
	o = h.decode(0x41)
	assert.Equal(t, []byte("Ä"), o)

	o = h.decode(0xc8)
	assert.Equal(t, []byte(nil), o)
	o = h.decode(0x6f)
	assert.Equal(t, []byte("ö"), o)

	o = h.decode(0xc8)
	assert.Equal(t, []byte(nil), o)
	o = h.decode(0x4f)
	assert.Equal(t, []byte("Ö"), o)

	o = h.decode(0xc8)
	assert.Equal(t, []byte(nil), o)
	o = h.decode(0x75)
	assert.Equal(t, []byte("ü"), o)

	o = h.decode(0xc8)
	assert.Equal(t, []byte(nil), o)
	o = h.decode(0x55)
	assert.Equal(t, []byte("Ü"), o)

	o = h.decode(0xc8)
	assert.Equal(t, []byte(nil), o)
	o = h.decode(0x65)
	assert.Equal(t, []byte("ë"), o)

	o = h.decode(0xc8)
	assert.Equal(t, []byte(nil), o)
	o = h.decode(0x45)
	assert.Equal(t, []byte("Ë"), o)

	o = h.decode(0xc8)
	assert.Equal(t, []byte(nil), o)
	o = h.decode(0x69)
	assert.Equal(t, []byte("ï"), o)

	o = h.decode(0xc8)
	assert.Equal(t, []byte(nil), o)
	o = h.decode(0x49)
	assert.Equal(t, []byte("Ï"), o)
}

func TestEncodeTextSTL(t *testing.T) {
	for _, v := range []struct{ in, out string }{
		// Characters of the table
		{"Où est l’été ? «Là»", "Où est l’été ? «Là»"},
		{"£5 ± 2° µ² × ½ Ω", "£5 ± 2° µ² × ½ Ω"},
		// Characters that are not in the table
		{"Wait… – no — „hi“", "Wait... - no ― \"hi“"},
		{"♫ la la ♫", "♪ la la ♪"},
		{"ﬁn\u200b", "fin"},
		{"10€", "10?"},
		{"Да", "??"},
		{"și ţară", "şi ţară"},
	} {
		h, err := newSTLCharacterHandler(stlCharacterCodeTableNumberLatin)
		assert.NoError(t, err)
		var o []byte
		for _, b := range encodeTextSTL(v.in) {
			o = append(o, h.decode(b)...)
		}
		assert.Equal(t, v.out, string(o))
	}

	// Control codes
	assert.Equal(t, []byte{0xb, 0x3, 'a', 0x8a, 0x80, 'b', 0x81}, encodeTextSTL("\u000b\u0003a\u008a\u0080b\u0081"))

	// Diacritic without letter
	assert.Empty(t, encodeTextSTL("\u0301"))
}

func TestSTLStyler(t *testing.T) {
	// Parse spacing attributes
	s := newSTLStyler()
	s.parseSpacingAttribute(0x80)
	assert.Equal(t, stlStyler{italics: astikit.BoolPtr(true)}, *s)
	s.parseSpacingAttribute(0x81)
	assert.Equal(t, stlStyler{italics: astikit.BoolPtr(false)}, *s)
	s = newSTLStyler()
	s.parseSpacingAttribute(0x82)
	assert.Equal(t, stlStyler{underline: astikit.BoolPtr(true)}, *s)
	s.parseSpacingAttribute(0x83)
	assert.Equal(t, stlStyler{underline: astikit.BoolPtr(false)}, *s)
	s = newSTLStyler()
	s.parseSpacingAttribute(0x84)
	assert.Equal(t, stlStyler{boxing: astikit.BoolPtr(true)}, *s)
	s.parseSpacingAttribute(0x85)
	assert.Equal(t, stlStyler{boxing: astikit.BoolPtr(false)}, *s)

	// Has been set
	s = newSTLStyler()
	assert.False(t, s.hasBeenSet())
	s.boxing = astikit.BoolPtr(true)
	assert.True(t, s.hasBeenSet())
	s = newSTLStyler()
	s.italics = astikit.BoolPtr(true)
	assert.True(t, s.hasBeenSet())
	s = newSTLStyler()
	s.underline = astikit.BoolPtr(true)
	assert.True(t, s.hasBeenSet())

	// Has changed
	s = newSTLStyler()
	sa := &StyleAttributes{}
	assert.False(t, s.hasChanged(sa))
	s.boxing = astikit.BoolPtr(true)
	assert.True(t, s.hasChanged(sa))
	sa.STLBoxing = s.boxing
	assert.False(t, s.hasChanged(sa))
	s.italics = astikit.BoolPtr(true)
	assert.True(t, s.hasChanged(sa))
	sa.STLItalics = s.italics
	assert.False(t, s.hasChanged(sa))
	s.underline = astikit.BoolPtr(true)
	assert.True(t, s.hasChanged(sa))
	sa.STLUnderline = s.underline
	assert.False(t, s.hasChanged(sa))

	// Update
	s = newSTLStyler()
	sa = &StyleAttributes{}
	s.update(sa)
	assert.Equal(t, StyleAttributes{}, *sa)
	s.boxing = astikit.BoolPtr(true)
	s.update(sa)
	assert.Equal(t, StyleAttributes{STLBoxing: s.boxing}, *sa)
	s.italics = astikit.BoolPtr(true)
	s.update(sa)
	assert.Equal(t, StyleAttributes{STLBoxing: s.boxing, STLItalics: s.italics}, *sa)
	s.underline = astikit.BoolPtr(true)
	s.update(sa)
	assert.Equal(t, StyleAttributes{STLBoxing: s.boxing, STLItalics: s.italics, STLUnderline: s.underline}, *sa)
}
