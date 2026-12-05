package query_test

import (
	"testing"

	"github.com/genesysflow/go-genesys/query"
	"github.com/stretchr/testify/assert"
)

func TestPaginatorLinks(t *testing.T) {
	p := &query.Paginator{CurrentPage: 2, LastPage: 3, PerPage: 10, Total: 25}
	current := "https://example.com/posts?sort=-created&tag=go&tag=web&page=2"

	assert.True(t, p.HasPages())
	assert.True(t, p.HasMorePages())
	assert.True(t, p.HasPrevious())
	assert.False(t, p.OnFirstPage())
	assert.False(t, p.OnLastPage())
	assert.Equal(t, "https://example.com/posts?page=3&sort=-created&tag=go&tag=web", p.NextPageURL(current))
	assert.Equal(t, "https://example.com/posts?page=1&sort=-created&tag=go&tag=web", p.PreviousPageURL(current))
	assert.Equal(t, "/posts?page=3", p.PageURL("/posts", 3))
	assert.Equal(t, "?page=1", p.PageURL("", 1))

	last := &query.Paginator{CurrentPage: 3, LastPage: 3}
	assert.Equal(t, "", last.NextPageURL(current))
	assert.True(t, last.OnLastPage())
	first := &query.Paginator{CurrentPage: 1, LastPage: 1}
	assert.Equal(t, "", first.PreviousPageURL(current))
	assert.False(t, first.HasPages())

	simple := &query.SimplePaginator{CurrentPage: 1, HasMore: true}
	assert.Equal(t, "/x?page=2", simple.NextPageURL("/x"))
	assert.Equal(t, "", simple.PreviousPageURL("/x"))
}

func TestPaginatorWindow(t *testing.T) {
	cases := []struct {
		current, last, side int
		want                []int
	}{
		{10, 20, 2, []int{1, 2, 0, 8, 9, 10, 11, 12, 0, 19, 20}},
		{1, 20, 2, []int{1, 2, 3, 0, 19, 20}},
		{20, 20, 2, []int{1, 2, 0, 18, 19, 20}},
		{5, 20, 1, []int{1, 2, 3, 4, 5, 6, 0, 19, 20}}, // the one-page gap at 3 is shown
		{1, 1, 2, []int{1}},
		{3, 5, 3, []int{1, 2, 3, 4, 5}},
		{0, 0, 2, nil},
	}
	for _, tc := range cases {
		p := &query.Paginator{CurrentPage: tc.current, LastPage: tc.last}
		assert.Equal(t, tc.want, p.Window(tc.side), "page %d of %d ±%d", tc.current, tc.last, tc.side)
	}
}
