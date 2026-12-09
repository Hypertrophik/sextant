package tui

import "charm.land/lipgloss/v2"

// Theme holds adaptive Lip Gloss v2 styles for light and dark terminals.
type Theme struct {
	IsDark      bool
	Header      lipgloss.Style
	Breadcrumb  lipgloss.Style
	Panel       lipgloss.Style
	ActivePanel lipgloss.Style
	Title       lipgloss.Style
	Subtitle    lipgloss.Style
	Muted       lipgloss.Style
	SelectedRow lipgloss.Style
	NormalRow   lipgloss.Style
	TabActive   lipgloss.Style
	TabInactive lipgloss.Style
	BadgeInfo   lipgloss.Style
	BadgeOK     lipgloss.Style
	BadgeWarn   lipgloss.Style
	BadgeErr    lipgloss.Style
	BadgeOCI    lipgloss.Style
	BadgeHelm   lipgloss.Style
	Footer      lipgloss.Style
	FooterKey   lipgloss.Style
	ErrorBox    lipgloss.Style
	ToastOK     lipgloss.Style
	ToastErr    lipgloss.Style
	HelpBox     lipgloss.Style
}

// NewTheme builds a coherent color palette adapted to light or dark terminal backgrounds.
func NewTheme(isDark bool) Theme {
	ld := lipgloss.LightDark(isDark)

	primary := ld(lipgloss.Color("#2563EB"), lipgloss.Color("#60A5FA"))
	accent := ld(lipgloss.Color("#0D9488"), lipgloss.Color("#2DD4BF"))
	text := ld(lipgloss.Color("#1F2937"), lipgloss.Color("#E5E7EB"))
	muted := ld(lipgloss.Color("#6B7280"), lipgloss.Color("#9CA3AF"))
	border := ld(lipgloss.Color("#D1D5DB"), lipgloss.Color("#374151"))
	surface := ld(lipgloss.Color("#F3F4F6"), lipgloss.Color("#1F2937"))
	selectedBg := ld(lipgloss.Color("#DBEAFE"), lipgloss.Color("#1E3A5F"))
	okColor := ld(lipgloss.Color("#047857"), lipgloss.Color("#34D399"))
	warnColor := ld(lipgloss.Color("#B45309"), lipgloss.Color("#FBBF24"))
	errColor := ld(lipgloss.Color("#DC2626"), lipgloss.Color("#F87171"))
	ociColor := ld(lipgloss.Color("#7C3AED"), lipgloss.Color("#C084FC"))

	return Theme{
		IsDark: isDark,
		Header: lipgloss.NewStyle().
			Bold(true).
			Foreground(primary).
			Padding(0, 1),
		Breadcrumb: lipgloss.NewStyle().
			Foreground(muted).
			Padding(0, 1),
		Panel: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(border).
			Padding(0, 1),
		ActivePanel: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(primary).
			Padding(0, 1),
		Title: lipgloss.NewStyle().
			Bold(true).
			Foreground(text),
		Subtitle: lipgloss.NewStyle().
			Bold(true).
			Foreground(accent),
		Muted: lipgloss.NewStyle().
			Foreground(muted),
		SelectedRow: lipgloss.NewStyle().
			Bold(true).
			Foreground(primary).
			Background(selectedBg).
			Padding(0, 1),
		NormalRow: lipgloss.NewStyle().
			Foreground(text).
			Padding(0, 1),
		TabActive: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(primary).
			Padding(0, 1),
		TabInactive: lipgloss.NewStyle().
			Foreground(text).
			Background(surface).
			Padding(0, 1),
		BadgeInfo: lipgloss.NewStyle().
			Bold(true).
			Foreground(primary),
		BadgeOK: lipgloss.NewStyle().
			Bold(true).
			Foreground(okColor),
		BadgeWarn: lipgloss.NewStyle().
			Bold(true).
			Foreground(warnColor),
		BadgeErr: lipgloss.NewStyle().
			Bold(true).
			Foreground(errColor),
		BadgeOCI: lipgloss.NewStyle().
			Bold(true).
			Foreground(ociColor),
		BadgeHelm: lipgloss.NewStyle().
			Bold(true).
			Foreground(accent),
		Footer: lipgloss.NewStyle().
			Foreground(muted).
			Padding(0, 1),
		FooterKey: lipgloss.NewStyle().
			Bold(true).
			Foreground(text),
		ErrorBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(errColor).
			Foreground(errColor).
			Padding(0, 1),
		ToastOK: lipgloss.NewStyle().
			Bold(true).
			Foreground(okColor).
			Padding(0, 1),
		ToastErr: lipgloss.NewStyle().
			Bold(true).
			Foreground(errColor).
			Padding(0, 1),
		HelpBox: lipgloss.NewStyle().
			Border(lipgloss.DoubleBorder()).
			BorderForeground(primary).
			Padding(1, 2),
	}
}
