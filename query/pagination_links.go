package query

import (
	"net/url"
	"strconv"
)

// PageParam is the query parameter the paginators' link helpers write the
// page number to - the one handlers read it from with
// ctx.QueryInt("page", 1).
const PageParam = "page"

// The link helpers below build page links from the URL of the current
// request - ctx.Request().FullURL() - replacing its page parameter and
// keeping every other one, so a filtered, sorted listing stays filtered
// and sorted from page to page:
//
//	page, _ := database.Query[Post]().Where("draft", false).Paginate(n, 20)
//	next := page.NextPageURL(ctx.Request().FullURL()) // "" on the last page

// HasPages reports whether there is more than one page.
func (p *Paginator) HasPages() bool { return p.LastPage > 1 }

// HasMorePages reports whether a page follows this one.
func (p *Paginator) HasMorePages() bool { return p.CurrentPage < p.LastPage }

// HasPrevious reports whether a page precedes this one.
func (p *Paginator) HasPrevious() bool { return p.CurrentPage > 1 }

// OnFirstPage reports whether this is the first page.
func (p *Paginator) OnFirstPage() bool { return p.CurrentPage <= 1 }

// OnLastPage reports whether this is the last page.
func (p *Paginator) OnLastPage() bool { return !p.HasMorePages() }

// PageURL is current with its page parameter set to page.
func (p *Paginator) PageURL(current string, page int) string { return pageURL(current, page) }

// NextPageURL links the next page, or is "" on the last one.
func (p *Paginator) NextPageURL(current string) string {
	if !p.HasMorePages() {
		return ""
	}
	return pageURL(current, p.CurrentPage+1)
}

// PreviousPageURL links the previous page, or is "" on the first one.
func (p *Paginator) PreviousPageURL(current string) string {
	if !p.HasPrevious() {
		return ""
	}
	return pageURL(current, p.CurrentPage-1)
}

// Window lists the page numbers to link, Laravel-style: the first two,
// the last two and onEachSide pages either side of the current one, with
// a 0 wherever pages are skipped - render it as "…":
//
//	{{range .Page.Window 2}}{{if eq . 0}}…{{else}}<a href="…">{{.}}</a>{{end}}{{end}}
//
// For page 10 of 20 with onEachSide 2 it is [1 2 0 8 9 10 11 12 0 19 20].
func (p *Paginator) Window(onEachSide int) []int {
	return pageWindow(p.CurrentPage, p.LastPage, onEachSide)
}

// HasMorePages reports whether a page follows this one.
func (p *SimplePaginator) HasMorePages() bool { return p.HasMore }

// HasPrevious reports whether a page precedes this one.
func (p *SimplePaginator) HasPrevious() bool { return p.CurrentPage > 1 }

// OnFirstPage reports whether this is the first page.
func (p *SimplePaginator) OnFirstPage() bool { return p.CurrentPage <= 1 }

// PageURL is current with its page parameter set to page.
func (p *SimplePaginator) PageURL(current string, page int) string { return pageURL(current, page) }

// NextPageURL links the next page, or is "" on the last one.
func (p *SimplePaginator) NextPageURL(current string) string {
	if !p.HasMore {
		return ""
	}
	return pageURL(current, p.CurrentPage+1)
}

// PreviousPageURL links the previous page, or is "" on the first one.
func (p *SimplePaginator) PreviousPageURL(current string) string {
	if !p.HasPrevious() {
		return ""
	}
	return pageURL(current, p.CurrentPage-1)
}

// pageURL sets the page parameter on a URL, keeping the rest of it. A
// URL that does not parse is replaced by a bare "?page=N", which still
// links the page relative to wherever it is rendered.
func pageURL(current string, page int) string {
	if page < 1 {
		page = 1
	}
	u, err := url.Parse(current)
	if err != nil {
		return "?" + PageParam + "=" + strconv.Itoa(page)
	}
	q := u.Query()
	q.Set(PageParam, strconv.Itoa(page))
	u.RawQuery = q.Encode()
	return u.String()
}

// pageWindow computes Paginator.Window.
func pageWindow(current, last, onEachSide int) []int {
	if last < 1 {
		return nil
	}
	if onEachSide < 0 {
		onEachSide = 0
	}
	current = min(max(current, 1), last)

	show := make([]bool, last+1)
	mark := func(from, to int) {
		for n := max(from, 1); n <= min(to, last); n++ {
			show[n] = true
		}
	}
	mark(1, 2)
	mark(current-onEachSide, current+onEachSide)
	mark(last-1, last)

	var pages []int
	for n := 1; n <= last; n++ {
		switch {
		case show[n]:
			pages = append(pages, n)
		case n > 1 && n < last && show[n-1] && show[n+1]:
			// A gap of one page: show the page rather than "…".
			pages = append(pages, n)
		case len(pages) > 0 && pages[len(pages)-1] != 0:
			pages = append(pages, 0)
		}
	}
	return pages
}
