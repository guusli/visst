package api

import "net/http"

// pathRecordID is the id in a Rails route segment as Active Record's uuid
// type casts it for a lookup; not ok when it is no uuid, which finds
// nothing. writeRoute has handed a path with a dot (a format) to Rails.
func pathRecordID(r *http.Request, name string) (string, bool) {
	return railsUUID(r.PathValue(name))
}
