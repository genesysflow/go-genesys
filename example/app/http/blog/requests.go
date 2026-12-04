// Package blog holds the example blog's HTTP layer.
package blog

import (
	"strings"

	"github.com/genesysflow/go-genesys/auth"
	"github.com/genesysflow/go-genesys/example/app/models"
	"github.com/genesysflow/go-genesys/example/app/policies"
	"github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/support"
	"github.com/genesysflow/go-genesys/validation"
	"github.com/genesysflow/go-genesys/validation/rule"
)

// StorePostRequest is the new-post form. It shows the whole form-request
// lifecycle: normalising input, authorizing, typed rules with their own
// messages, and a cross-field check.
type StorePostRequest struct {
	Title  string `json:"title" form:"title"`
	Slug   string `json:"slug" form:"slug"`
	Body   string `json:"body" form:"body"`
	Notify string `json:"notify" form:"notify"`
}

// PrepareForValidation derives the slug from the title when the form
// leaves it blank, so the field is optional to a human but required to
// the rules.
func (r *StorePostRequest) PrepareForValidation(ctx *http.Context) error {
	r.Title = support.Str.Squish(r.Title)
	if r.Slug == "" {
		r.Slug = support.Str.Of(r.Title).Slug().Limit(140, "").Value()
	}
	return nil
}

// Authorize refuses a request from a caller who may not write at all -
// checked before the rules, so an unauthorized caller never learns which
// fields exist.
//
// Creating has no instance to act on: PostPolicy.Create takes only the
// user, and the policy's registration says which model it is for.
func (r *StorePostRequest) Authorize(ctx *http.Context) bool {
	return auth.AllowsAny(ctx, (*policies.PostPolicy).Create)
}

// Rules names each field by pointer and each rule by function, so a
// renamed field or a misspelt rule does not compile. The slug has to be
// free, which only the database knows; the table and column come from
// the generated descriptor.
func (r *StorePostRequest) Rules() validation.Rules {
	return validation.Rules{
		validation.Field(&r.Title, rule.Required().Message("Give the post a title."), rule.Between(3, 120)),
		validation.Field(&r.Slug, rule.Required(), rule.Max(140), rule.Unique(models.Posts, models.Posts.Slug)),
		validation.Field(&r.Body, rule.Required(), rule.Min(20).Message("Write at least a couple of sentences.")).
			As("post body"),
	}
}

// AfterValidation runs once the rules pass, for the checks a per-field
// rule cannot make.
func (r *StorePostRequest) AfterValidation(ctx *http.Context) map[string][]string {
	if strings.EqualFold(r.Title, r.Body) {
		return map[string][]string{"body": {"The post body must say more than its title."}}
	}
	return nil
}

// UpdatePostRequest is the edit form. The slug must stay unique, ignoring
// the post being edited - otherwise every save would collide with itself.
type UpdatePostRequest struct {
	Current string `json:"-" form:"-"`
	Title   string `json:"title" form:"title"`
	Slug    string `json:"slug" form:"slug"`
	Body    string `json:"body" form:"body"`
}

// PrepareForValidation reads the post being edited from the route. The
// route carries the slug the post has now, which is what the uniqueness
// check has to ignore - the submitted slug may be a new one.
func (r *UpdatePostRequest) PrepareForValidation(ctx *http.Context) error {
	r.Current = ctx.Param("post")
	r.Title = support.Str.Squish(r.Title)
	return nil
}

// Rules ignores this post's own row when checking the slug, keyed on the
// slug column rather than the id, since that is how the post is
// addressed. The slug comes from the URL; the rule escapes it, so no
// value can be read as part of the rule.
func (r *UpdatePostRequest) Rules() validation.Rules {
	return validation.Rules{
		validation.Field(&r.Title, rule.Required(), rule.Between(3, 120)),
		validation.Field(&r.Slug, rule.Required(), rule.Max(140),
			rule.Unique(models.Posts, models.Posts.Slug).Ignore(r.Current, models.Posts.Slug)),
		validation.Field(&r.Body, rule.Required(), rule.Min(20)),
	}
}

// CommentRequest is the reply form.
type CommentRequest struct {
	Body string `json:"body" form:"body" validate:"required,min=2,max=1000"`
}
