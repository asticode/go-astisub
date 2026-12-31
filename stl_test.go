package astisub_test

import (
	"bytes"
	"errors"
	"io"
	"io/ioutil"
	"os"
	"testing"
	"testing/iotest"
	"time"

	"github.com/asticode/go-astikit"
	"github.com/asticode/go-astisub"
	"github.com/stretchr/testify/assert"
)

func TestSTL(t *testing.T) {
	// Init
	creationDate, _ := time.Parse("060102", "170702")
	revisionDate, _ := time.Parse("060102", "010101")

	// Open
	s, err := astisub.OpenFile("./testdata/example-in.stl")
	assert.NoError(t, err)
	assertSubtitleItems(t, s)
	// Metadata
	assert.Equal(t, &astisub.Metadata{
		Framerate:       25,
		Language:        astisub.LanguageFrench,
		STLCreationDate: &creationDate,
		STLMaximumNumberOfDisplayableCharactersInAnyTextRow: astikit.IntPtr(40),
		STLMaximumNumberOfDisplayableRows:                   astikit.IntPtr(23),
		STLPublisher:                                        "Copyright test",
		STLDisplayStandardCode:                              "1",
		STLRevisionDate:                                     &revisionDate,
		STLSubtitleListReferenceCode:                        "12345678",
		STLCountryOfOrigin:                                  "FRA",
		Title:                                               "Title test"},
		s.Metadata)

	// No subtitles to write
	w := &bytes.Buffer{}
	err = astisub.Subtitles{}.WriteToSTL(w)
	assert.EqualError(t, err, astisub.ErrNoSubtitlesToWrite.Error())

	// Write
	c, err := ioutil.ReadFile("./testdata/example-out.stl")
	assert.NoError(t, err)
	err = s.WriteToSTL(w)
	assert.NoError(t, err)
	assert.Equal(t, string(c), w.String())
}

func TestOPNSTL(t *testing.T) {
	// Init
	creationDate, _ := time.Parse("060102", "200110")
	revisionDate, _ := time.Parse("060102", "200110")

	// Open
	s, err := astisub.OpenFile("./testdata/example-opn-in.stl")
	assert.NoError(t, err)
	// Metadata
	assert.Equal(t, &astisub.Metadata{
		Framerate:              25,
		Language:               astisub.LanguageEnglish,
		STLCountryOfOrigin:     "NOR",
		STLCreationDate:        &creationDate,
		STLDisplayStandardCode: "0",
		STLMaximumNumberOfDisplayableCharactersInAnyTextRow: astikit.IntPtr(38),
		STLMaximumNumberOfDisplayableRows:                   astikit.IntPtr(11),
		STLPublisher:                                        "",
		STLRevisionDate:                                     &revisionDate,
		STLRevisionNumber:                                   1,
		Title:                                               ""},
		s.Metadata)

	// No subtitles to write
	w := &bytes.Buffer{}
	err = astisub.Subtitles{}.WriteToSTL(w)
	assert.EqualError(t, err, astisub.ErrNoSubtitlesToWrite.Error())

	// Write
	c, err := ioutil.ReadFile("./testdata/example-opn-out.stl")
	assert.NoError(t, err)
	err = s.WriteToSTL(w)
	assert.NoError(t, err)
	assert.Equal(t, string(c), w.String())
}

func TestSTLReaders(t *testing.T) {
	c, err := ioutil.ReadFile("./testdata/example-in.stl")
	assert.NoError(t, err)

	for _, v := range []struct {
		name string
		wrap func(io.Reader) io.Reader
	}{
		{"full reads", func(r io.Reader) io.Reader { return r }},
		{"one byte per read", iotest.OneByteReader},
		{"last bytes returned with io.EOF", iotest.DataErrReader},
	} {
		t.Run(v.name, func(t *testing.T) {
			s, err := astisub.ReadFromSTL(v.wrap(bytes.NewReader(c)), astisub.STLOptions{})
			assert.NoError(t, err)
			assertSubtitleItems(t, s)

			// A partial last block is an error
			_, err = astisub.ReadFromSTL(v.wrap(bytes.NewReader(c[:len(c)-28])), astisub.STLOptions{})
			assert.True(t, errors.Is(err, io.ErrUnexpectedEOF))

			// So is a partial GSI block
			_, err = astisub.ReadFromSTL(v.wrap(bytes.NewReader(c[:100])), astisub.STLOptions{})
			assert.True(t, errors.Is(err, io.ErrUnexpectedEOF))

			// No content
			_, err = astisub.ReadFromSTL(v.wrap(bytes.NewReader(nil)), astisub.STLOptions{})
			assert.Equal(t, io.EOF, err)
		})
	}
}

func TestIgnoreTimecodeStartOfProgramme(t *testing.T) {
	opts := astisub.STLOptions{IgnoreTimecodeStartOfProgramme: true}
	r, err := os.Open("./testdata/example-in-nonzero-offset.stl")
	assert.NoError(t, err)
	defer r.Close()

	s, err := astisub.ReadFromSTL(r, opts)
	assert.NoError(t, err)
	firstStart := 99 * time.Second
	assert.Equal(t, firstStart, s.Items[0].StartAt, "first start at 0")
}

func TestSTLWriteTimecodeStartOfProgramme(t *testing.T) {
	// Timecodes of a programme starting at 10:00:00:00
	s := astisub.NewSubtitles()
	s.Metadata = &astisub.Metadata{Framerate: 25, STLTimecodeStartOfProgramme: 10 * time.Hour}
	s.Items = []*astisub.Item{
		{StartAt: time.Second, EndAt: 2 * time.Second, Lines: []astisub.Line{{Items: []astisub.LineItem{{Text: "1"}}}}},
		{StartAt: 3 * time.Second, EndAt: 4 * time.Second, Lines: []astisub.Line{{Items: []astisub.LineItem{{Text: "2"}}}}},
	}
	w := &bytes.Buffer{}
	assert.NoError(t, s.WriteToSTL(w))
	b := w.Bytes()
	assert.Equal(t, "10000000", string(b[256:264]), "timecode start of programme")
	assert.Equal(t, "10000100", string(b[264:272]), "timecode first in cue")
	assert.Equal(t, []byte{10, 0, 1, 0, 10, 0, 2, 0}, b[1024+5:1024+13], "timecodes of the first tti block")

	// Times are the same once read
	s2, err := astisub.ReadFromSTL(w, astisub.STLOptions{})
	assert.NoError(t, err)
	assert.Equal(t, 10*time.Hour, s2.Metadata.STLTimecodeStartOfProgramme)
	assert.Len(t, s2.Items, 2)
	for idx := range s.Items {
		assert.Equal(t, s.Items[idx].StartAt, s2.Items[idx].StartAt)
		assert.Equal(t, s.Items[idx].EndAt, s2.Items[idx].EndAt)
	}
}

func TestTTMLToSTLGSIBlock(t *testing.T) {
	// Test that TTML to STL conversion includes correct disk format code and display standard code
	// This verifies the fix for the bug where "STL25.01" was missing from the GSI block
	// when converting from TTML files that have no framerate metadata

	// Open TTML file
	s, err := astisub.OpenFile("./testdata/example-in.ttml")
	assert.NoError(t, err)
	assert.NotNil(t, s)

	// TTML files typically don't have STL-specific metadata
	assert.Empty(t, s.Metadata.STLDisplayStandardCode, "TTML should not have STL-specific display standard code")

	// Write to STL
	w := &bytes.Buffer{}
	err = s.WriteToSTL(w)
	assert.NoError(t, err)

	stlData := w.Bytes()
	assert.True(t, len(stlData) >= 1024, "STL file should have at least GSI block (1024 bytes)")

	// Check GSI block header
	// Bytes 0-2: Code page number (should be "850")
	codePageNumber := string(stlData[0:3])
	assert.Equal(t, "850", codePageNumber, "Code page number should be '850'")

	// Bytes 3-10: Disk format code (should be "STL25.01" for 25fps, not spaces)
	diskFormatCode := string(stlData[3:11])
	assert.NotEqual(t, "        ", diskFormatCode,
		"Disk format code should not be empty spaces (this was the bug)")
	assert.True(t, diskFormatCode == "STL25.01" || diskFormatCode == "STL30.01",
		"Disk format code should be 'STL25.01' or 'STL30.01', got '%s'", diskFormatCode)

	// Byte 11: Display standard code (should be "1" for Level 1 Teletext by default)
	displayStandardCode := string(stlData[11:12])
	assert.True(t, displayStandardCode == "0" || displayStandardCode == "1" || displayStandardCode == "2",
		"Display standard code should be '0', '1', or '2', got '%s'", displayStandardCode)
}

func TestSTLColors(t *testing.T) {
	// Create subtitles with different colored text
	s := astisub.NewSubtitles()
	s.Metadata = &astisub.Metadata{
		Framerate:              25,
		STLDisplayStandardCode: "0", // Open subtitling
	}

	// Add items with different colors
	s.Items = []*astisub.Item{
		{
			StartAt: time.Second,
			EndAt:   2 * time.Second,
			Lines: []astisub.Line{
				{
					Items: []astisub.LineItem{
						{
							Text: "Red text",
							InlineStyle: &astisub.StyleAttributes{
								STLColor: astisub.ColorRed,
							},
						},
					},
				},
			},
		},
		{
			StartAt: 3 * time.Second,
			EndAt:   4 * time.Second,
			Lines: []astisub.Line{
				{
					Items: []astisub.LineItem{
						{
							Text: "Green text",
							InlineStyle: &astisub.StyleAttributes{
								STLColor: astisub.ColorGreen,
							},
						},
					},
				},
			},
		},
		{
			StartAt: 5 * time.Second,
			EndAt:   6 * time.Second,
			Lines: []astisub.Line{
				{
					Items: []astisub.LineItem{
						{
							Text: "Blue text",
							InlineStyle: &astisub.StyleAttributes{
								STLColor: astisub.ColorBlue,
							},
						},
					},
				},
			},
		},
		{
			StartAt: 7 * time.Second,
			EndAt:   8 * time.Second,
			Lines: []astisub.Line{
				{
					Items: []astisub.LineItem{
						{
							Text: "Yellow text",
							InlineStyle: &astisub.StyleAttributes{
								STLColor: astisub.ColorYellow,
							},
						},
					},
				},
			},
		},
	}

	// Write to STL
	w := &bytes.Buffer{}
	err := s.WriteToSTL(w)
	assert.NoError(t, err)

	// Read back from STL
	s2, err := astisub.ReadFromSTL(bytes.NewReader(w.Bytes()), astisub.STLOptions{})
	assert.NoError(t, err)

	// Verify colors are preserved
	assert.Equal(t, 4, len(s2.Items))
	assert.Equal(t, astisub.ColorRed, s2.Items[0].Lines[0].Items[0].InlineStyle.STLColor)
	assert.Equal(t, astisub.ColorGreen, s2.Items[1].Lines[0].Items[0].InlineStyle.STLColor)
	assert.Equal(t, astisub.ColorBlue, s2.Items[2].Lines[0].Items[0].InlineStyle.STLColor)
	assert.Equal(t, astisub.ColorYellow, s2.Items[3].Lines[0].Items[0].InlineStyle.STLColor)
}

func TestSTLColorsFromWebVTT(t *testing.T) {
	// Open WebVTT file with colors
	s, err := astisub.OpenFile("./testdata/example-out-styled.vtt")
	assert.NoError(t, err)
	assert.NotNil(t, s)

	// Set metadata for STL
	s.Metadata = &astisub.Metadata{
		Framerate:              25,
		STLDisplayStandardCode: "0", // Open subtitling
	}

	// Write to STL
	w := &bytes.Buffer{}
	err = s.WriteToSTL(w)
	assert.NoError(t, err)

	// Read back from STL
	s2, err := astisub.ReadFromSTL(bytes.NewReader(w.Bytes()), astisub.STLOptions{})
	assert.NoError(t, err)

	// Verify colors are preserved through WebVTT -> STL -> STL round trip
	// Item 1: lime color (maps to STLColor in WebVTT processing)
	assert.Equal(t, 1, len(s2.Items[0].Lines))
	if len(s2.Items[0].Lines[0].Items) > 0 {
		assert.NotNil(t, s2.Items[0].Lines[0].Items[0].InlineStyle)
		assert.NotNil(t, s2.Items[0].Lines[0].Items[0].InlineStyle.STLColor, "Item 1 should have STL color")
	}

	// Item 2: magenta color
	assert.Equal(t, 1, len(s2.Items[1].Lines))
	if len(s2.Items[1].Lines[0].Items) > 0 {
		assert.NotNil(t, s2.Items[1].Lines[0].Items[0].InlineStyle)
		assert.Equal(t, astisub.ColorMagenta, s2.Items[1].Lines[0].Items[0].InlineStyle.STLColor, "Item 2 should have magenta color")
	}
}

func TestSTLColorsFromTTML(t *testing.T) {
	// Open TTML file with colors
	s, err := astisub.OpenFile("./testdata/example-in.ttml")
	assert.NoError(t, err)
	assert.NotNil(t, s)

	// Set metadata for STL
	s.Metadata = &astisub.Metadata{
		Framerate:              25,
		STLDisplayStandardCode: "0", // Open subtitling
	}

	// Write to STL
	w := &bytes.Buffer{}
	err = s.WriteToSTL(w)
	assert.NoError(t, err)

	// Read back from STL
	s2, err := astisub.ReadFromSTL(bytes.NewReader(w.Bytes()), astisub.STLOptions{})
	assert.NoError(t, err)

	// Verify colors are preserved through TTML -> STL -> STL round trip
	// Item 1: has black color in span
	assert.Equal(t, 1, len(s2.Items[0].Lines))
	if len(s2.Items[0].Lines[0].Items) > 0 {
		assert.NotNil(t, s2.Items[0].Lines[0].Items[0].InlineStyle)
		assert.Equal(t, astisub.ColorBlack, s2.Items[0].Lines[0].Items[0].InlineStyle.STLColor, "Item 1 should have black color")
	}

	// Item 2: has green color in one of the spans (across multiple lines due to <br/>)
	foundGreen := false
	for _, line := range s2.Items[1].Lines {
		for _, item := range line.Items {
			if item.InlineStyle != nil && item.InlineStyle.STLColor == astisub.ColorGreen {
				foundGreen = true
				break
			}
		}
		if foundGreen {
			break
		}
	}
	assert.True(t, foundGreen, "Item 2 should have a span with green color")
}
