package engine

// Version is the release this client was built from: the same number as source/VERSION, which a test holds it to.  (It
// cannot be embedded from there: go:embed does not reach out of a package's own directory.)
const Version = "170"
