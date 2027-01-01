package caravan

// Document is a file its caller has already read: a definition, a compose
// file, an interface description. Caravan works on Bytes alone. It never opens
// Name and never reads the content again, so a Document can come from a disk,
// an archive, a network or a string.
type Document struct {
	Name  string // what a diagnostic prints as its file; empty when the content came from no file
	Bytes []byte // the whole content, as it was read
}
