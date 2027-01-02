package astisub

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// Constants
const (
	srtTimeBoundariesSeparator = "-->"
)

// Vars
var (
	bytesSRTTimeBoundariesSeparator = []byte(" " + srtTimeBoundariesSeparator + " ")
)

// parseDurationSRT parses an .srt duration
func parseDurationSRT(i string) (time.Duration, error) {
	return parseDuration(i)
}

// parseTimeBoundariesLineSRT parses a line holding time boundaries. ok is false
// when the line is not a time boundaries line (e.g. the cue text "A --> B"),
// in which case it is regular text and must not end the current cue.
func parseTimeBoundariesLineSRT(line string) (startAt, endAt time.Duration, ok bool) {
	// Split on the separator
	s1 := strings.Split(line, srtTimeBoundariesSeparator)
	if len(s1) < 2 {
		return
	}

	// We do this to eliminate extra stuff like positions which are not documented anywhere
	s2 := strings.Fields(s1[1])
	if len(s2) == 0 {
		return
	}

	// Parse time boundaries
	var err error
	if startAt, err = parseDurationSRT(s1[0]); err != nil {
		return
	}
	if endAt, err = parseDurationSRT(s2[0]); err != nil {
		return
	}
	ok = true
	return
}

// ReadFromSRT parses an .srt content
func ReadFromSRT(i io.Reader) (o *Subtitles, err error) {
	// Init
	o = NewSubtitles()
	var scanner = newScanner(i)

	// Scan
	var line string
	var lineNum int
	var s = &Item{}
	var sa = &StyleAttributes{}
	for scanner.Scan() {
		// Fetch line
		line = strings.TrimSpace(scanner.Text())
		lineNum++
		if !utf8.ValidString(line) {
			err = fmt.Errorf("astisub: line %d is not valid utf-8", lineNum)
			return
		}

		// Remove BOM header
		if lineNum == 1 {
			line = strings.TrimPrefix(line, string(BytesBOM))
		}

		// Line contains time boundaries
		if startAt, endAt, ok := parseTimeBoundariesLineSRT(line); ok {
			// Reset style attributes
			sa = &StyleAttributes{}

			// Remove last item of previous subtitle since it should be the index.
			// If the last line is empty then the item is missing an index.
			var index string
			if len(s.Lines) != 0 {
				index = s.Lines[len(s.Lines)-1].String()
				if index != "" {
					s.Lines = s.Lines[:len(s.Lines)-1]
				}
			}

			// Remove trailing empty lines
			s.removeTrailingEmptyLines()

			// Init subtitle
			s = &Item{}

			// Fetch Index
			if index != "" {
				s.Index, _ = strconv.Atoi(index)
			}

			// Set time boundaries
			s.StartAt = startAt
			s.EndAt = endAt

			// Append subtitle
			o.Items = append(o.Items, s)
		} else {
			// Add text
			if l := parseTextSrt(line, sa); len(l.Items) > 0 {
				s.Lines = append(s.Lines, l)
			}

			// Alignment applies to the whole subtitle and not only to the text
			// following it, and only its first occurrence is taken into account
			if sa.SRTPosition != 0 && s.InlineStyle == nil {
				s.InlineStyle = &StyleAttributes{SRTPosition: sa.SRTPosition}
				s.InlineStyle.propagateSRTAttributes()
			}
		}
	}

	// Check scanner error
	if err = scanner.Err(); err != nil {
		err = fmt.Errorf("astisub: scanning failed: %w", err)
		return
	}

	// Remove trailing empty lines of the last subtitle
	s.removeTrailingEmptyLines()
	return
}

// parseTextSrt parses the input line to fill the Line
func parseTextSrt(i string, sa *StyleAttributes) (o Line) {
	// special handling needed for empty line
	if strings.TrimSpace(i) == "" {
		o.Items = []LineItem{{Text: ""}}
		return
	}

	// Create tokenizer
	tr := html.NewTokenizer(strings.NewReader(i))

	// Loop
	for {
		// Get next tag
		t := tr.Next()

		// Process error
		if err := tr.Err(); err != nil {
			break
		}

		// Get unmodified text
		raw := string(tr.Raw())
		// Get current token
		token := tr.Token()

		switch t {
		case html.EndTagToken:
			// Parse italic/bold/underline
			switch token.Data {
			case "b":
				if sa.srtBoldDepth > 0 {
					sa.srtBoldDepth--
				}
				sa.SRTBold = sa.srtBoldDepth > 0
			case "i":
				if sa.srtItalicsDepth > 0 {
					sa.srtItalicsDepth--
				}
				sa.SRTItalics = sa.srtItalicsDepth > 0
			case "u":
				if sa.srtUnderlineDepth > 0 {
					sa.srtUnderlineDepth--
				}
				sa.SRTUnderline = sa.srtUnderlineDepth > 0
			case "font":
				if len(sa.srtColorStack) > 0 {
					sa.srtColorStack = sa.srtColorStack[:len(sa.srtColorStack)-1]
				}
				sa.SRTColor = nil
				if len(sa.srtColorStack) > 0 {
					sa.SRTColor = sa.srtColorStack[len(sa.srtColorStack)-1]
				}
			}
		case html.StartTagToken:
			// Parse italic/bold/underline
			switch token.Data {
			case "b":
				sa.srtBoldDepth++
				sa.SRTBold = true
			case "i":
				sa.srtItalicsDepth++
				sa.SRTItalics = true
			case "u":
				sa.srtUnderlineDepth++
				sa.SRTUnderline = true
			case "font":
				if c := htmlTokenAttribute(&token, "color"); c != nil {
					// Parse the color string into a Color struct
					sa.SRTColor = newColorFromHTMLString(*c)
				}
				sa.srtColorStack = append(sa.srtColorStack, sa.SRTColor)
			}
		case html.TextToken:
			// Override tags such as {\an8} are not part of the srt format but files
			// ripped from ass subtitles keep them, in which case they must not be
			// displayed as text. Splitting on them makes sure they only style what
			// follows them.
			for _, part := range splitSSAOverrides(raw) {
				if part.tags != nil {
					applySRTOverrideTags(sa, part.tags)
					continue
				}

				// The line is trimmed, so text that is only spaces sits between
				// two tags and must be kept: "<i>a</i> <i>b</i>" reads "a b"
				if s := strings.TrimSpace(part.text); s != "" || (part.text != "" && len(o.Items) > 0) {
					// Get style attribute
					var styleAttributes *StyleAttributes
					if sa.SRTBold || sa.SRTColor != nil || sa.SRTItalics || sa.SRTUnderline {
						styleAttributes = &StyleAttributes{
							SRTBold:      sa.SRTBold,
							SRTColor:     sa.SRTColor,
							SRTItalics:   sa.SRTItalics,
							SRTUnderline: sa.SRTUnderline,
						}
						styleAttributes.propagateSRTAttributes()
					}

					// Append item
					o.Items = append(o.Items, LineItem{
						InlineStyle: styleAttributes,
						Text:        unescapeHTML(part.text),
					})
				}
			}
		}
	}
	return
}

// formatDurationSRT formats an .srt duration
func formatDurationSRT(i time.Duration) string {
	return formatDuration(i, ",", 3)
}

// WriteToSRT writes subtitles in .srt format
func (s Subtitles) WriteToSRT(o io.Writer) (err error) {
	// Do not write anything if no subtitles
	if len(s.Items) == 0 {
		err = ErrNoSubtitlesToWrite
		return
	}

	// Add BOM header
	var c []byte
	c = append(c, BytesBOM...)

	// Loop through subtitles
	for k, v := range s.Items {
		// Add time boundaries
		c = append(c, []byte(strconv.Itoa(k+1))...)
		c = append(c, bytesLineSeparator...)
		c = append(c, []byte(formatDurationSRT(v.StartAt))...)
		c = append(c, bytesSRTTimeBoundariesSeparator...)
		c = append(c, []byte(formatDurationSRT(v.EndAt))...)
		c = append(c, bytesLineSeparator...)

		// Add alignment, as an ass override tag since srt has none of its own
		if v.InlineStyle != nil && v.InlineStyle.SRTPosition != 0 {
			c = append(c, []byte(fmt.Sprintf(`{\an%d}`, v.InlineStyle.SRTPosition))...)
		}

		// Loop through lines
		for _, l := range v.Lines {
			c = append(c, []byte(l.srtBytes())...)
		}

		// Add new line
		c = append(c, bytesLineSeparator...)
	}

	// Remove last new line
	c = c[:len(c)-1]

	// Write
	if _, err = o.Write(c); err != nil {
		err = fmt.Errorf("astisub: writing failed: %w", err)
		return
	}
	return
}

func (l Line) srtBytes() (c []byte) {
	for _, li := range l.Items {
		c = append(c, li.srtBytes()...)
	}
	c = append(c, bytesLineSeparator...)
	return
}

func (li LineItem) srtBytes() (c []byte) {
	// Get color
	var color string
	if li.InlineStyle != nil && li.InlineStyle.SRTColor != nil {
		color = li.InlineStyle.SRTColor.HTMLString()
	}

	// Get bold/italics/underline
	b := li.InlineStyle != nil && li.InlineStyle.SRTBold
	i := li.InlineStyle != nil && li.InlineStyle.SRTItalics
	u := li.InlineStyle != nil && li.InlineStyle.SRTUnderline

	// Get position
	var pos byte
	if li.InlineStyle != nil {
		pos = li.InlineStyle.SRTPosition
	}

	// Append
	if color != "" {
		c = append(c, []byte("<font color=\""+color+"\">")...)
	}
	if b {
		c = append(c, []byte("<b>")...)
	}
	if i {
		c = append(c, []byte("<i>")...)
	}
	if u {
		c = append(c, []byte("<u>")...)
	}
	if pos != 0 {
		c = append(c, []byte(fmt.Sprintf(`{\an%d}`, pos))...)
	}
	c = append(c, []byte(escapeHTML(li.Text))...)
	if u {
		c = append(c, []byte("</u>")...)
	}
	if i {
		c = append(c, []byte("</i>")...)
	}
	if b {
		c = append(c, []byte("</b>")...)
	}
	if color != "" {
		c = append(c, []byte("</font>")...)
	}
	return
}
