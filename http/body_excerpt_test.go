package http

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Text whose lowercase is longer than itself ("İ" is two bytes, "i̇"
// three) before the <main> used to shift the offsets used to cut the
// page, truncating the element or panicking near the end of the body.
func TestBodyExcerptFindsMainAfterTextThatGrowsWhenLowercased(t *testing.T) {
	page := "<html><head><title>" + strings.Repeat("İ", 3000) + "</title></head><body><MAIN>found</MAIN></body></html>"

	excerpt := bodyExcerpt([]byte(page))

	assert.Equal(t, "<main>:\n<MAIN>found</MAIN>", excerpt)
}
