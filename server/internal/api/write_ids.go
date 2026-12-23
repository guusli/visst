package api

import (
	"net/http"
	"regexp"
	"strings"
)

// recordIDKind says how Rails would look up a record by an id.
type recordIDKind int

const (
	// idCanonical is a lowercase UUID, which Go looks up as Rails does.
	idCanonical recordIDKind = iota
	// idNoMatch casts to NULL in Rails and so finds nothing.
	idNoMatch
	// idForRails is a UUID in another spelling Rails accepts (upper case,
	// braces, no hyphens), or a path id with a dot Rails reads as a format.
	idForRails
)

var (
	canonicalUUID  = regexp.MustCompile(`\A[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}\z`)
	acceptableUUID = regexp.MustCompile(`\A(?:\{(?:[a-fA-F0-9]{4}-?){8}\}|(?:[a-fA-F0-9]{4}-?){8})\z`)
)

// classifyUUID is how ActiveRecord's uuid type casts a string.
func classifyUUID(id string) recordIDKind {
	switch {
	case canonicalUUID.MatchString(id):
		return idCanonical
	case acceptableUUID.MatchString(id):
		return idForRails
	default:
		return idNoMatch
	}
}

// pathRecordID classifies the id in a Rails route segment.
func pathRecordID(r *http.Request, name string) (string, recordIDKind) {
	id := r.PathValue(name)
	if strings.Contains(id, ".") {
		return id, idForRails
	}
	return id, classifyUUID(id)
}
