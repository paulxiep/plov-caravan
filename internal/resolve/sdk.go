package resolve

import "slices"

// sdkLanguages are the languages that have an SDK. A language is any lowercase
// word, and one that is not here has none.
var sdkLanguages = []string{"python", "rust", "typescript", "javascript", "go", "java", "scala"}

func hasSDK(language string) bool { return slices.Contains(sdkLanguages, language) }

// oneLanguage says whether two words are for one language as far as the files of
// an entry can tell: a package.json is that of either.
func oneLanguage(a, b string) bool {
	node := func(s string) bool { return s == "javascript" || s == "typescript" }
	return a == b || node(a) && node(b)
}
