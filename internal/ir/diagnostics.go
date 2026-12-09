package ir

import "fmt"

// Severity classifies the impact of a translation diagnostic.
type Severity string

const (
	SeverityInfo    Severity = "info"
	SeverityWarning Severity = "warning"
	SeverityLossy   Severity = "lossy"
	SeverityError   Severity = "error"
)

// Diagnostic captures a mapping note, lossy conversion warning, or validation error.
type Diagnostic struct {
	Severity   Severity `json:"severity" yaml:"severity"`
	Code       string   `json:"code" yaml:"code"`
	Field      string   `json:"field,omitempty" yaml:"field,omitempty"`
	Message    string   `json:"message" yaml:"message"`
	Suggestion string   `json:"suggestion,omitempty" yaml:"suggestion,omitempty"`
}

// String formats a diagnostic as a single human-readable line.
func (d Diagnostic) String() string {
	loc := ""
	if d.Field != "" {
		loc = " (" + d.Field + ")"
	}
	msg := fmt.Sprintf("[%s] %s%s: %s", d.Severity, d.Code, loc, d.Message)
	if d.Suggestion != "" {
		msg += " -> " + d.Suggestion
	}
	return msg
}

// Diagnostics is an ordered collection of translation diagnostics.
type Diagnostics []Diagnostic

// Add appends a new diagnostic entry.
func (d *Diagnostics) Add(sev Severity, code, field, msg, suggestion string) {
	*d = append(*d, Diagnostic{
		Severity:   sev,
		Code:       code,
		Field:      field,
		Message:    msg,
		Suggestion: suggestion,
	})
}

// HasErrors returns true when at least one error-level diagnostic is present.
func (d Diagnostics) HasErrors() bool {
	for _, item := range d {
		if item.Severity == SeverityError {
			return true
		}
	}
	return false
}

// HasWarnings returns true when any warning, lossy, or error diagnostic is present.
func (d Diagnostics) HasWarnings() bool {
	for _, item := range d {
		if item.Severity == SeverityWarning || item.Severity == SeverityLossy || item.Severity == SeverityError {
			return true
		}
	}
	return false
}

// BySeverity returns all diagnostics matching the requested severity.
func (d Diagnostics) BySeverity(sev Severity) []Diagnostic {
	var out []Diagnostic
	for _, item := range d {
		if item.Severity == sev {
			out = append(out, item)
		}
	}
	return out
}
