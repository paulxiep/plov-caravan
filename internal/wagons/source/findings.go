package source

import (
	"fmt"

	"github.com/paulxiep/caravan/internal/diag"
)

// The findings a recognizer can report. Every recognizer builds its findings
// here, so one fault reads the same in every language.

func finding(code diag.Code, at Position, message, hint string) diag.Diagnostic {
	d := diag.New(code, message)
	d.Line, d.Column, d.Hint = at.Line, at.Column, hint
	return d
}

// Reasons a file cannot be split into tokens, for Malformed.
const (
	UnclosedString  = "a string is not closed"
	UnclosedComment = "a comment is not closed"
	UnclosedBracket = "a bracket is not closed"
	UnopenedBracket = "a bracket has no opening"
)

// TooDeep is the reason for a file whose brackets nest past MaxNesting. It
// stands at the first bracket past the limit.
var TooDeep = fmt.Sprintf("brackets nest deeper than %d", MaxNesting)

// Malformed is a file that cannot be split into tokens. language is written
// for people ("Python"). It is the only thing reported about the file.
func Malformed(at Position, language, reason string) diag.Diagnostic {
	return finding(diag.WagonsSourceMalformed, at,
		fmt.Sprintf("the file cannot be read as %s: %s", language, reason), "")
}

// OtherEncoding is a Python file that declares an encoding other than UTF-8:
// its bytes are not the text the rules read. It is the only thing reported
// about the file.
func OtherEncoding(at Position, encoding string) diag.Diagnostic {
	return finding(diag.WagonsSourceMalformed, at,
		fmt.Sprintf("the file cannot be read as Python: it declares the encoding %s, and only UTF-8 is read", Quote(encoding)),
		"save the file as UTF-8 and remove the declaration")
}

// Retired is an argument of a wagon model the SDK no longer has.
func Retired(at Position, argument string) diag.Diagnostic {
	return finding(diag.WagonsMarkerMalformed, at,
		fmt.Sprintf("the marker's %s is retired: every wagon can be split", Quote(argument)),
		"remove the argument, or the whole marker if the interface must stay in its process")
}

// Repeated is an argument stated twice.
func Repeated(at Position, argument string) diag.Diagnostic {
	return finding(diag.WagonsMarkerMalformed, at,
		fmt.Sprintf("the marker states %s twice", Quote(argument)), "")
}

// UnknownArgument is an argument the SDK does not have.
func UnknownArgument(at Position, argument string) diag.Diagnostic {
	return finding(diag.WagonsMarkerMalformed, at,
		fmt.Sprintf("the marker has an unknown argument %s", Quote(argument)), "")
}

// BadForm is a marker with a shape the SDK does not accept.
func BadForm(at Position) diag.Diagnostic {
	return finding(diag.WagonsMarkerMalformed, at, "the marker is not in a form the SDK documents", "")
}

// NotLiteral is an argument whose value is not a literal the rules read.
func NotLiteral(at Position, argument string) diag.Diagnostic {
	return finding(diag.WagonsMarkerNotLiteral, at,
		fmt.Sprintf("the marker's %s is not a literal", Quote(argument)), "write the value in the marker")
}

// BadEscape is a literal with an escape that cannot be decoded.
func BadEscape(at Position, argument string) diag.Diagnostic {
	return finding(diag.WagonsMarkerNotLiteral, at,
		fmt.Sprintf("the marker's %s holds an escape that cannot be read", Quote(argument)), "write the character itself")
}

// Unpacked is an argument list that holds *x or **x.
func Unpacked(at Position) diag.Diagnostic {
	return finding(diag.WagonsMarkerNotLiteral, at,
		"the marker's arguments are unpacked from a value", "write each argument in the marker")
}

// ReservedPin is a class that uses a generated caller's pin in a way the
// generator does not write.
func ReservedPin(at Position, pin string) diag.Diagnostic {
	return finding(diag.WagonsMarkerNotLiteral, at,
		fmt.Sprintf("the class uses %s, which is reserved for generated callers", Quote(pin)),
		"generate the caller, or remove the name")
}

// Conflict is a class or trait whose markers state different facts.
func Conflict(at Position, name string) diag.Diagnostic {
	return finding(diag.WagonsMarkerConflict, at,
		fmt.Sprintf("the markers on %s state different facts", Quote(name)), "keep one marker")
}

// The warnings: a marker the rules recognize and do not list.

func notListed(at Position, message, hint string) diag.Diagnostic {
	return finding(diag.WagonsMarkerNotListed, at, message, hint)
}

// NotBound is a root name whose identity is not established in the file.
func NotBound(at Position, root string) diag.Diagnostic {
	return notListed(at,
		fmt.Sprintf("%s is not bound only by the SDK in this file, so its markers are not listed", Quote(root)),
		"import it from caravan_rpc and bind it nowhere else")
}

// MarkerRenamed is an import of the marker under another name.
func MarkerRenamed(at Position, as string) diag.Diagnostic {
	return notListed(at,
		fmt.Sprintf("the SDK's marker is imported as %s, which is not followed", Quote(as)),
		"import it under its own name")
}

// PackageRenamed is an import of the SDK's package under another name, in a
// language where that name is not followed.
func PackageRenamed(at Position, as string) diag.Diagnostic {
	return notListed(at,
		fmt.Sprintf("the SDK is imported as %s, which is not followed", Quote(as)),
		"import it under its own name")
}

// Nested is a Python marker on a class inside a function or a class.
func Nested(at Position) diag.Diagnostic {
	return notListed(at, "a wagon declared inside a class or function is not listed", "declare it at module level")
}

// InBlock is a Rust marker inside a function, an impl, a trait or a block.
func InBlock(at Position) diag.Diagnostic {
	return notListed(at, "a wagon declared inside a function or block is not listed", "declare it in the file or in a module")
}

// InMacro is a Rust marker inside a macro's body.
func InMacro(at Position) diag.Diagnostic {
	return notListed(at, "a wagon written by a macro is not listed", "write the marker outside the macro")
}

// OtherDecorator is a Python class that carries a decorator that is not the
// SDK's marker.
func OtherDecorator(at Position, class string) diag.Diagnostic {
	return notListed(at,
		fmt.Sprintf("the class %s carries another decorator, so its wagon is not listed", Quote(class)),
		"declare the interface on its own class and wrap it separately")
}

// NotOnClass is a Python marker on something that is not a class.
func NotOnClass(at Position) diag.Diagnostic {
	return notListed(at, "the marker is not on a class", "mark a class")
}

// NotOnTrait is a Rust marker on something that is not a trait.
func NotOnTrait(at Position) diag.Diagnostic {
	return notListed(at, "the marker is not on a trait", "mark a trait")
}

const decorate = "mark the class with a decorator at module level"

// OtherCall is a Python call of the marker in a position that is not listed.
func OtherCall(at Position) diag.Diagnostic {
	return notListed(at, "a wagon marked by this call is not listed", decorate)
}

// BareReference is a use of the Python marker that marks nothing.
func BareReference(at Position) diag.Diagnostic {
	return notListed(at, "the marker is used here without marking a class", decorate)
}

// OtherForm is a generated module whose marker names an output form the
// generator does not write.
func OtherForm(at Position, form string) diag.Diagnostic {
	return finding(diag.WagonsMarkerMalformed, at,
		fmt.Sprintf("the marker's output form is %s, and the generator writes only \"ts\" and \"js\"", Quote(form)), "")
}

// NotGenerated is a file that names the generated-code package where a
// generated module does not: only the module the generator wrote is listed.
func NotGenerated(at Position, pkg string) diag.Diagnostic {
	return notListed(at,
		fmt.Sprintf("%s is named here, but not by the first statements of a generated module, so nothing is listed", Quote(pkg)),
		"scan the module the generator wrote, and exclude the directory of bundled output")
}

// CompiledCopy is a JavaScript file that holds a TypeScript module's marker:
// the compiler's output, whose source is listed instead.
func CompiledCopy(at Position) diag.Diagnostic {
	return notListed(at, "the marker is TypeScript compiled to JavaScript, so it is not listed",
		"scan the source, or exclude the directory that holds the compiled output")
}

// RenamedModule is a TypeScript file that holds a JavaScript module's marker.
func RenamedModule(at Position) diag.Diagnostic {
	return notListed(at, "the marker is a JavaScript module under a TypeScript name, so it is not listed",
		"generate the module again")
}

// OtherGoForm is a generated Go file whose marker names an output form the
// generator does not write.
func OtherGoForm(at Position, form string) diag.Diagnostic {
	return finding(diag.WagonsMarkerMalformed, at,
		fmt.Sprintf("the marker's output form is %s, and the generator writes only \"go\"", Quote(form)), "")
}

// NotGeneratedGo is a Go file that names the generated-code package where a
// generated Go file does not: only the file the generator wrote is listed.
func NotGeneratedGo(at Position, pkg string) diag.Diagnostic {
	return notListed(at,
		fmt.Sprintf("%s is named here, but not by the leading declarations of a generated Go file, so nothing is listed", Quote(pkg)),
		"scan the file the generator wrote, and exclude vendor directories with --exclude vendor")
}

// OtherJavaForm is a generated Java file whose marker names an output form the
// generator does not write.
func OtherJavaForm(at Position, form string) diag.Diagnostic {
	return finding(diag.WagonsMarkerMalformed, at,
		fmt.Sprintf("the marker's output form is %s, and the generator writes only \"java\"", Quote(form)), "")
}

// NotGeneratedJava is a Java file that names the generated package where a
// generated Java file does not: only the file the generator wrote is listed.
func NotGeneratedJava(at Position, pkg string) diag.Diagnostic {
	return notListed(at,
		fmt.Sprintf("%s is named here, but not by the head of a generated Java file, so nothing is listed", Quote(pkg)),
		"scan the file the generator wrote, and exclude build output with --exclude target")
}
