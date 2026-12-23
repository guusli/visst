package api

import (
	"math/rand/v2"
	"regexp"
)

const msgCategoriesLocked = "Category creation is locked. Imports and bank syncs can still add categories."

var (
	hexColorPattern = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
	// Category::COLORS, Tag::COLORS and FamilyMerchant::COLORS are the same list.
	catalogColors = []string{"#e99537", "#4da568", "#6471eb", "#db5a54", "#df4e92", "#c44fe9", "#eb5429", "#61c9ea", "#805dee", "#6ad28a"}
)

// castUUIDs is ActiveRecord's uuid cast of a list: values that are no uuid
// are dropped.
func castUUIDs(values []string) []string {
	ids := []string{}
	for _, value := range values {
		if id, ok := railsUUID(value); ok {
			ids = append(ids, id)
		}
	}
	return ids
}

func randomColor() string {
	return catalogColors[rand.IntN(len(catalogColors))]
}

func sameString(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
