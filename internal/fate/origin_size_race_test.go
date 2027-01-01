//go:build race

package fate

// filesOfOrigins is how many files TestOriginSearch makes: a sixtieth, since the race detector
// makes the search several times slower.
const filesOfOrigins = 200
