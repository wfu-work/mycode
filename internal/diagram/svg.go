package diagram

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	reSVGOpen     = regexp.MustCompile(`(?is)<svg\b[^>]*>`)
	reSVGClose    = regexp.MustCompile(`(?is)</svg\s*>`)
	reSVGScript   = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script\s*>`)
	reSVGAttrW    = regexp.MustCompile(`(?i)\bwidth\s*=\s*["']([^"']+)["']`)
	reSVGAttrH    = regexp.MustCompile(`(?i)\bheight\s*=\s*["']([^"']+)["']`)
	reSVGViewBox  = regexp.MustCompile(`(?i)\bviewBox\s*=\s*["']([^"']+)["']`)
	reSVGXmlns    = regexp.MustCompile(`(?i)\bxmlns\s*=`)
	reSVGNumToken = regexp.MustCompile(`[-+]?(?:\d+\.?\d*|\.\d+)`)
)

// NormalizeSVG extracts and normalizes an SVG document from a fenced svg code
// block or raw HTML block so MyGo's ui.ParseSVG can render it reliably with
// positive intrinsic dimensions.
func NormalizeSVG(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	openLoc := reSVGOpen.FindStringIndex(trimmed)
	if openLoc == nil {
		return "", false
	}
	closeMatches := reSVGClose.FindAllStringIndex(trimmed[openLoc[0]:], -1)
	if len(closeMatches) == 0 {
		return "", false
	}
	end := openLoc[0] + closeMatches[len(closeMatches)-1][1]
	doc := trimmed[openLoc[0]:end]
	doc = reSVGScript.ReplaceAllString(doc, "")

	openTagEnd := strings.IndexByte(doc, '>')
	if openTagEnd < 0 {
		return "", false
	}
	openTag := doc[:openTagEnd+1]
	rest := doc[openTagEnd+1:]

	var extra strings.Builder
	if !reSVGXmlns.MatchString(openTag) {
		extra.WriteString(` xmlns="http://www.w3.org/2000/svg"`)
	}

	vbW, vbH := parseSVGViewBoxSize(openTag)
	wVal, hasW := parseSVGDimAttr(openTag, reSVGAttrW)
	hVal, hasH := parseSVGDimAttr(openTag, reSVGAttrH)

	if !hasW || !hasH {
		// Derive missing numeric dimensions from viewBox so ui.ParseSVG gets
		// positive intrinsic bounds (percentage widths like "100%" have no
		// intrinsic pixel size for ui.Image).
		if vbW > 0 && vbH > 0 {
			if !hasW {
				wVal = vbW
			}
			if !hasH {
				hVal = vbH
			}
		} else {
			if !hasW {
				wVal = 480
			}
			if !hasH {
				hVal = 300
			}
		}
		if reSVGAttrW.MatchString(openTag) {
			openTag = reSVGAttrW.ReplaceAllString(openTag, fmt.Sprintf(`width="%s"`, fmtFloat(wVal)))
		} else {
			fmt.Fprintf(&extra, ` width="%s"`, fmtFloat(wVal))
		}
		if reSVGAttrH.MatchString(openTag) {
			openTag = reSVGAttrH.ReplaceAllString(openTag, fmt.Sprintf(`height="%s"`, fmtFloat(hVal)))
		} else {
			fmt.Fprintf(&extra, ` height="%s"`, fmtFloat(hVal))
		}
		if !reSVGViewBox.MatchString(openTag) && vbW == 0 && vbH == 0 {
			fmt.Fprintf(&extra, ` viewBox="0 0 %s %s"`, fmtFloat(wVal), fmtFloat(hVal))
		}
	}

	if extra.Len() > 0 {
		if strings.HasSuffix(openTag, "/>") {
			openTag = openTag[:len(openTag)-2] + extra.String() + "/>"
		} else {
			openTag = openTag[:len(openTag)-1] + extra.String() + ">"
		}
	}
	return openTag + rest, true
}

func parseSVGViewBoxSize(tag string) (float64, float64) {
	m := reSVGViewBox.FindStringSubmatch(tag)
	if len(m) < 2 {
		return 0, 0
	}
	nums := reSVGNumToken.FindAllString(m[1], 4)
	if len(nums) != 4 {
		return 0, 0
	}
	w, errW := strconv.ParseFloat(nums[2], 64)
	h, errH := strconv.ParseFloat(nums[3], 64)
	if errW != nil || errH != nil || w <= 0 || h <= 0 {
		return 0, 0
	}
	return w, h
}

func parseSVGDimAttr(tag string, re *regexp.Regexp) (float64, bool) {
	m := re.FindStringSubmatch(tag)
	if len(m) < 2 {
		return 0, false
	}
	s := strings.TrimSpace(m[1])
	if strings.HasSuffix(s, "%") {
		return 0, false
	}
	s = strings.TrimSuffix(s, "px")
	s = strings.TrimSuffix(s, "pt")
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}
