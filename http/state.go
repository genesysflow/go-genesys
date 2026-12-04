package http

import (
	"sync"

	"github.com/genesysflow/go-genesys/contracts"
	"github.com/gofiber/fiber/v3"
)

// valueStore is the key/value store behind Context.Get/Set and
// Request.Get/Set.
//
// It is safe for concurrent use, since a handler may hand the context to
// goroutines it starts. Nothing is allocated until the first Set: most
// requests never store anything. A request that does typically stores a
// handful of values - a request ID, the user - so they go in a slice
// searched in order: one allocation where a map cost three and over 300
// bytes, and quicker to search than to hash at these sizes.
//
// A plain mutex rather than a read-write one keeps the store - two of
// which sit in every request's single allocation - at 32 bytes; its
// critical sections are a few comparisons long.
type valueStore struct {
	mu      sync.Mutex
	entries []storeEntry
}

type storeEntry struct {
	key   string
	value any
}

func (s *valueStore) get(key string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.entries {
		if s.entries[i].key == key {
			return s.entries[i].value
		}
	}
	return nil
}

func (s *valueStore) set(key string, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.entries {
		if s.entries[i].key == key {
			s.entries[i].value = value
			return
		}
	}
	if s.entries == nil {
		s.entries = make([]storeEntry, 0, 4)
	}
	s.entries = append(s.entries, storeEntry{key: key, value: value})
}

// requestState is everything the framework builds for one request,
// allocated together: the Context, the Request and Response it wraps, and
// the state of the middleware chain. One allocation instead of one per
// piece, on the path every request takes.
type requestState struct {
	ctx   Context
	req   Request
	resp  Response
	chain chainRunner
}

func newRequestState(fiberCtx fiber.Ctx, app contracts.Application) *requestState {
	st := &requestState{}
	st.req.ctx = fiberCtx
	st.resp.ctx = fiberCtx
	st.ctx.request = &st.req
	st.ctx.response = &st.resp
	st.ctx.app = app
	st.ctx.fiberCtx = fiberCtx
	return st
}

// chainRunner walks a middleware stack and then the handler. Its advance
// method is the next function every middleware receives.
type chainRunner struct {
	ctx     *Context
	stack   []MiddlewareFunc
	handler HandlerFunc
	index   int
	next    func() error
}

func (r *chainRunner) run(ctx *Context, stack []MiddlewareFunc, handler HandlerFunc) error {
	if len(stack) == 0 {
		return handler(ctx)
	}

	r.ctx = ctx
	r.stack = stack
	r.handler = handler
	r.index = 0
	r.next = r.advance

	// The continuation is handed to each middleware as its next argument
	// and published on the context as well, so ctx.Next() and next() are
	// the same call. The two spellings are indistinguishable at a glance,
	// and leaving ctx.next nil made ctx.Next() fall through to Fiber's own
	// chain instead - silently skipping every remaining MiddlewareFunc and
	// the route handler.
	ctx.SetNext(r.next)
	return stack[0](ctx, r.next)
}

func (r *chainRunner) advance() error {
	if r.ctx.IsAborted() {
		return nil
	}
	r.index++
	if r.index < len(r.stack) {
		return r.stack[r.index](r.ctx, r.next)
	}
	// The handler ends the chain: were ctx.next left pointing here, a
	// handler calling ctx.Next() would re-enter itself for ever.
	r.ctx.SetNext(nil)
	return r.handler(r.ctx)
}
