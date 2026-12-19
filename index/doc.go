// Package index builds and reads the inverted index.
//
// An inverted index maps each term to its postings list: the documents that
// contain the term, how often, and at which positions. This step holds the
// pieces that every later one builds on: a variable-length integer code, the
// compressed postings format, a term dictionary, and an in-memory builder
// that turns analyzed documents into all three. The on-disk segment format
// comes next.
package index
