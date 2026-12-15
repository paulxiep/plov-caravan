package caravan

import "testing"

func TestDiagnosticAliases(t *testing.T) {
	d := Diagnostics{{Severity: SeverityWarning}}
	if d.HasErrors() {
		t.Error("a warning is not an error")
	}
	d = append(d, Diagnostic{Severity: SeverityError})
	if !d.HasErrors() {
		t.Error("an error was not seen")
	}
	if SeverityError != 1 || SeverityWarning != 2 {
		t.Error("severity values changed")
	}
}
