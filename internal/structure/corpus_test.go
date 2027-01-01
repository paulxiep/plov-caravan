package structure

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	corpusDir = "../../testdata/definition"
	keysFile  = "../../schema/testdata/definition-keys.txt"
)

// The folders of the corpus. The files below validDir are there for rules that
// come after the structure, so their structure is sound.
const (
	acceptDir = "schema/accept"
	rejectDir = "schema/reject"
	validDir  = "valid/accept"
)

// The only places a file of the corpus may have. Another validator reads the
// same folders without descending further, so a file anywhere else would be
// judged by one of the two and skipped by the other.
var filePlace = regexp.MustCompile(`^(?:(schema/accept|schema/reject)|(valid/accept)/(?:warned|rules|refused|mixed))/[^/]+\.json$`)

// folderOf returns which of the three folders a file belongs to, or "" when it
// has no place in the corpus.
func folderOf(name string) string {
	m := filePlace.FindStringSubmatch(name)
	if m == nil {
		return ""
	}
	return m[1] + m[2]
}

var digestForm = regexp.MustCompile(`^[0-9a-f]{64}$`)

func digestOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// coverage is testdata/definition/coverage.json: for each member of a
// definition the files that show it, and for each file what it shows.
type coverage struct {
	Rows []struct {
		Key    string  `json:"key"`
		Accept *string `json:"accept"`
		Reject *string `json:"reject"`
	} `json:"rows"`
	Files map[string]listed `json:"files"`
}

type listed struct {
	Shows string `json:"shows"`
	// For a rejected file, its one fault: the place, the schema keyword that
	// fails, and the name of an unknown or a missing member.
	At      *string `json:"at"`
	Keyword string  `json:"keyword"`
	Member  string  `json:"member"`
	// The digest of the file's bytes. The verdict on a file does not show that
	// it still holds the value it is there for, such as the highest port.
	SHA256 string `json:"sha256"`
}

// namesMember says whether the file's fault is an unknown or a missing member.
func (f listed) namesMember() bool {
	return f.Keyword == "additionalProperties" || f.Keyword == "required"
}

// faultPlace returns the JSON Pointer of the member at fault. An unknown or a
// missing member is reported at its object, which other members share, so its
// name is added to the pointer.
func (f listed) faultPlace() string {
	if f.namesMember() {
		return *f.At + pointer([]string{f.Member})
	}
	return *f.At
}

// corpus is a corpus directory as read, with what is wrong with it.
type corpus struct {
	coverage coverage
	raw      map[string][]byte // the bytes of each JSON file but coverage.json
	values   map[string]any    // the files that decode

	problems []string
	failures int
}

// problemf records a problem of a file, a row or coverage.json, which it names
// first.
func (c *corpus) problemf(subject, format string, args ...any) {
	c.problems = append(c.problems, subject+": "+fmt.Sprintf(format, args...))
}

// in lists the files that belong to one of the three folders.
func (c *corpus) in(dir string) []string {
	return slices.DeleteFunc(slices.Sorted(maps.Keys(c.raw)), func(name string) bool { return folderOf(name) != dir })
}

// checkCorpus reads the corpus in dir and checks it against the key paths in
// keysFile and against the schema.
func checkCorpus(dir, keysFile string, s *Schema) *corpus {
	c := &corpus{raw: map[string][]byte{}, values: map[string]any{}}
	if err := c.read(dir); err != nil {
		c.problemf("corpus", "%v", err)
		return c
	}
	c.checkFiles()
	c.checkRows(keysFile)
	c.checkVerdicts(s)
	return c
}

func (c *corpus) read(dir string) error {
	raw, err := os.ReadFile(filepath.Join(dir, "coverage.json"))
	if err != nil {
		return err
	}
	if err := c.readCoverage(raw); err != nil {
		return fmt.Errorf("coverage.json: %w", err)
	}
	root := os.DirFS(dir)
	return fs.WalkDir(root, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || name == "coverage.json" || !strings.EqualFold(path.Ext(name), ".json") {
			return err
		}
		raw, err := fs.ReadFile(root, name)
		if err != nil {
			return err
		}
		c.raw[name] = raw
		v, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			c.problemf(name, "is not JSON: %v", err)
			return nil
		}
		c.values[name] = v
		return nil
	})
}

// memberNames are the names of the members of coverage and of its rows and
// files, as coverage.json spells them.
var memberNames = []string{"rows", "files", "key", "accept", "reject", "shows", "at", "keyword", "member", "sha256"}

// readCoverage decodes coverage.json. The decoder refuses an unknown member. It
// says nothing of text after the value, of a member written twice, or of a name
// in other letter case, which it takes for the member; those are looked for
// here.
func (c *corpus) readCoverage(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c.coverage); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		c.problemf("coverage.json", "has text after its JSON value")
	}
	members, err := membersOf(json.NewDecoder(bytes.NewReader(raw)), nil)
	for _, m := range members {
		// The names in "files", one step down, are paths. The decoder has
		// refused every other name that is not one of memberNames in some case.
		if len(m.place) != 2 && !slices.Contains(memberNames, m.name) {
			c.problemf("coverage.json", "the member %q, at %s, is not in the letter case of the format", m.name, pointer(m.place))
		}
		if m.repeats != "" {
			c.problemf("coverage.json", "the member %q is written more than once, at %s, after %q", m.name, pointer(m.place), m.repeats)
		}
	}
	return err
}

// member is a member of an object in a JSON document. If its object holds an
// earlier member of the same name, letter case aside, repeats is that name.
type member struct {
	name    string
	place   []string
	repeats string
}

// membersOf reads the next value of dec, which lies at the place at, and returns
// every member in it.
func membersOf(dec *json.Decoder, at []string) ([]member, error) {
	open, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if open != json.Delim('{') && open != json.Delim('[') {
		return nil, nil
	}
	var members []member
	var names []string // of this object, so far
	for i := 0; dec.More(); i++ {
		place := append(slices.Clone(at), strconv.Itoa(i))
		if open == json.Delim('{') {
			token, err := dec.Token()
			if err != nil {
				return nil, err
			}
			m := member{name: token.(string)}
			place[len(at)] = m.name
			m.place = place
			if j := slices.IndexFunc(names, func(n string) bool { return strings.EqualFold(n, m.name) }); j >= 0 {
				m.repeats = names[j]
			}
			names = append(names, m.name)
			members = append(members, m)
		}
		below, err := membersOf(dec, place)
		if err != nil {
			return nil, err
		}
		members = append(members, below...)
	}
	_, err = dec.Token() // the closing bracket
	return members, err
}

// checkFiles compares the files on disk with those coverage.json lists.
func (c *corpus) checkFiles() {
	for _, dir := range []string{acceptDir, rejectDir, validDir} {
		if len(c.in(dir)) == 0 {
			c.problemf(dir, "holds no JSON file")
		}
	}
	names := slices.Concat(slices.Collect(maps.Keys(c.raw)), slices.Collect(maps.Keys(c.coverage.Files)))
	slices.Sort(names)
	holder := map[string]string{} // the first listed file with a digest
	for _, name := range slices.Compact(names) {
		if folderOf(name) == "" {
			c.problemf(name, "has no place in the corpus: a file lies directly in %s, in %s or in one of the folders warned, rules, refused and mixed of %s", acceptDir, rejectDir, validDir)
		}
		raw, onDisk := c.raw[name]
		f, ok := c.coverage.Files[name]
		if !ok {
			c.problemf(name, "is not listed in coverage.json")
			continue
		}
		if f.Shows == "" {
			c.problemf(name, "coverage.json does not say what it shows")
		}
		reject := folderOf(name) == rejectDir
		if reject != (f.At != nil) || reject != (f.Keyword != "") {
			c.problemf(name, "a rejected file states the place and the keyword of its fault, and no other file does")
		}
		if f.namesMember() != (f.Member != "") {
			c.problemf(name, "a file with an unknown or a missing member names it, and no other file does")
		}
		wellFormed := digestForm.MatchString(f.SHA256)
		if !wellFormed {
			c.problemf(name, "coverage.json gives %q for its SHA-256, not 64 lower-case hexadecimal digits", f.SHA256)
		}
		if !onDisk {
			c.problemf(name, "is listed in coverage.json and does not exist")
			continue
		}
		digest := digestOf(string(raw))
		if wellFormed && digest != f.SHA256 {
			c.problemf(name, "its content has changed: its SHA-256 is %s, and coverage.json gives %s", digest, f.SHA256)
		}
		if first, ok := holder[digest]; ok {
			c.problemf(name, "is the same document as %s", first)
		} else {
			holder[digest] = name
		}
	}
}

// checkRows checks that there is one row for each key path, and that its two
// files are about that member.
func (c *corpus) checkRows(keysFile string) {
	raw, err := os.ReadFile(keysFile)
	if err != nil {
		c.problemf("key paths", "%v", err)
		return
	}
	var keys []string
	accepted, rejected := slices.Concat(c.in(acceptDir), c.in(validDir)), c.in(rejectDir)
	for _, r := range c.coverage.Rows {
		keys = append(keys, r.Key)
		row := "row " + r.Key
		if r.Accept == nil {
			c.problemf(row, "names no accepted file")
		} else if !slices.Contains(accepted, *r.Accept) {
			c.problemf(row, "%s is no file of %s or %s", *r.Accept, acceptDir, validDir)
		} else if !states(c.values[*r.Accept], steps(r.Key)) {
			c.problemf(row, "%s does not state that member", *r.Accept)
		}
		if r.Reject == nil {
			c.problemf(row, "names no rejected file")
		} else if !slices.Contains(rejected, *r.Reject) {
			c.problemf(row, "%s is no file of %s", *r.Reject, rejectDir)
		} else if f := c.coverage.Files[*r.Reject]; f.At != nil && !onPath(f.faultPlace(), steps(r.Key)) {
			c.problemf(row, "the fault of %s is at %q, which is neither that member nor below it", *r.Reject, f.faultPlace())
		}
	}
	if want := strings.Fields(string(raw)); !slices.Equal(keys, want) {
		c.problemf("rows", "they are not the key paths, in order:\nrows      %q\nkey paths %q", keys, want)
	}
}

// checkVerdicts checks each file against the schema.
func (c *corpus) checkVerdicts(s *Schema) {
	for _, name := range slices.Concat(c.in(acceptDir), c.in(validDir)) {
		if v, ok := c.values[name]; ok {
			for _, f := range s.Check(v) {
				c.problemf(name, "is refused: %+v", f)
			}
		}
	}
	for _, name := range c.in(rejectDir) {
		v, ok := c.values[name]
		if !ok {
			continue
		}
		got := s.Check(v)
		c.failures += len(got)
		if len(got) == 0 {
			c.problemf(name, "is accepted")
		}
		if len(got) > 1 {
			c.problemf(name, "has %d faults, not one", len(got))
		}
		want := c.coverage.Files[name]
		if want.At == nil {
			continue // checkFiles has said so
		}
		for _, f := range got {
			if f.Pointer != *want.At || f.Keyword != want.Keyword || f.Member != want.Member {
				c.problemf(name, "coverage.json gives its fault as place %q, keyword %q, member %q; the schema gives place %q, keyword %q, member %q",
					*want.At, want.Keyword, want.Member, f.Pointer, f.Keyword, f.Member)
			}
		}
	}
}

func TestCorpus(t *testing.T) {
	c := checkCorpus(corpusDir, keysFile, definition(t))
	for _, p := range c.problems {
		t.Error(p)
	}
	t.Logf("%d rows; %d files listed", len(c.coverage.Rows), len(c.coverage.Files))
	t.Logf("judged %d files of %s and %d of %s, to be accepted, and %d of %s, to be rejected, which gave %d failures",
		len(c.in(acceptDir)), acceptDir, len(c.in(validDir)), validDir, len(c.in(rejectDir)), rejectDir, c.failures)
}

// steps splits a key of definition-keys.txt into its member names, with * for
// any name and [] for any item of a list.
func steps(key string) []string {
	return strings.Split(strings.ReplaceAll(key, "[]", ".[]"), ".")
}

// states says whether a value holds a member at the end of a key's steps.
func states(value any, steps []string) bool {
	if len(steps) == 0 {
		return true
	}
	switch v := value.(type) {
	case map[string]any:
		if steps[0] == "*" {
			return slices.ContainsFunc(slices.Collect(maps.Values(v)), func(x any) bool { return states(x, steps[1:]) })
		}
		x, ok := v[steps[0]]
		return ok && states(x, steps[1:])
	case []any:
		return steps[0] == "[]" && slices.ContainsFunc(v, func(x any) bool { return states(x, steps[1:]) })
	}
	return false
}

var pointerUnescapes = strings.NewReplacer("~1", "/", "~0", "~")

// onPath says whether a JSON Pointer names a member a key's steps lead to, or a
// place below one.
func onPath(pointer string, steps []string) bool {
	tokens := strings.Split(pointer, "/")[1:]
	if len(tokens) < len(steps) {
		return false
	}
	for i, step := range steps {
		token := pointerUnescapes.Replace(tokens[i])
		_, err := strconv.ParseUint(token, 10, 0)
		if step != "*" && step != token && !(step == "[]" && err == nil) {
			return false
		}
	}
	return true
}
