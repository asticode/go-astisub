package astisub

import (
	"errors"
	"fmt"
	"io"
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// https://www.w3.org/TR/webvtt1/

// Constants
const (
	webvttBlockNameComment        = "comment"
	webvttBlockNameRegion         = "region"
	webvttBlockNameStyle          = "style"
	webvttBlockNameText           = "text"
	webvttDefaultStyleID          = "astisub-webvtt-default-style-id"
	webvttTimeBoundariesSeparator = "-->"
	webvttTimestampMapHeader      = "X-TIMESTAMP-MAP"
)

// Vars
var (
	bytesWebVTTItalicEndTag            = []byte("</i>")
	bytesWebVTTItalicStartTag          = []byte("<i>")
	bytesWebVTTTimeBoundariesSeparator = []byte(" " + webvttTimeBoundariesSeparator + " ")
	webVTTRegexpInlineTimestamp        = regexp.MustCompile(`<((?:\d{2,}:)?\d{2}:\d{2}\.\d{3})>`)
	webVTTRegexpTag                    = regexp.MustCompile(`(</*\s*([^\.\s]+)(\.[^\s/]*)*\s*([^/]*)\s*/*>)`)
)

type WebVTTPosition struct {
	XPosition string
	Alignment string
}

// newWebVTTPosition creates a new WebVTTPosition from a string.
// The string can be in the format "XPosition,Alignment" or just "XPosition".
func newWebVTTPosition(s string) *WebVTTPosition {
	if s == "" {
		return nil
	}

	parts := strings.Split(s, ",")
	if len(parts) != 2 {
		return &WebVTTPosition{XPosition: strings.TrimSpace(s)}
	}

	return &WebVTTPosition{
		XPosition: strings.TrimSpace(parts[0]),
		Alignment: strings.TrimSpace(parts[1]),
	}
}

func (p *WebVTTPosition) String() string {
	if p == nil {
		return ""
	}
	if p.Alignment != "" {
		return fmt.Sprintf("%s,%s", p.XPosition, p.Alignment)
	}
	return p.XPosition
}

// parseDurationWebVTT parses a .vtt duration
func parseDurationWebVTT(i string) (time.Duration, error) {
	return parseDuration(i, ".", 3)
}

// WebVTTTimestampMap is a structure for storing timestamps for WEBVTT's
// X-TIMESTAMP-MAP feature commonly used for syncing cue times with
// MPEG-TS streams.
type WebVTTTimestampMap struct {
	Local  time.Duration
	MpegTS int64
}

// Offset calculates and returns the time offset described by the
// timestamp map.
func (t *WebVTTTimestampMap) Offset() time.Duration {
	if t == nil {
		return 0
	}
	return time.Duration(t.MpegTS)*time.Second/90000 - t.Local
}

// String implements Stringer interface for TimestampMap, returning
// the fully formatted header string for the instance.
func (t *WebVTTTimestampMap) String() string {
	mpegts := fmt.Sprintf("MPEGTS:%d", t.MpegTS)
	local := fmt.Sprintf("LOCAL:%s", formatDurationWebVTT(t.Local))
	return fmt.Sprintf("%s=%s,%s", webvttTimestampMapHeader, local, mpegts)
}

// https://tools.ietf.org/html/rfc8216#section-3.5
// Eg., `X-TIMESTAMP-MAP=LOCAL:00:00:00.000,MPEGTS:900000` => 10s
//
//	`X-TIMESTAMP-MAP=LOCAL:00:00:00.000,MPEGTS:180000` => 2s
func parseWebVTTTimestampMap(line string) (timestampMap *WebVTTTimestampMap, err error) {
	splits := strings.Split(line, "=")
	if len(splits) <= 1 {
		err = fmt.Errorf("astisub: invalid X-TIMESTAMP-MAP, no '=' found")
		return
	}
	right := splits[1]

	var local time.Duration
	var mpegts int64
	for _, split := range strings.Split(right, ",") {
		splits := strings.SplitN(split, ":", 2)
		if len(splits) <= 1 {
			err = fmt.Errorf("astisub: invalid X-TIMESTAMP-MAP, part %q didn't contain ':'", right)
			return
		}

		switch strings.ToLower(strings.TrimSpace(splits[0])) {
		case "local":
			local, err = parseDurationWebVTT(splits[1])
			if err != nil {
				err = fmt.Errorf("astisub: parsing webvtt duration failed: %w", err)
				return
			}
		case "mpegts":
			mpegts, err = strconv.ParseInt(splits[1], 10, 0)
			if err != nil {
				err = fmt.Errorf("astisub: parsing int %s failed: %w", splits[1], err)
				return
			}
		}
	}

	timestampMap = &WebVTTTimestampMap{
		Local:  local,
		MpegTS: mpegts,
	}
	return
}

// parseTimeBoundariesLineWebVTT parses a line holding time boundaries. ok is false
// when the line is not a valid time boundaries line (e.g. a malformed timing line
// or the cue text "A --> B"), in which case it is not the start of a cue.
func parseTimeBoundariesLineWebVTT(line string) (startAt, endAt time.Duration, ok bool) {
	// Split on the separator
	left := strings.Split(line, webvttTimeBoundariesSeparator)
	if len(left) < 2 {
		return
	}

	// Split on space to get the end time, the remaining is the cue settings
	right := strings.Fields(left[1])
	if len(right) == 0 {
		return
	}

	// Parse time boundaries
	var err error
	if startAt, err = parseDurationWebVTT(left[0]); err != nil {
		return
	}
	if endAt, err = parseDurationWebVTT(right[0]); err != nil {
		return
	}
	ok = true
	return
}

// ReadFromWebVTT parses a .vtt content
// TODO Tags (u, i, b)
// TODO Class
func ReadFromWebVTT(i io.Reader) (o *Subtitles, err error) {
	// Init
	o = NewSubtitles()
	var scanner = newScanner(i)

	var line string
	var lineNum int

	// Skip the header
	for scanner.Scan() {
		lineNum++
		line = scanner.Text()
		line = strings.TrimPrefix(line, string(BytesBOM))
		if !utf8.ValidString(line) {
			err = fmt.Errorf("astisub: line %d is not valid utf-8", lineNum)
			return
		}
		if fs := strings.Fields(line); len(fs) > 0 && fs[0] == "WEBVTT" {
			break
		}
	}

	// Scan
	var item = &Item{}
	var blockName string
	var comments []string
	var index int
	var sa = &StyleAttributes{}
	var currentRegion *Region

	for scanner.Scan() {
		// Fetch line
		line = strings.TrimSpace(scanner.Text())
		lineNum++
		if !utf8.ValidString(line) {
			err = fmt.Errorf("astisub: line %d is not valid utf-8", lineNum)
			return
		}

		// When inside a cue's text, a line that looks like a block header
		// (NOTE/REGION/STYLE/X-TIMESTAMP-MAP) is literal cue text, not a new
		// block, so the guarded cases below skip themselves while inCue.
		inCue := blockName == webvttBlockNameText

		// Comment
		if strings.HasPrefix(line, "NOTE ") && !inCue {
			blockName = webvttBlockNameComment
			comments = append(comments, strings.TrimPrefix(line, "NOTE "))
		} else if len(line) == 0 {
			// Empty line
			// A line of only spaces before a cue's text does not end the cue: YouTube's captions start with one
			if inCue && len(scanner.Text()) > 0 && len(item.Lines) == 0 {
				continue
			}

			// If we were parsing a REGION block, finalize it
			if blockName == webvttBlockNameRegion && currentRegion != nil && currentRegion.ID != "" {
				currentRegion.InlineStyle.propagateWebVTTAttributes()
				o.Regions[currentRegion.ID] = currentRegion
				currentRegion = nil
			}

			// Reset block name, if we are not in the middle of CSS.
			// If we are in STYLE block and the CSS is empty or we meet the right brace at the end of last line,
			// then we are not in CSS and can switch to parse next WebVTT block.
			if blockName != webvttBlockNameStyle || sa == nil ||
				len(sa.WebVTTStyles) == 0 ||
				strings.HasSuffix(sa.WebVTTStyles[len(sa.WebVTTStyles)-1], "}") {
				blockName = ""
			}

			// Reset WebVTTTags
			sa.WebVTTTags = []WebVTTTag{}

		} else if line == "REGION" && !inCue {
			// New REGION block format (W3C spec compliant)
			blockName = webvttBlockNameRegion
			currentRegion = &Region{InlineStyle: &StyleAttributes{}}

		} else if strings.HasPrefix(line, "Region: ") && !inCue {
			// Old Region: format (backward compatibility)
			// Add region styles
			var r = &Region{InlineStyle: &StyleAttributes{}}
			for _, part := range strings.Split(strings.TrimPrefix(line, "Region: "), " ") {
				// Split on "="
				var split = strings.Split(part, "=")
				if len(split) <= 1 {
					err = fmt.Errorf("astisub: line %d: Invalid region style %s", lineNum, part)
					return
				}

				// Switch on key
				switch split[0] {
				case "id":
					r.ID = split[1]
				case "lines":
					if r.InlineStyle.WebVTTLines, err = strconv.Atoi(split[1]); err != nil {
						err = fmt.Errorf("atoi of %s failed: %w", split[1], err)
						return
					}
				case "regionanchor":
					r.InlineStyle.WebVTTRegionAnchor = split[1]
				case "scroll":
					r.InlineStyle.WebVTTScroll = split[1]
				case "viewportanchor":
					r.InlineStyle.WebVTTViewportAnchor = split[1]
				case "width":
					r.InlineStyle.WebVTTWidth = split[1]
				}
			}
			r.InlineStyle.propagateWebVTTAttributes()

			// Add region
			o.Regions[r.ID] = r
		} else if strings.HasPrefix(line, "STYLE") && !inCue {
			// Style
			blockName = webvttBlockNameStyle

			if _, ok := o.Styles[webvttDefaultStyleID]; !ok {
				sa = &StyleAttributes{}
				o.Styles[webvttDefaultStyleID] = &Style{
					InlineStyle: sa,
					ID:          webvttDefaultStyleID,
				}
			}

		} else if startAt, endAt, ok := parseTimeBoundariesLineWebVTT(line); ok {
			// Time boundaries
			// Set block name
			blockName = webvttBlockNameText

			// Init new item
			item = &Item{
				Comments:    comments,
				EndAt:       endAt,
				Index:       index,
				InlineStyle: &StyleAttributes{},
				StartAt:     startAt,
			}

			// Reset index
			index = 0

			// Split line on time boundaries
			var left = strings.Split(line, webvttTimeBoundariesSeparator)

			// Split line on space to get remaining of time data
			var right = strings.Fields(left[1])

			// Parse style
			if len(right) > 1 {
				// Add styles
				for index := 1; index < len(right); index++ {
					// Empty
					if right[index] == "" {
						continue
					}

					// Split line on ":"
					var split = strings.Split(right[index], ":")
					if len(split) <= 1 {
						err = fmt.Errorf("astisub: line %d: Invalid inline style '%s'", lineNum, right[index])
						return
					}

					// Switch on key
					switch split[0] {
					case "align":
						item.InlineStyle.WebVTTAlign = split[1]
					case "line":
						item.InlineStyle.WebVTTLine = split[1]
					case "position":
						item.InlineStyle.WebVTTPosition = newWebVTTPosition(split[1])
					case "region":
						if _, ok := o.Regions[split[1]]; !ok {
							err = fmt.Errorf("astisub: line %d: Unknown region %s", lineNum, split[1])
							return
						}
						item.Region = o.Regions[split[1]]
					case "size":
						item.InlineStyle.WebVTTSize = split[1]
					case "vertical":
						item.InlineStyle.WebVTTVertical = split[1]
					}
				}
			}
			item.InlineStyle.propagateWebVTTAttributes()

			// Reset comments
			comments = []string{}

			// Append item
			o.Items = append(o.Items, item)

		} else if strings.HasPrefix(line, webvttTimestampMapHeader) && !inCue {
			if len(item.Lines) > 0 {
				err = errors.New("astisub: found timestamp map after processing subtitle items")
				return
			}

			var timestampMap *WebVTTTimestampMap
			timestampMap, err = parseWebVTTTimestampMap(line)
			if err != nil {
				err = fmt.Errorf("astisub: parsing webvtt timestamp map failed: %w", err)
				return
			}
			if o.Metadata == nil {
				o.Metadata = new(Metadata)
			}
			o.Metadata.WebVTTTimestampMap = timestampMap

		} else {
			// Text
			// Switch on block name
			switch blockName {
			case webvttBlockNameComment:
				comments = append(comments, line)
			case webvttBlockNameRegion:
				// Parse REGION block settings: one or more name:value pairs
				// separated by spaces, on one or several lines
				if currentRegion != nil {
					for _, setting := range strings.Fields(line) {
						key, value, found := strings.Cut(setting, ":")
						if !found {
							continue
						}

						switch key {
						case "id":
							currentRegion.ID = value
						case "lines":
							if currentRegion.InlineStyle.WebVTTLines, err = strconv.Atoi(value); err != nil {
								err = fmt.Errorf("atoi of %s failed: %w", value, err)
								return
							}
						case "regionanchor":
							currentRegion.InlineStyle.WebVTTRegionAnchor = value
						case "scroll":
							currentRegion.InlineStyle.WebVTTScroll = value
						case "viewportanchor":
							currentRegion.InlineStyle.WebVTTViewportAnchor = value
						case "width":
							currentRegion.InlineStyle.WebVTTWidth = value
						}
					}
				}
			case webvttBlockNameStyle:
				sa.WebVTTStyles = append(sa.WebVTTStyles, line)
			case webvttBlockNameText:
				// Parse line
				if l := parseTextWebVTT(line, sa); len(l.Items) > 0 {
					item.Lines = append(item.Lines, l)
				}
			default:
				// This is the ID
				index, _ = strconv.Atoi(line)
			}
		}
	}

	// Check scanner error
	if err = scanner.Err(); err != nil {
		err = fmt.Errorf("astisub: scanning failed: %w", err)
		return
	}
	return
}

// parseTextWebVTT parses the input line to fill the Line
func parseTextWebVTT(i string, sa *StyleAttributes) (o Line) {
	// Create tokenizer
	tr := html.NewTokenizer(strings.NewReader(i))

	// Loop
	var startAt time.Duration
	for {
		// Get next tag
		t := tr.Next()
		// Process error
		if err := tr.Err(); err != nil {
			break
		}

		switch t {
		case html.EndTagToken:
			if matches := webVTTRegexpTag.FindStringSubmatch(string(tr.Raw())); len(matches) > 2 {
				sa.closeWebVTTTag(matches[2])
			}
		case html.StartTagToken:
			if matches := webVTTRegexpTag.FindStringSubmatch(string(tr.Raw())); len(matches) > 4 {
				tagName := matches[2]

				var classes []string
				if matches[3] != "" {
					classes = strings.Split(strings.Trim(matches[3], "."), ".")
				}

				annotation := ""
				if matches[4] != "" {
					annotation = strings.TrimSpace(matches[4])
				}

				if tagName == "v" {
					if o.VoiceName == "" {
						// Only get voicename of the first <v> appears in the line
						o.VoiceName = annotation
					} else {
						// TODO: do something with other <v> instead of ignoring
						log.Printf("astisub: found another voice name %q in %q. Ignore", annotation, i)
					}
					continue
				}

				// Push the tag to stack
				sa.WebVTTTags = append(sa.WebVTTTags, WebVTTTag{
					Name:       tagName,
					Classes:    classes,
					Annotation: annotation,
				})
			}

		case html.TextToken:
			// Get style attribute
			var styleAttributes *StyleAttributes
			if len(sa.WebVTTTags) > 0 {
				tags := make([]WebVTTTag, len(sa.WebVTTTags))
				copy(tags, sa.WebVTTTags)
				styleAttributes = &StyleAttributes{
					WebVTTTags: tags,
				}
				styleAttributes.propagateWebVTTAttributes()
			}

			// Append items
			var items []LineItem
			items, startAt = parseTextWebVTTTextToken(styleAttributes, startAt, string(tr.Raw()))
			o.Items = append(o.Items, items...)
		}
	}
	return
}

// closeWebVTTTag removes the tag closed by an end tag from the stack, and the tags inside it.
// As in the WebVTT spec, an end tag is ignored if another tag has to be closed first. That's not the case of <rt>,
// since </rt> can be omitted before </ruby>, and of tags that are not in the spec.
func (sa *StyleAttributes) closeWebVTTTag(name string) {
	for i := len(sa.WebVTTTags) - 1; i >= 0; i-- {
		switch sa.WebVTTTags[i].Name {
		case name:
			sa.WebVTTTags = sa.WebVTTTags[:i]
			return
		case "b", "c", "i", "lang", "ruby", "u":
			return
		}
	}
}

// parseTextWebVTTTextToken parses a text token. startAt is the inline timestamp right before the token, if any,
// and nextStartAt the one right after it.
func parseTextWebVTTTextToken(sa *StyleAttributes, startAt time.Duration, line string) (ret []LineItem, nextStartAt time.Duration) {
	// split the line by inline timestamps
	indexes := webVTTRegexpInlineTimestamp.FindAllStringSubmatchIndex(line, -1)

	if len(indexes) == 0 {
		return []LineItem{{
			InlineStyle: sa,
			StartAt:     startAt,
			Text:        unescapeHTML(line),
		}}, 0
	}

	// get the text before the first timestamp
	if s := line[:indexes[0][0]]; strings.TrimSpace(s) != "" {
		ret = append(ret, LineItem{
			InlineStyle: sa,
			StartAt:     startAt,
			Text:        unescapeHTML(s),
		})
	}

	for i, match := range indexes {
		// get the text between the timestamps
		endIndex := len(line)
		if i+1 < len(indexes) {
			endIndex = indexes[i+1][0]
		}
		s := line[match[1]:endIndex]

		// Parse timestamp
		t, err := parseDurationWebVTT(line[match[2]:match[3]])
		if err != nil {
			log.Printf("astisub: parsing webvtt duration %s failed, ignoring: %v", line[match[2]:match[3]], err)
		}

		// No text, the timestamp may be followed by a tag
		if strings.TrimSpace(s) == "" {
			nextStartAt = t
			continue
		}
		nextStartAt = 0

		ret = append(ret, LineItem{
			InlineStyle: sa,
			StartAt:     t,
			Text:        unescapeHTML(s),
		})
	}

	return
}

// formatDurationWebVTT formats a .vtt duration
func formatDurationWebVTT(i time.Duration) string {
	return formatDuration(i, ".", 3)
}

// WriteToWebVTT writes subtitles in .vtt format
func (s Subtitles) WriteToWebVTT(o io.Writer) (err error) {
	// Do not write anything if no subtitles
	if len(s.Items) == 0 {
		err = ErrNoSubtitlesToWrite
		return
	}

	// Add header
	var c []byte
	c = append(c, []byte("WEBVTT")...)

	// Write X-TIMESTAMP-MAP if set
	if s.Metadata != nil {
		webVTTTimestampMap := s.Metadata.WebVTTTimestampMap
		if webVTTTimestampMap != nil {
			c = append(c, []byte("\n")...)
			c = append(c, []byte(webVTTTimestampMap.String())...)
		}
	}
	c = append(c, []byte("\n\n")...)

	var style []string
	for _, s := range s.Styles {
		if s.InlineStyle != nil {
			style = append(style, s.InlineStyle.WebVTTStyles...)
		}
	}

	if len(style) > 0 {
		c = append(c, []byte(fmt.Sprintf("STYLE\n%s\n\n", strings.Join(style, "\n")))...)
	}

	// Add regions
	var k []string
	for _, region := range s.Regions {
		k = append(k, region.ID)
	}

	sort.Strings(k)
	for _, id := range k {
		// W3C WebVTT Spec: REGION blocks use multi-line format with colon-separated settings
		c = append(c, []byte("REGION")...)
		c = append(c, bytesLineSeparator...)
		c = append(c, []byte("id:"+s.Regions[id].ID)...)
		c = append(c, bytesLineSeparator...)

		if s.Regions[id].InlineStyle.WebVTTWidth != "" {
			c = append(c, []byte("width:"+s.Regions[id].InlineStyle.WebVTTWidth)...)
			c = append(c, bytesLineSeparator...)
		} else if s.Regions[id].Style != nil && s.Regions[id].Style.InlineStyle != nil && s.Regions[id].Style.InlineStyle.WebVTTWidth != "" {
			c = append(c, []byte("width:"+s.Regions[id].Style.InlineStyle.WebVTTWidth)...)
			c = append(c, bytesLineSeparator...)
		}

		if s.Regions[id].InlineStyle.WebVTTLines != 0 {
			c = append(c, []byte("lines:"+strconv.Itoa(s.Regions[id].InlineStyle.WebVTTLines))...)
			c = append(c, bytesLineSeparator...)
		} else if s.Regions[id].Style != nil && s.Regions[id].Style.InlineStyle != nil && s.Regions[id].Style.InlineStyle.WebVTTLines != 0 {
			c = append(c, []byte("lines:"+strconv.Itoa(s.Regions[id].Style.InlineStyle.WebVTTLines))...)
			c = append(c, bytesLineSeparator...)
		}

		if s.Regions[id].InlineStyle.WebVTTViewportAnchor != "" {
			c = append(c, []byte("viewportanchor:"+s.Regions[id].InlineStyle.WebVTTViewportAnchor)...)
			c = append(c, bytesLineSeparator...)
		} else if s.Regions[id].Style != nil && s.Regions[id].Style.InlineStyle != nil && s.Regions[id].Style.InlineStyle.WebVTTViewportAnchor != "" {
			c = append(c, []byte("viewportanchor:"+s.Regions[id].Style.InlineStyle.WebVTTViewportAnchor)...)
			c = append(c, bytesLineSeparator...)
		}

		if s.Regions[id].InlineStyle.WebVTTRegionAnchor != "" {
			c = append(c, []byte("regionanchor:"+s.Regions[id].InlineStyle.WebVTTRegionAnchor)...)
			c = append(c, bytesLineSeparator...)
		} else if s.Regions[id].Style != nil && s.Regions[id].Style.InlineStyle != nil && s.Regions[id].Style.InlineStyle.WebVTTRegionAnchor != "" {
			c = append(c, []byte("regionanchor:"+s.Regions[id].Style.InlineStyle.WebVTTRegionAnchor)...)
			c = append(c, bytesLineSeparator...)
		}

		if s.Regions[id].InlineStyle.WebVTTScroll != "" {
			c = append(c, []byte("scroll:"+s.Regions[id].InlineStyle.WebVTTScroll)...)
			c = append(c, bytesLineSeparator...)
		} else if s.Regions[id].Style != nil && s.Regions[id].Style.InlineStyle != nil && s.Regions[id].Style.InlineStyle.WebVTTScroll != "" {
			c = append(c, []byte("scroll:"+s.Regions[id].Style.InlineStyle.WebVTTScroll)...)
			c = append(c, bytesLineSeparator...)
		}

		// Add blank line after each REGION block
		c = append(c, bytesLineSeparator...)
	}

	// Loop through subtitles
	for index, item := range s.Items {
		// Add comments
		if len(item.Comments) > 0 {
			c = append(c, []byte("NOTE ")...)
			for _, comment := range item.Comments {
				c = append(c, []byte(comment)...)
				c = append(c, bytesLineSeparator...)
			}
			c = append(c, bytesLineSeparator...)
		}

		// Add time boundaries
		c = append(c, []byte(strconv.Itoa(index+1))...)
		c = append(c, bytesLineSeparator...)
		c = append(c, []byte(formatDurationWebVTT(item.StartAt))...)
		c = append(c, bytesWebVTTTimeBoundariesSeparator...)
		c = append(c, []byte(formatDurationWebVTT(item.EndAt))...)

		// Add styles
		if item.InlineStyle != nil {
			if item.InlineStyle.WebVTTAlign != "" {
				c = append(c, bytesSpace...)
				c = append(c, []byte("align:"+item.InlineStyle.WebVTTAlign)...)
			} else if item.Style != nil && item.Style.InlineStyle != nil && item.Style.InlineStyle.WebVTTAlign != "" {
				c = append(c, bytesSpace...)
				c = append(c, []byte("align:"+item.Style.InlineStyle.WebVTTAlign)...)
			}
			if item.InlineStyle.WebVTTLine != "" {
				c = append(c, bytesSpace...)
				c = append(c, []byte("line:"+item.InlineStyle.WebVTTLine)...)
			} else if item.Style != nil && item.Style.InlineStyle != nil && item.Style.InlineStyle.WebVTTLine != "" {
				c = append(c, bytesSpace...)
				c = append(c, []byte("line:"+item.Style.InlineStyle.WebVTTLine)...)
			}
			if item.InlineStyle.WebVTTPosition != nil {
				c = append(c, bytesSpace...)
				c = append(c, []byte("position:"+item.InlineStyle.WebVTTPosition.String())...)
			} else if item.Style != nil && item.Style.InlineStyle != nil && item.Style.InlineStyle.WebVTTPosition != nil {
				c = append(c, bytesSpace...)
				c = append(c, []byte("position:"+item.Style.InlineStyle.WebVTTPosition.String())...)
			}
			if item.Region != nil {
				c = append(c, bytesSpace...)
				c = append(c, []byte("region:"+item.Region.ID)...)
			}
			if item.InlineStyle.WebVTTSize != "" {
				c = append(c, bytesSpace...)
				c = append(c, []byte("size:"+item.InlineStyle.WebVTTSize)...)
			} else if item.Style != nil && item.Style.InlineStyle != nil && item.Style.InlineStyle.WebVTTSize != "" {
				c = append(c, bytesSpace...)
				c = append(c, []byte("size:"+item.Style.InlineStyle.WebVTTSize)...)
			}
			if item.InlineStyle.WebVTTVertical != "" {
				c = append(c, bytesSpace...)
				c = append(c, []byte("vertical:"+item.InlineStyle.WebVTTVertical)...)
			} else if item.Style != nil && item.Style.InlineStyle != nil && item.Style.InlineStyle.WebVTTVertical != "" {
				c = append(c, bytesSpace...)
				c = append(c, []byte("vertical:"+item.Style.InlineStyle.WebVTTVertical)...)
			}
		}

		// Add new line
		c = append(c, bytesLineSeparator...)

		// Loop through lines
		for _, l := range item.Lines {
			c = append(c, l.webVTTBytes()...)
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

func (l Line) webVTTBytes() (c []byte) {
	if l.VoiceName != "" {
		c = append(c, []byte("<v "+l.VoiceName+">")...)
	}
	for idx := 0; idx < len(l.Items); idx++ {
		var previous, next *LineItem
		if idx > 0 {
			previous = &l.Items[idx-1]
		}
		if idx < len(l.Items)-1 {
			next = &l.Items[idx+1]
		}
		c = append(c, l.Items[idx].webVTTBytes(previous, next)...)
	}
	c = append(c, bytesLineSeparator...)
	return
}

func (li LineItem) webVTTBytes(previous, next *LineItem) (c []byte) {
	// Add timestamp
	if li.StartAt > 0 {
		c = append(c, []byte("<"+formatDurationWebVTT(li.StartAt)+">")...)
	}

	// Add start tags, except the ones the previous item left open
	tags := li.webVTTTags()
	for _, tag := range tags[li.sharedWebVTTTags(previous):] {
		c = append(c, []byte(tag.startTag())...)
	}

	// Add text
	c = append(c, []byte(escapeHTML(li.Text))...)

	// Add end tags, except the ones the next item needs
	tags = tags[li.sharedWebVTTTags(next):]
	for i := len(tags) - 1; i >= 0; i-- {
		c = append(c, []byte(tags[i].endTag())...)
	}
	return
}

// webVTTTags returns the tags to write around the text, starting with the outermost one
func (li LineItem) webVTTTags() (tags []WebVTTTag) {
	if li.InlineStyle == nil {
		return
	}

	// Check if we have WebVTT color tags
	var hasColorTags bool
	for _, tag := range li.InlineStyle.WebVTTTags {
		if tag.Name == "c" {
			hasColorTags = true
			break
		}
	}

	// Only use TTMLColor if we don't have WebVTT color tags
	if !hasColorTags && li.InlineStyle.TTMLColor != nil {
		if color := li.InlineStyle.TTMLColor.WebVTTString(); color != "" {
			tags = append(tags, WebVTTTag{Name: "c", Classes: []string{color}})
		}
	}
	return append(tags, li.InlineStyle.WebVTTTags...)
}

// sharedWebVTTTags returns the number of outermost tags the item shares with another one.
// Only those can stay open between 2 neighbours, otherwise tags overlap.
func (li LineItem) sharedWebVTTTags(other *LineItem) (n int) {
	if other == nil {
		return
	}
	a, b := li.webVTTTags(), other.webVTTTags()
	for n < len(a) && n < len(b) && a[n].startTag() == b[n].startTag() {
		n++
	}
	return
}
