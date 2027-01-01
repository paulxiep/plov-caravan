package resolve

import "slices"

// sdkLanguages are the languages that have an SDK. A language is any lowercase
// word, and one that is not here has none.
var sdkLanguages = []string{"python", "rust", "typescript", "javascript", "go", "java", "scala"}

func hasSDK(language string) bool { return slices.Contains(sdkLanguages, language) }

// sdk is what can be done with a wagon from a language that has an SDK. Every SDK can call
// a wagon that is served by a container.
type sdk struct {
	// runsApart says that Caravan makes what serves a wagon from a provider in the language.
	runsApart bool
	// servesFunction says that the SDK can serve a wagon as a function, and callsFunction
	// that it can call one.
	servesFunction, callsFunction bool
}

// sdks has the languages whose SDK can do more than serve a wagon in the process of its
// callers, and call one in a container.
var sdks = map[string]sdk{
	"python": {servesFunction: true, callsFunction: true},
	"rust":   {runsApart: true, servesFunction: true, callsFunction: true},
}

// oneLanguage says whether two words are for one language as far as the files of
// an entry can tell: a package.json is that of either.
func oneLanguage(a, b string) bool {
	node := func(s string) bool { return s == "javascript" || s == "typescript" }
	return a == b || node(a) && node(b)
}
