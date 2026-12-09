package tui

import (
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"

	"sextant/internal/sources"
)

type yamlPalette struct {
	key     lipgloss.Style
	str     lipgloss.Style
	num     lipgloss.Style
	boolVal lipgloss.Style
	comment lipgloss.Style
	punct   lipgloss.Style
}

func newYAMLPalette(isDark bool) yamlPalette {
	ld := lipgloss.LightDark(isDark)
	return yamlPalette{
		key:     lipgloss.NewStyle().Foreground(ld(lipgloss.Color("#1D4ED8"), lipgloss.Color("#60A5FA"))).Bold(true),
		str:     lipgloss.NewStyle().Foreground(ld(lipgloss.Color("#047857"), lipgloss.Color("#34D399"))),
		num:     lipgloss.NewStyle().Foreground(ld(lipgloss.Color("#B45309"), lipgloss.Color("#FBBF24"))),
		boolVal: lipgloss.NewStyle().Foreground(ld(lipgloss.Color("#7C3AED"), lipgloss.Color("#C084FC"))).Bold(true),
		comment: lipgloss.NewStyle().Foreground(ld(lipgloss.Color("#6B7280"), lipgloss.Color("#9CA3AF"))).Italic(true),
		punct:   lipgloss.NewStyle().Foreground(ld(lipgloss.Color("#4B5563"), lipgloss.Color("#9CA3AF"))),
	}
}

// HighlightYAML sanitizes terminal escape sequences and applies linear-time ANSI syntax
// highlighting to YAML content using Lip Gloss v2 styles.
func HighlightYAML(content string, isDark bool) string {
	if content == "" {
		return ""
	}
	clean := sources.SanitizeTerminalText(content, true)
	if clean == "" {
		return ""
	}

	pal := newYAMLPalette(isDark)
	lines := strings.Split(clean, "\n")
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = highlightYAMLLine(line, pal)
	}
	return strings.Join(out, "\n")
}

func highlightYAMLLine(line string, pal yamlPalette) string {
	if line == "" {
		return ""
	}

	indentLen := 0
	for indentLen < len(line) && (line[indentLen] == ' ' || line[indentLen] == '\t') {
		indentLen++
	}
	indent := line[:indentLen]
	rest := line[indentLen:]
	if rest == "" {
		return indent
	}

	if strings.HasPrefix(rest, "#") {
		return indent + pal.comment.Render(rest)
	}
	if rest == "---" || rest == "..." || strings.HasPrefix(rest, "--- ") || strings.HasPrefix(rest, "... ") {
		return indent + pal.punct.Render(rest)
	}

	var b strings.Builder
	b.WriteString(indent)

	if strings.HasPrefix(rest, "- ") || rest == "-" {
		b.WriteString(pal.punct.Render("-"))
		if rest == "-" {
			return b.String()
		}
		b.WriteByte(' ')
		rest = rest[2:]
	}

	if key, sepAndVal, ok := splitYAMLKeyValue(rest); ok {
		b.WriteString(pal.key.Render(key))
		b.WriteString(pal.punct.Render(":"))
		b.WriteString(highlightYAMLValue(sepAndVal, pal))
		return b.String()
	}

	b.WriteString(highlightYAMLValue(rest, pal))
	return b.String()
}

// splitYAMLKeyValue splits "key: value" or "key:" without treating URLs like "https://..." as keys.
func splitYAMLKeyValue(s string) (key, rest string, ok bool) {
	if s == "" || strings.HasPrefix(s, "#") {
		return "", "", false
	}
	inSingle := false
	inDouble := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && inDouble:
			i++
		case c == '\'' && !inDouble:
			inSingle = !inSingle
		case c == '"' && !inSingle:
			inDouble = !inDouble
		case c == ':' && !inSingle && !inDouble:
			if i == 0 {
				return "", "", false
			}
			if i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t' {
				return s[:i], s[i+1:], true
			}
		}
	}
	return "", "", false
}

func highlightYAMLValue(s string, pal yamlPalette) string {
	if s == "" {
		return ""
	}
	leadLen := 0
	for leadLen < len(s) && (s[leadLen] == ' ' || s[leadLen] == '\t') {
		leadLen++
	}
	lead := s[:leadLen]
	body := s[leadLen:]
	if body == "" {
		return lead
	}

	valPart, commentPart := splitInlineComment(body)
	var b strings.Builder
	b.WriteString(lead)
	if valPart != "" {
		b.WriteString(styleYAMLScalar(valPart, pal))
	}
	if commentPart != "" {
		b.WriteString(pal.comment.Render(commentPart))
	}
	return b.String()
}

func splitInlineComment(s string) (val, comment string) {
	inSingle := false
	inDouble := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && inDouble:
			i++
		case c == '\'' && !inDouble:
			inSingle = !inSingle
		case c == '"' && !inSingle:
			inDouble = !inDouble
		case c == '#' && !inSingle && !inDouble:
			if i == 0 || s[i-1] == ' ' || s[i-1] == '\t' {
				return s[:i], s[i:]
			}
		}
	}
	return s, ""
}

func styleYAMLScalar(s string, pal yamlPalette) string {
	trimmed := strings.TrimRight(s, " \t")
	trail := s[len(trimmed):]
	if trimmed == "" {
		return s
	}

	switch {
	case (strings.HasPrefix(trimmed, `"`) && strings.HasSuffix(trimmed, `"`) && len(trimmed) >= 2) ||
		(strings.HasPrefix(trimmed, `'`) && strings.HasSuffix(trimmed, `'`) && len(trimmed) >= 2):
		return pal.str.Render(trimmed) + trail
	case trimmed == "true" || trimmed == "false" || trimmed == "null" || trimmed == "~":
		return pal.boolVal.Render(trimmed) + trail
	case isYAMLNumber(trimmed):
		return pal.num.Render(trimmed) + trail
	case trimmed == "{}" || trimmed == "[]" || trimmed == "|" || trimmed == ">" || trimmed == "|-" || trimmed == ">-":
		return pal.punct.Render(trimmed) + trail
	default:
		return pal.str.Render(trimmed) + trail
	}
}

func isYAMLNumber(s string) bool {
	if _, err := strconv.ParseInt(s, 10, 64); err == nil {
		return true
	}
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return !strings.EqualFold(s, "nan") && !strings.EqualFold(s, "inf") &&
			!strings.EqualFold(s, "+inf") && !strings.EqualFold(s, "-inf") &&
			!strings.EqualFold(s, "infinity")
	}
	return false
}
