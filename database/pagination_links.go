package database

import "github.com/genesysflow/go-genesys/query"

// links is the page arithmetic of query.Paginator, which the link
// helpers share; it carries no data.
func (p *ModelPaginator[T]) links() *query.Paginator {
	return &query.Paginator{
		Total: p.Total, PerPage: p.PerPage, CurrentPage: p.CurrentPage,
		LastPage: p.LastPage, From: p.From, To: p.To,
	}
}

// HasPages reports whether there is more than one page.
func (p *ModelPaginator[T]) HasPages() bool { return p.links().HasPages() }

// HasMorePages reports whether a page follows this one.
func (p *ModelPaginator[T]) HasMorePages() bool { return p.links().HasMorePages() }

// HasPrevious reports whether a page precedes this one.
func (p *ModelPaginator[T]) HasPrevious() bool { return p.links().HasPrevious() }

// OnFirstPage reports whether this is the first page.
func (p *ModelPaginator[T]) OnFirstPage() bool { return p.links().OnFirstPage() }

// OnLastPage reports whether this is the last page.
func (p *ModelPaginator[T]) OnLastPage() bool { return p.links().OnLastPage() }

// PageURL is current - the request's URL, ctx.Request().FullURL() - with
// its page parameter set to page and every other parameter kept.
func (p *ModelPaginator[T]) PageURL(current string, page int) string {
	return p.links().PageURL(current, page)
}

// NextPageURL links the next page, or is "" on the last one.
func (p *ModelPaginator[T]) NextPageURL(current string) string {
	return p.links().NextPageURL(current)
}

// PreviousPageURL links the previous page, or is "" on the first one.
func (p *ModelPaginator[T]) PreviousPageURL(current string) string {
	return p.links().PreviousPageURL(current)
}

// Window lists the page numbers to link, with 0 for a run of skipped
// pages; see query.Paginator.Window.
func (p *ModelPaginator[T]) Window(onEachSide int) []int { return p.links().Window(onEachSide) }
